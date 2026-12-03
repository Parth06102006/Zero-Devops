package artifacts

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

type putObjectAPI interface {
	PutObject(context.Context, *s3.PutObjectInput, ...func(*s3.Options)) (*s3.PutObjectOutput, error)
	HeadObject(context.Context, *s3.HeadObjectInput, ...func(*s3.Options)) (*s3.HeadObjectOutput, error)
}

// StaticPublisher uploads a content-addressed archive to a private artifact bucket.
type StaticPublisher struct {
	client putObjectAPI
	bucket string
}

func NewStaticPublisher(client putObjectAPI, bucket string) *StaticPublisher {
	return &StaticPublisher{client: client, bucket: bucket}
}

func (p *StaticPublisher) Publish(ctx context.Context, projectKey string, buildNumber int64, siteDir string) (string, string, error) {
	if p == nil || p.client == nil || strings.TrimSpace(p.bucket) == "" || !awsProjectKeyPattern.MatchString(projectKey) {
		return "", "", errors.New("static publisher requires an S3 client, bucket, and valid project key")
	}
	tempDir, err := os.MkdirTemp("", "zd-static-artifact-")
	if err != nil {
		return "", "", err
	}
	defer func() { _ = os.RemoveAll(tempDir) }()
	archivePath := filepath.Join(tempDir, "site.tar.gz")
	digest, _, err := BuildStaticArchive(ctx, siteDir, buildNumber, archivePath)
	if err != nil {
		return "", "", err
	}
	file, err := os.Open(archivePath)
	if err != nil {
		return "", "", err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return "", "", err
	}
	key := "artifacts/" + projectKey + "/sha256-" + digest + ".tar.gz"
	_, err = p.client.PutObject(ctx, &s3.PutObjectInput{
		Bucket: aws.String(p.bucket), Key: aws.String(key), Body: file, ContentLength: aws.Int64(info.Size()),
		ContentType: aws.String("application/gzip"), Metadata: map[string]string{"sha256": digest}, IfNoneMatch: aws.String("*"),
	})
	if err != nil {
		existing, headErr := p.client.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(p.bucket), Key: aws.String(key)})
		if headErr == nil && existing != nil && existing.Metadata["sha256"] == digest && aws.ToInt64(existing.ContentLength) == info.Size() {
			return key, digest, nil
		}
		return "", "", fmt.Errorf("upload static artifact: %w", errors.Join(err, headErr))
	}
	return key, digest, nil
}

// ECRRegistry is the AWS-facing boundary used by ImagePublisher.
type ECRRegistry interface {
	EnsureRepository(context.Context, string) (string, error)
	Authorization(context.Context, string) (username, password string, err error)
	ImageDigest(context.Context, string, string) (string, error)
}

// BuildahRunner executes one Buildah command. Stdin carries registry secrets;
// they are never placed in arguments or environment variables.
type BuildahRunner interface {
	Run(context.Context, string, ...string) error
}

type commandBuildah struct{}

func (commandBuildah) Run(ctx context.Context, stdin string, args ...string) error {
	cmd := exec.CommandContext(ctx, "buildah", args...) //nolint:gosec // args are constructed and validated by ImagePublisher.
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	if output, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("buildah %s: %w: %s", args[0], err, strings.TrimSpace(string(output)))
	}
	return nil
}

var (
	awsProjectKeyPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,37}[a-z0-9]$`)
	imageDigestPattern   = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	localImagePattern    = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_./:-]{0,254}$`)
)

// ImagePublisher pushes a local image under a deployment-derived immutable tag.
type ImagePublisher struct {
	registry ECRRegistry
	runner   BuildahRunner
}

func NewImagePublisher(registry ECRRegistry, runner BuildahRunner) *ImagePublisher {
	if runner == nil {
		runner = commandBuildah{}
	}
	return &ImagePublisher{registry: registry, runner: runner}
}

func (p *ImagePublisher) Publish(ctx context.Context, projectKey, deploymentID, localImageTag string) (string, error) {
	if p == nil || p.registry == nil || !awsProjectKeyPattern.MatchString(projectKey) || strings.TrimSpace(deploymentID) == "" || !localImagePattern.MatchString(localImageTag) {
		return "", errors.New("image publisher requires a registry, valid project, deployment ID, and local image tag")
	}
	repository, err := p.registry.EnsureRepository(ctx, projectKey)
	if err != nil {
		return "", fmt.Errorf("ensure ECR repository: %w", err)
	}
	parsed, err := url.Parse("https://" + repository)
	if err != nil || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || !strings.HasSuffix(parsed.Path, "/"+projectKey) {
		return "", errors.New("ECR returned an invalid trusted repository URI")
	}
	username, password, err := p.registry.Authorization(ctx, parsed.Host)
	if err != nil {
		return "", fmt.Errorf("get ECR authorization: %w", err)
	}
	if username == "" || password == "" {
		return "", errors.New("ECR returned empty registry credentials")
	}
	authDir, err := os.MkdirTemp("", "zd-ecr-auth-")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.RemoveAll(authDir) }()
	authFile := filepath.Join(authDir, "auth.json")
	if err := p.runner.Run(ctx, password, "login", "--authfile", authFile, "--username", username, "--password-stdin", parsed.Host); err != nil {
		return "", fmt.Errorf("authenticate to ECR: %w", err)
	}
	tagHash := sha256.Sum256([]byte(deploymentID))
	tag := "deploy-" + hex.EncodeToString(tagHash[:])
	pushErr := p.runner.Run(ctx, "", "push", "--authfile", authFile, localImageTag, "docker://"+repository+":"+tag)
	digest, err := p.registry.ImageDigest(ctx, repository, tag)
	if err != nil {
		if pushErr != nil {
			return "", errors.Join(fmt.Errorf("push image to ECR: %w", pushErr), fmt.Errorf("resolve ECR image digest: %w", err))
		}
		return "", fmt.Errorf("resolve ECR image digest: %w", err)
	}
	if pushErr != nil && !imageDigestPattern.MatchString(digest) {
		return "", fmt.Errorf("push image to ECR: %w", pushErr)
	}
	if !imageDigestPattern.MatchString(digest) {
		return "", errors.New("ECR returned an invalid immutable image digest")
	}
	return digest, nil
}
