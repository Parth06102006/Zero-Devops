package domain

import (
	"context"

	"github.com/aws/aws-sdk-go-v2/service/s3"
)

// UploadClient holds the S3 client and bucket configuration for artifact uploads.
type UploadClient struct {
	S3Client      *s3.Client
	BucketName    string
	PublicBaseURL string
}

// UploadUsecase defines the interface for uploading artifacts.
type UploadUsecase interface {
	UploadImage(filePath string) (string, error)
}

// StaticArtifactPublisher stores a generated static-site archive immutably.
type StaticArtifactPublisher interface {
	Publish(ctx context.Context, projectKey string, buildNumber int64, siteDir string) (artifactKey, sha256 string, err error)
}

// ImageArtifactPublisher pushes a built image and returns its immutable digest.
type ImageArtifactPublisher interface {
	Publish(ctx context.Context, projectKey, deploymentID, localImageTag string) (imageDigest string, err error)
}

type BuildArtifactType string

const (
	BuildArtifactStatic  BuildArtifactType = "static"
	BuildArtifactDynamic BuildArtifactType = "dynamic"
)

// BuildArtifact is the immutable artifact reference produced by the build stage.
type BuildArtifact struct {
	Type        BuildArtifactType
	ArtifactKey string
	ImageDigest string
	SHA256      string
	BuildNumber int64
	ProjectKey  string
	Generation  int64
}
