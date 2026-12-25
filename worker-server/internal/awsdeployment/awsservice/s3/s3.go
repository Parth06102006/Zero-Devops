// Package s3 implements static artifacts and site storage in trusted S3 buckets.
// It is not wired into the executable; bucket policy and retention are required.
package s3

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/arn"
	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/aws-sdk-go-v2/service/sts"

	"Zero_Devops/worker_server/internal/awsdeployment/artifact"
	"Zero_Devops/worker_server/internal/awsdeployment/domain"
	"Zero_Devops/worker_server/internal/awsdeployment/routing"
)

const maxPruneKeys = 100000

const versionFilename = "version.json"

const indexFilename = "index.html"

type api interface {
	Options() awss3.Options
	HeadBucket(context.Context, *awss3.HeadBucketInput, ...func(*awss3.Options)) (*awss3.HeadBucketOutput, error)
	GetObject(context.Context, *awss3.GetObjectInput, ...func(*awss3.Options)) (*awss3.GetObjectOutput, error)
	HeadObject(context.Context, *awss3.HeadObjectInput, ...func(*awss3.Options)) (*awss3.HeadObjectOutput, error)
	PutObject(context.Context, *awss3.PutObjectInput, ...func(*awss3.Options)) (*awss3.PutObjectOutput, error)
	ListObjectsV2(context.Context, *awss3.ListObjectsV2Input, ...func(*awss3.Options)) (*awss3.ListObjectsV2Output, error)
	DeleteObjects(context.Context, *awss3.DeleteObjectsInput, ...func(*awss3.Options)) (*awss3.DeleteObjectsOutput, error)
}
type identityAPI interface {
	GetCallerIdentity(context.Context, *sts.GetCallerIdentityInput, ...func(*sts.Options)) (*sts.GetCallerIdentityOutput, error)
}

// Config keeps retained artifacts in a different bucket from mutable site
// content. Bucket versioning and immutable CI artifact names are prerequisites.
// The site prefix must be exclusively owned by the deployer, never mixed with
// unrelated objects. All API requests assert ExpectedBucketOwner.
type Config struct {
	AccountID, Region, EndpointURL string
	ArtifactBucket, ArtifactPrefix string
	SiteBucket, SitePrefix         string
	TempRoot                       string
	Limits                         artifact.Limits
}

// Store implements storage operations for the deployment worker.
type Store struct {
	client api
	cfg    Config
}

var bucketName = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$`)
var keyName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]*$`)

func validPrefix(prefix string) bool {
	if prefix == "" || path.Clean(prefix) != prefix || strings.HasPrefix(prefix, "/") {
		return false
	}
	for _, part := range strings.Split(prefix, "/") {
		if part == "." || part == ".." || !keyName.MatchString(part) {
			return false
		}
	}
	return true
}
func validBucket(bucket string) bool {
	return bucketName.MatchString(bucket) && !strings.Contains(bucket, "..") && !strings.Contains(bucket, ".-") && !strings.Contains(bucket, "-.") &&
		!strings.Contains(bucket, "--x-s3")
}

// New verifies identity and read-only bucket owner/region metadata. Construction
// makes AWS calls but never creates a bucket or changes its policy.
func New(ctx context.Context, cfg Config, sdk aws.Config) (*Store, error) {
	endpoint := func(o *awss3.Options) {
		if cfg.EndpointURL != "" {
			o.BaseEndpoint = aws.String(cfg.EndpointURL)
			o.UsePathStyle = true
		}
	}
	stsEndpoint := func(o *sts.Options) {
		if cfg.EndpointURL != "" {
			o.BaseEndpoint = aws.String(cfg.EndpointURL)
		}
	}
	return newWithClients(ctx, cfg, awss3.NewFromConfig(sdk, endpoint), sts.NewFromConfig(sdk, stsEndpoint))
}
func validExtractionLimits(limits artifact.Limits) bool {
	return limits.ArchiveBytes >= 1 && limits.ArchiveBytes <= 1<<30 && limits.ExpandedBytes >= 1 &&
		limits.ExpandedBytes <= 1<<30 && limits.Entries >= 1 && limits.Entries <= 10000
}

