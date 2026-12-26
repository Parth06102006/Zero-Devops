package s3

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/aws-sdk-go-v2/service/sts"

	"Zero_Devops/worker_server/internal/awsdeployment/artifact"
)

func config() Config {
	return Config{AccountID: "123456789012", Region: "us-east-1", ArtifactBucket: "sandbox-artifacts", ArtifactPrefix: "artifacts", SiteBucket: "sandbox-sites", SitePrefix: "sites", Limits: artifact.Limits{ArchiveBytes: 1 << 20, ExpandedBytes: 1 << 20, Entries: 100}}
}

type fakeIdentity struct{ account string }

func (f *fakeIdentity) GetCallerIdentity(context.Context, *sts.GetCallerIdentityInput, ...func(*sts.Options)) (*sts.GetCallerIdentityOutput, error) {
	id := f.account
	if id == "" {
		id = "123456789012"
	}
	return &sts.GetCallerIdentityOutput{Account: aws.String(id), Arn: aws.String("arn:aws:sts::" + id + ":assumed-role/deployer/session")}, nil
}

type fakeS3 struct {
	calls      []string
	headBucket func(*awss3.HeadBucketInput) (*awss3.HeadBucketOutput, error)
	get        func(*awss3.GetObjectInput) (*awss3.GetObjectOutput, error)
	head       func(*awss3.HeadObjectInput) (*awss3.HeadObjectOutput, error)
	put        func(*awss3.PutObjectInput) (*awss3.PutObjectOutput, error)
	list       func(*awss3.ListObjectsV2Input) (*awss3.ListObjectsV2Output, error)
	delete     func(*awss3.DeleteObjectsInput) (*awss3.DeleteObjectsOutput, error)
}

