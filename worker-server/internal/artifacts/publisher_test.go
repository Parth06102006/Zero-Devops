package artifacts

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

type fakePutObjectClient struct {
	input *s3.PutObjectInput
	body  []byte
	err   error
}

func (f *fakePutObjectClient) PutObject(_ context.Context, input *s3.PutObjectInput, _ ...func(*s3.Options)) (*s3.PutObjectOutput, error) {
	f.input = input
	if input.Body != nil {
		f.body, _ = io.ReadAll(input.Body)
	}
	return &s3.PutObjectOutput{}, f.err
}

type fakeECR struct {
	repository string
	username   string
	password   string
	digest     string
	askedTag   string
}

func (f *fakeECR) EnsureRepository(_ context.Context, _ string) (string, error) {
	return f.repository, nil
}
func (f *fakeECR) Authorization(_ context.Context, host string) (string, string, error) {
	if host != strings.SplitN(f.repository, "/", 2)[0] {
		return "", "", fmt.Errorf("unexpected auth host %q", host)
	}
	return f.username, f.password, nil
}
func (f *fakeECR) ImageDigest(_ context.Context, _ string, tag string) (string, error) {
	f.askedTag = tag
	return f.digest, nil
}

type fakeBuildah struct {
	calls [][]string
	stdin []string
	err   error
}

func (f *fakeBuildah) Run(_ context.Context, stdin string, args ...string) error {
	f.stdin = append(f.stdin, stdin)
	f.calls = append(f.calls, append([]string(nil), args...))
	return f.err
}

func TestStaticPublisherUploadsContentAddressedValidatedArchive(t *testing.T) {
	site := t.TempDir()
	if err := os.WriteFile(filepath.Join(site, "index.html"), []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	client := &fakePutObjectClient{}
	publisher := NewStaticPublisher(client, "artifact-bucket")
	key, digest, err := publisher.Publish(context.Background(), "proj-abc", 7, site)
	if err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256(client.body)
	wantDigest := hex.EncodeToString(hash[:])
	if digest != wantDigest || key != "artifacts/proj-abc/sha256-"+wantDigest+".tar.gz" {
		t.Fatalf("Publish() = (%q, %q), want content-addressed key and digest %q", key, digest, wantDigest)
	}
	if aws.ToString(client.input.Bucket) != "artifact-bucket" || aws.ToString(client.input.Key) != key || client.input.Metadata["sha256"] != wantDigest {
		t.Fatalf("PutObject input does not bind bucket, key, and digest: %+v", client.input)
	}
}

func TestStaticPublisherDoesNotUploadInvalidSite(t *testing.T) {
	client := &fakePutObjectClient{}
	_, _, err := NewStaticPublisher(client, "artifact-bucket").Publish(context.Background(), "proj-abc", 7, t.TempDir())
	if err == nil || client.input != nil {
		t.Fatalf("invalid site upload = err %v, input %+v; want error without S3 call", err, client.input)
	}
}

func TestImagePublisherPushesImmutableTagAndKeepsPasswordOutOfArguments(t *testing.T) {
	registry := &fakeECR{repository: "123456789012.dkr.ecr.us-east-1.amazonaws.com/apps/proj-abc", username: "AWS", password: "secret-token", digest: "sha256:" + strings.Repeat("a", 64)}
	buildah := &fakeBuildah{}
	publisher := NewImagePublisher(registry, buildah)
	got, err := publisher.Publish(context.Background(), "proj-abc", "dep-01", "deploy-dep-01:latest")
	if err != nil {
		t.Fatal(err)
	}
	if got != registry.digest || registry.askedTag == "" || len(buildah.calls) != 2 {
		t.Fatalf("Publish() digest=%q tag=%q calls=%v", got, registry.askedTag, buildah.calls)
	}
	if buildah.stdin[0] != registry.password {
		t.Fatalf("login stdin = %q, want the short-lived registry token", buildah.stdin[0])
	}
	joined := strings.Join(buildah.calls[0], " ") + " " + strings.Join(buildah.calls[1], " ")
	loginAuthFile := flagValue(buildah.calls[0], "--authfile")
	pushAuthFile := flagValue(buildah.calls[1], "--authfile")
	if strings.Contains(joined, registry.password) || !strings.Contains(joined, "--password-stdin") || !strings.Contains(joined, "docker://"+registry.repository+":"+registry.askedTag) || loginAuthFile == "" || loginAuthFile != pushAuthFile {
		t.Fatalf("Buildah arguments leaked credentials, persisted auth, or used wrong image ref: %q", joined)
	}
	if _, err := os.Stat(loginAuthFile); !os.IsNotExist(err) {
		t.Fatalf("temporary registry auth file remains after push: stat error %v", err)
	}
	tagHash := sha256.Sum256([]byte("dep-01"))
	wantTag := "deploy-" + hex.EncodeToString(tagHash[:])
	if registry.askedTag != wantTag {
		t.Fatalf("ECR tag = %q, want stable deployment-derived tag %q", registry.askedTag, wantTag)
	}
}

func flagValue(args []string, name string) string {
	for i := 0; i+1 < len(args); i++ {
		if args[i] == name {
			return args[i+1]
		}
	}
	return ""
}

func TestImagePublisherRejectsInvalidDigest(t *testing.T) {
	registry := &fakeECR{repository: "123456789012.dkr.ecr.us-east-1.amazonaws.com/apps/proj-abc", username: "AWS", password: "token", digest: "sha256:bad"}
	buildah := &fakeBuildah{}
	if _, err := NewImagePublisher(registry, buildah).Publish(context.Background(), "proj-abc", "dep-01", "deploy-dep-01:latest"); err == nil {
		t.Fatal("image publisher accepted a malformed registry digest")
	}
}