func newWithClients(ctx context.Context, cfg Config, client api, identity identityAPI) (*Store, error) {
	if client == nil || identity == nil || len(cfg.AccountID) != 12 || strings.Trim(cfg.AccountID, "0123456789") != "" || cfg.Region == "" ||
		client.Options().Region != cfg.Region || strings.HasPrefix(cfg.Region, "cn-") || strings.HasPrefix(cfg.Region, "us-gov-") ||
		!validBucket(cfg.ArtifactBucket) || !validBucket(cfg.SiteBucket) || cfg.ArtifactBucket == cfg.SiteBucket || !validPrefix(cfg.ArtifactPrefix) ||
		!validPrefix(cfg.SitePrefix) || !validExtractionLimits(cfg.Limits) {
		return nil, errors.New("s3: invalid clients, account, region, distinct buckets, prefixes or extraction limits")
	}
	if err := verifyCaller(ctx, identity, cfg.AccountID); err != nil {
		return nil, err
	}
	if err := verifyBuckets(ctx, client, cfg); err != nil {
		return nil, err
	}
	return &Store{client: client, cfg: cfg}, nil
}

func verifyCaller(ctx context.Context, identity identityAPI, accountID string) error {
	out, err := identity.GetCallerIdentity(ctx, &sts.GetCallerIdentityInput{})
	if err != nil {
		return fmt.Errorf("s3: verify caller identity: %w", err)
	}
	if out == nil || aws.ToString(out.Account) != accountID {
		return errors.New("s3: caller account mismatch")
	}
	id, err := arn.Parse(aws.ToString(out.Arn))
	if err != nil || id.Partition != "aws" || id.AccountID != accountID || (id.Service != "sts" && id.Service != "iam") {
		return errors.New("s3: caller ARN mismatch")
	}
	return nil
}

func verifyBuckets(ctx context.Context, client api, cfg Config) error {
	for _, bucket := range []string{cfg.ArtifactBucket, cfg.SiteBucket} {
		out, err := client.HeadBucket(ctx, &awss3.HeadBucketInput{Bucket: aws.String(bucket), ExpectedBucketOwner: aws.String(cfg.AccountID)})
		if err != nil {
			return fmt.Errorf("s3: verify bucket owner: %w", err)
		}
		if out == nil || aws.ToString(out.BucketRegion) != cfg.Region {
			return errors.New("s3: bucket region mismatch")
		}
	}
	return nil
}

// Resolve fetches only a retained project artifact, asserts bucket ownership,
// and safely extracts its bounded contents into a private temporary directory.
func (s *Store) Resolve(ctx context.Context, project, key string) (string, func() error, error) {
	identity, err := artifact.ContentDigest(s.cfg.ArtifactPrefix, project, key)
	if err != nil {
		return "", nil, err
	}
	out, err := s.client.GetObject(ctx, &awss3.GetObjectInput{Bucket: aws.String(s.cfg.ArtifactBucket), Key: aws.String(key),
		ExpectedBucketOwner: aws.String(s.cfg.AccountID)})
	if err != nil {
		return "", nil, fmt.Errorf("s3: get retained artifact: %w", err)
	}
	if out == nil || out.Body == nil {
		return "", nil, errors.New("s3: empty artifact response")
	}
	defer func() { _ = out.Body.Close() }()
	if aws.ToInt64(out.ContentLength) > s.cfg.Limits.ArchiveBytes {
		return "", nil, errors.New("s3: artifact exceeds configured input limit")
	}
	hash := sha256.New()
	counted := &countingReader{reader: io.TeeReader(out.Body, hash)}
	dir, cleanup, err := artifact.Extract(ctx, counted, s.cfg.TempRoot, s.cfg.Limits)
	if err != nil {
		return "", nil, err
	}
	// Verify the entire source object, not just tar's logical end, so a mutable
	// or corrupted object cannot silently change the retained rollback build.
	_, err = io.Copy(io.Discard, io.LimitReader(counted, s.cfg.Limits.ArchiveBytes-counted.bytes+1))
	if err != nil || counted.bytes > s.cfg.Limits.ArchiveBytes || hex.EncodeToString(hash.Sum(nil)) != identity {
		return "", nil, errors.Join(errors.New("s3: retained artifact SHA-256 or byte limit mismatch"), err, cleanup())
	}
	return dir, cleanup, nil
}