func (f *fakeS3) Options() awss3.Options { return awss3.Options{Region: "us-east-1"} }
func (f *fakeS3) HeadBucket(_ context.Context, in *awss3.HeadBucketInput, _ ...func(*awss3.Options)) (*awss3.HeadBucketOutput, error) {
	f.calls = append(f.calls, "bucket")
	if f.headBucket != nil {
		return f.headBucket(in)
	}
	if aws.ToString(in.ExpectedBucketOwner) != "123456789012" {
		return nil, errors.New("missing bucket owner")
	}
	return &awss3.HeadBucketOutput{BucketRegion: aws.String("us-east-1")}, nil
}
func (f *fakeS3) GetObject(_ context.Context, in *awss3.GetObjectInput, _ ...func(*awss3.Options)) (*awss3.GetObjectOutput, error) {
	f.calls = append(f.calls, "get")
	return f.get(in)
}
func (f *fakeS3) HeadObject(_ context.Context, in *awss3.HeadObjectInput, _ ...func(*awss3.Options)) (*awss3.HeadObjectOutput, error) {
	f.calls = append(f.calls, "head")
	return f.head(in)
}
func (f *fakeS3) PutObject(_ context.Context, in *awss3.PutObjectInput, _ ...func(*awss3.Options)) (*awss3.PutObjectOutput, error) {
	f.calls = append(f.calls, "put")
	return f.put(in)
}
func (f *fakeS3) ListObjectsV2(_ context.Context, in *awss3.ListObjectsV2Input, _ ...func(*awss3.Options)) (*awss3.ListObjectsV2Output, error) {
	f.calls = append(f.calls, "list")
	return f.list(in)
}
func (f *fakeS3) DeleteObjects(_ context.Context, in *awss3.DeleteObjectsInput, _ ...func(*awss3.Options)) (*awss3.DeleteObjectsOutput, error) {
	f.calls = append(f.calls, "delete")
	return f.delete(in)
}
func storage(t *testing.T, f *fakeS3) *Store {
	t.Helper()
	cfg := config()
	cfg.TempRoot = t.TempDir()
	s, err := newWithClients(context.Background(), cfg, f, &fakeIdentity{})
	if err != nil {
		t.Fatal(err)
	}
	f.calls = nil
	return s
}
func build(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range map[string]string{"index.html": "index", "version.json": `{"version":1}`, "app.js": "app"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}
func TestUploadOrderChangedOnlyAndExpectedOwner(t *testing.T) {
	f := &fakeS3{}
	s := storage(t, f)
	dir := build(t)
	files, err := manifest(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	unchanged := files[0]
	f.head = func(in *awss3.HeadObjectInput) (*awss3.HeadObjectOutput, error) {
		if aws.ToString(in.ExpectedBucketOwner) != "123456789012" || aws.ToString(in.Bucket) != "sandbox-sites" {
			t.Fatal("foreign upload inspection")
		}
		if aws.ToString(in.Key) == "sites/my-app/"+unchanged.relative {
			return &awss3.HeadObjectOutput{ContentLength: aws.Int64(unchanged.size), Metadata: map[string]string{"deployer-sha256": unchanged.digest}, CacheControl: aws.String("no-cache")}, nil
		}
		return nil, &types.NotFound{}
	}
	var keys []string
	f.put = func(in *awss3.PutObjectInput) (*awss3.PutObjectOutput, error) {
		keys = append(keys, aws.ToString(in.Key))
		if aws.ToString(in.ExpectedBucketOwner) != "123456789012" || aws.ToString(in.Bucket) != "sandbox-sites" || in.ACL != "" || aws.ToString(in.CacheControl) != "no-cache" || in.Metadata["deployer-sha256"] == "" {
			t.Fatalf("unsafe put: %+v", in)
		}
		body, err := io.ReadAll(in.Body)
		if err != nil || int64(len(body)) != aws.ToInt64(in.ContentLength) {
			t.Fatal("bad upload body")
		}
		return &awss3.PutObjectOutput{}, nil
	}
	if err := s.Upload(context.Background(), "my-app", dir); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(keys, []string{"sites/my-app/version.json", "sites/my-app/index.html"}) {
		t.Fatalf("wrong changed-file order %v", keys)
	}
}
func TestUploadAccessErrorDoesNotOverwrite(t *testing.T) {
	f := &fakeS3{}
	s := storage(t, f)
	sentinel := errors.New("access denied")
	f.head = func(*awss3.HeadObjectInput) (*awss3.HeadObjectOutput, error) { return nil, sentinel }
	if err := s.Upload(context.Background(), "my-app", build(t)); !errors.Is(err, sentinel) || slices.Contains(f.calls, "put") {
		t.Fatalf("error=%v calls=%v", err, f.calls)
	}
}
func TestPruneAllPagesBeforeDeletingOnlyStale(t *testing.T) {
	f := &fakeS3{}
	s := storage(t, f)
	dir := build(t)
	listed := 0
	f.list = func(in *awss3.ListObjectsV2Input) (*awss3.ListObjectsV2Output, error) {
		listed++
		if aws.ToString(in.ExpectedBucketOwner) != "123456789012" || aws.ToString(in.Prefix) != "sites/my-app/" {
			t.Fatal("unsafe list")
		}
		out := &awss3.ListObjectsV2Output{Name: in.Bucket, Prefix: in.Prefix}
		if in.ContinuationToken == nil {
			out.Contents = []types.Object{{Key: aws.String("sites/my-app/index.html")}, {Key: aws.String("sites/my-app/stale.js")}}
			out.IsTruncated = aws.Bool(true)
			out.NextContinuationToken = aws.String("page2")
		} else {
			if aws.ToString(in.ContinuationToken) != "page2" {
				t.Fatal("bad page token")
			}
			out.Contents = []types.Object{{Key: aws.String("sites/my-app/stale.css")}}
		}
		return out, nil
	}
	f.delete = func(in *awss3.DeleteObjectsInput) (*awss3.DeleteObjectsOutput, error) {
		if listed != 2 || aws.ToString(in.ExpectedBucketOwner) != "123456789012" || aws.ToString(in.Bucket) != "sandbox-sites" {
			t.Fatal("deleted before full list")
		}
		var keys []string
		for _, item := range in.Delete.Objects {
			keys = append(keys, aws.ToString(item.Key))
		}
		if !slices.Equal(keys, []string{"sites/my-app/stale.js", "sites/my-app/stale.css"}) {
			t.Fatalf("unsafe delete %v", keys)
		}
		return &awss3.DeleteObjectsOutput{}, nil
	}
	if err := s.Prune(context.Background(), "my-app", dir); err != nil {
		t.Fatal(err)
	}
}
func TestPruneRejectsForeignAndIncompleteListBeforeDelete(t *testing.T) {
	for _, foreign := range []bool{false, true} {
		f := &fakeS3{}
		s := storage(t, f)
		f.list = func(in *awss3.ListObjectsV2Input) (*awss3.ListObjectsV2Output, error) {
			out := &awss3.ListObjectsV2Output{Name: in.Bucket, Prefix: in.Prefix}
			if foreign {
				out.Contents = []types.Object{{Key: aws.String("sites/other/index.html")}}
			} else {
				out.IsTruncated = aws.Bool(true)
			}
			return out, nil
		}
		if err := s.Prune(context.Background(), "my-app", build(t)); err == nil || slices.Contains(f.calls, "delete") {
			t.Fatalf("prune %v %v", err, f.calls)
		}
	}
}
func TestPrunePerObjectErrorIsFailure(t *testing.T) {
	f := &fakeS3{}
	s := storage(t, f)
	f.list = func(in *awss3.ListObjectsV2Input) (*awss3.ListObjectsV2Output, error) {
		return &awss3.ListObjectsV2Output{Name: in.Bucket, Prefix: in.Prefix, Contents: []types.Object{{Key: aws.String("sites/my-app/stale")}}}, nil
	}
	f.delete = func(*awss3.DeleteObjectsInput) (*awss3.DeleteObjectsOutput, error) {
		return &awss3.DeleteObjectsOutput{Errors: []types.Error{{Code: aws.String("AccessDenied")}}}, nil
	}
	if err := s.Prune(context.Background(), "my-app", build(t)); err == nil {
		t.Fatal("ignored per-object delete error")
	}
}
func TestResolveTrustedArtifactAndCleanup(t *testing.T) {
	f := &fakeS3{}
	s := storage(t, f)
	var archive bytes.Buffer
	w := tar.NewWriter(&archive)
	for name, body := range map[string]string{"index.html": "x", "version.json": `{"version":1}`} {
		if err := w.WriteHeader(&tar.Header{Name: name, Size: int64(len(body)), Mode: 0600}); err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(archive.Bytes())
	key := "artifacts/my-app/sha256-" + hex.EncodeToString(sum[:]) + ".tar"
	f.get = func(in *awss3.GetObjectInput) (*awss3.GetObjectOutput, error) {
		if aws.ToString(in.Bucket) != "sandbox-artifacts" || aws.ToString(in.ExpectedBucketOwner) != "123456789012" || aws.ToString(in.Key) != key {
			t.Fatalf("unsafe artifact get: %+v", in)
		}
		return &awss3.GetObjectOutput{Body: io.NopCloser(bytes.NewReader(archive.Bytes())), ContentLength: aws.Int64(int64(archive.Len()))}, nil
	}
	dir, cleanup, err := s.Resolve(context.Background(), "my-app", key)
	if err != nil {
		t.Fatal(err)
	}
	if err := artifact.ValidateBuild(context.Background(), dir, 1); err != nil {
		t.Fatal(err)
	}
	if err := cleanup(); err != nil {
		t.Fatal(err)
	}
	f.calls = nil
	key = "artifacts/my-app/sha256-" + strings.Repeat("0", 64) + ".tar"
	if _, _, err := s.Resolve(context.Background(), "my-app", key); err == nil {
		t.Fatal("accepted corrupted retained artifact")
	}
	f.calls = nil
	if _, _, err := s.Resolve(context.Background(), "my-app", "artifacts/other/1.tar"); err == nil || len(f.calls) != 0 {
		t.Fatal("foreign artifact fetched")
	}
}
func TestNewChecksIdentityAndBucketRegion(t *testing.T) {
	f := &fakeS3{}
	if _, err := newWithClients(context.Background(), config(), f, &fakeIdentity{account: "999999999999"}); err == nil || len(f.calls) != 0 {
		t.Fatal("wrong account accepted/called S3")
	}
	f.headBucket = func(*awss3.HeadBucketInput) (*awss3.HeadBucketOutput, error) {
		return &awss3.HeadBucketOutput{BucketRegion: aws.String("us-west-2")}, nil
	}
	if _, err := newWithClients(context.Background(), config(), f, &fakeIdentity{}); err == nil {
		t.Fatal("wrong region accepted")
	}
	cfg := config()
	cfg.SiteBucket = cfg.ArtifactBucket
	if _, err := newWithClients(context.Background(), cfg, f, &fakeIdentity{}); err == nil {
		t.Fatal("shared artifact/site bucket accepted")
	}
	if validPrefix("sites/../artifacts") || validBucket("s3://foreign") || validBucket(strings.Repeat("a", 64)) {
		t.Fatal("unsafe config accepted")
	}
}
