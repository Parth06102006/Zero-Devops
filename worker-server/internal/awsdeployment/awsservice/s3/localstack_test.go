package s3

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"Zero_Devops/worker_server/internal/artifacts"
	"Zero_Devops/worker_server/internal/awsdeployment/artifact"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"
)

func TestLocalStackS3ArtifactResolveAndSiteUpload(t *testing.T) {
	endpoint := os.Getenv("AWS_EMULATOR_ENDPOINT")
	if endpoint == "" {
		t.Skip("set AWS_EMULATOR_ENDPOINT to run LocalStack integration test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	sdk, err := awsconfig.LoadDefaultConfig(ctx, awsconfig.WithRegion("us-east-1"), awsconfig.WithCredentialsProvider(credentials.NewStaticCredentialsProvider("test", "test", "")))
	if err != nil {
		t.Fatal(err)
	}
	store, err := New(ctx, Config{AccountID: "000000000000", Region: "us-east-1", EndpointURL: endpoint,
		ArtifactBucket: "zero-devops-artifacts", ArtifactPrefix: "artifacts", SiteBucket: "zero-devops-sites", SitePrefix: "sites",
		Limits: artifact.Limits{ArchiveBytes: 10 << 20, ExpandedBytes: 10 << 20, Entries: 100}}, sdk)
	if err != nil {
		t.Fatal(err)
	}
	project := fmt.Sprintf("it-%x", time.Now().UnixNano())
	site := t.TempDir()
	if err := os.WriteFile(filepath.Join(site, "index.html"), []byte("<h1>emulator</h1>"), 0o600); err != nil {
		t.Fatal(err)
	}
	archivePath := filepath.Join(t.TempDir(), "site.tar.gz")
	digest, _, err := artifacts.BuildStaticArchive(ctx, site, 17, archivePath)
	if err != nil {
		t.Fatal(err)
	}
	body, err := os.Open(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = body.Close() }()
	key := "artifacts/" + project + "/sha256-" + digest + ".tar.gz"
	archiveInfo, err := body.Stat()
	if err != nil {
		t.Fatal(err)
	}
	client := awss3.NewFromConfig(sdk, func(options *awss3.Options) {
		options.BaseEndpoint = aws.String(endpoint)
		options.UsePathStyle = true
	})
	if _, err := client.PutObject(ctx, &awss3.PutObjectInput{Bucket: aws.String("zero-devops-artifacts"), Key: aws.String(key), Body: body, ContentLength: aws.Int64(archiveInfo.Size())}); err != nil {
		t.Fatal(err)
	}
	resolved, cleanup, err := store.Resolve(ctx, project, key)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cleanup() }()
	index, err := os.ReadFile(filepath.Join(resolved, "index.html"))
	if err != nil || string(index) != "<h1>emulator</h1>" {
		t.Fatalf("resolved index = %q, %v", index, err)
	}
	version, err := os.ReadFile(filepath.Join(resolved, "version.json"))
	if err != nil || !strings.Contains(string(version), `"version":17`) {
		t.Fatalf("resolved version metadata = %q, %v", version, err)
	}
	if err := store.Upload(ctx, project, resolved); err != nil {
		t.Fatal(err)
	}
	if err := store.Upload(ctx, project, resolved); err != nil {
		t.Fatalf("idempotent site upload: %v", err)
	}
}