type countingReader struct {
	reader io.Reader
	bytes  int64
}

func (r *countingReader) Read(p []byte) (int, error) {
	n, err := r.reader.Read(p)
	r.bytes += int64(n)
	return n, err
}

type file struct {
	relative, absolute, digest string
	size                       int64
}

func safeManifestPath(rel string) bool {
	for _, part := range strings.Split(rel, "/") {
		if !keyName.MatchString(part) || part == "." || part == ".." {
			return false
		}
	}
	return true
}

func manifest(ctx context.Context, dir string) ([]file, error) {
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("s3: private regular build directory required")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	var files []file
	var total int64
	err = filepath.WalkDir(dir, func(name string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		if !entry.Type().IsRegular() {
			return errors.New("s3: symlinks and special files forbidden")
		}
		rel, err := filepath.Rel(dir, name)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if !safeManifestPath(rel) {
			return errors.New("s3: unsafe build filename")
		}
		f, err := root.Open(rel)
		if err != nil {
			return err
		}
		hash := sha256.New()
		n, copyErr := io.Copy(hash, io.LimitReader(f, (1<<30)+1))
		closeErr := f.Close()
		if err := errors.Join(copyErr, closeErr); err != nil {
			return err
		}
		total += n
		if total > 1<<30 || len(files) >= 10000 {
			return errors.New("s3: build exceeds manifest limits")
		}
		files = append(files, file{relative: rel, absolute: name, digest: hex.EncodeToString(hash.Sum(nil)), size: n})
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, errors.New("s3: empty build")
	}
	// All assets, then version.json, then index.html as the final activation.
	rank := func(name string) int {
		if name == indexFilename {
			return 2
		}
		if name == versionFilename {
			return 1
		}
		return 0
	}
	slices.SortFunc(files, func(a, b file) int {
		if rank(a.relative) != rank(b.relative) {
			return rank(a.relative) - rank(b.relative)
		}
		return strings.Compare(a.relative, b.relative)
	})
	return files, nil
}
func (s *Store) prefix(project string) (string, error) {
	if err := routing.ValidateProject(project); err != nil {
		return "", err
	}
	return s.cfg.SitePrefix + "/" + project + "/", nil
}

// Upload skips unchanged objects by the deployer's SHA-256 metadata. The source
// is a private immutable copy, not an untrusted live filesystem. All objects
// use no-cache (mutable filenames are allowed) and no public ACLs.
func (s *Store) Upload(ctx context.Context, project, dir string) error {
	prefix, err := s.prefix(project)
	if err != nil {
		return err
	}
	files, err := manifest(ctx, dir)
	if err != nil {
		return err
	}
	for _, f := range files {
		if err := ctx.Err(); err != nil {
			return err
		}
		key := prefix + f.relative
		head, err := s.client.HeadObject(ctx, &awss3.HeadObjectInput{Bucket: aws.String(s.cfg.SiteBucket), Key: aws.String(key),
			ExpectedBucketOwner: aws.String(s.cfg.AccountID)})
		if err == nil {
			if head == nil {
				return errors.New("s3: empty head-object response")
			}
			if head.Metadata["deployer-sha256"] == f.digest && aws.ToInt64(head.ContentLength) == f.size && aws.ToString(head.CacheControl) == "no-cache" {
				continue
			}
		} else {
			var missing *types.NotFound
			if !errors.As(err, &missing) {
				return fmt.Errorf("s3: inspect site object: %w", err)
			}
		}
		body, err := os.Open(f.absolute)
		if err != nil {
			return err
		}
		contentType := mime.TypeByExtension(path.Ext(f.relative))
		if contentType == "" {
			contentType = "application/octet-stream"
		}
		_, putErr := s.client.PutObject(ctx, &awss3.PutObjectInput{Bucket: aws.String(s.cfg.SiteBucket), Key: aws.String(key),
			ExpectedBucketOwner: aws.String(s.cfg.AccountID), Body: body, ContentLength: aws.Int64(f.size), ContentType: aws.String(contentType),
			CacheControl: aws.String("no-cache"), Metadata: map[string]string{"deployer-sha256": f.digest}})
		if err := errors.Join(putErr, body.Close()); err != nil {
			return fmt.Errorf("s3: upload site object (may have applied): %w", err)
		}
	}
	return nil
}

// Prune validates the complete paginated list before deleting stale objects in
// the exclusively-owned site prefix. Artifacts are in a distinct bucket and
// cannot be pruned. The caller must have verified the served build first.
func (s *Store) Prune(ctx context.Context, project, dir string) error {
	prefix, err := s.prefix(project)
	if err != nil {
		return err
	}
	files, err := manifest(ctx, dir)
	if err != nil {
		return err
	}
	keep := map[string]bool{}
	for _, f := range files {
		keep[prefix+f.relative] = true
	}
	var stale []types.ObjectIdentifier
	seenKeys := map[string]bool{}
	seenTokens := map[string]bool{}
	var token *string
	for {
		out, err := s.client.ListObjectsV2(ctx, &awss3.ListObjectsV2Input{Bucket: aws.String(s.cfg.SiteBucket), Prefix: aws.String(prefix),
			ExpectedBucketOwner: aws.String(s.cfg.AccountID), ContinuationToken: token})
		if err != nil {
			return fmt.Errorf("s3: list site objects: %w", err)
		}
		if out == nil || aws.ToString(out.Name) != s.cfg.SiteBucket || aws.ToString(out.Prefix) != prefix {
			return errors.New("s3: unexpected list-objects response")
		}
		for _, object := range out.Contents {
			key := aws.ToString(object.Key)
			if !strings.HasPrefix(key, prefix) || key == prefix || seenKeys[key] {
				return errors.New("s3: foreign or repeated object in site listing")
			}
			seenKeys[key] = true
			if len(seenKeys) > maxPruneKeys {
				return errors.New("s3: too many site objects to prune safely")
			}
			if !keep[key] {
				stale = append(stale, types.ObjectIdentifier{Key: aws.String(key)})
			}
		}
		next := aws.ToString(out.NextContinuationToken)
		if !aws.ToBool(out.IsTruncated) {
			if next != "" {
				return errors.New("s3: inconsistent pagination response")
			}
			break
		}
		if next == "" || seenTokens[next] {
			return errors.New("s3: incomplete or cyclic pagination response")
		}
		seenTokens[next] = true
		token = aws.String(next)
	}
	return s.deleteStaleObjects(ctx, stale)
}

func (s *Store) deleteStaleObjects(ctx context.Context, stale []types.ObjectIdentifier) error {
	const maxDeleteBatch = 1000
	for start := 0; start < len(stale); start += maxDeleteBatch {
		out, err := s.client.DeleteObjects(ctx, &awss3.DeleteObjectsInput{Bucket: aws.String(s.cfg.SiteBucket),
			ExpectedBucketOwner: aws.String(s.cfg.AccountID), Delete: &types.Delete{Objects: stale[start:min(start+maxDeleteBatch, len(stale))], Quiet: aws.Bool(true)}})
		if err != nil {
			return fmt.Errorf("s3: prune stale objects: %w", err)
		}
		if out == nil || len(out.Errors) != 0 {
			return errors.New("s3: prune returned per-object errors")
		}
	}
	return nil
}

var _ domain.StaticArtifacts = (*Store)(nil)
var _ domain.SiteStore = (*Store)(nil)
