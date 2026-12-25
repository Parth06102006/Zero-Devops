package domain

import (
	"context"
)

// StaticArtifactPublisher stores a generated static-site archive immutably.
type StaticArtifactPublisher interface {
	Publish(ctx context.Context, projectKey string, buildNumber int64, siteDir string) (artifactKey, sha256 string, err error)
}

// ImageArtifactPublisher pushes a built image and returns its immutable digest.
type ImageArtifactPublisher interface {
	Publish(ctx context.Context, projectKey, deploymentID, localImageTag string) (imageDigest string, err error)
}

// BuildArtifactType distinguishes static archives from container images.
type BuildArtifactType string

const (
	// BuildArtifactStatic identifies a static archive build output.
	BuildArtifactStatic BuildArtifactType = "static"
	// BuildArtifactDynamic identifies an immutable container image.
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
