package domain

// Environment for testing the pipeline
type Environment string

const (
	Sandbox    Environment = "sandbox"
	Production Environment = "production"
)

type DeployType string

const (
	Static  DeployType = "static"
	Dynamic DeployType = "dynamic"
)

// DeployRequest Struct where the Request of the Project is checked and validated
type DeployRequest struct {
	Project string     `json:"project"`
	Type    DeployType `json:"type"`
	Version int        `json:"version"`

	// ImageDigest is the CI-supplied immutable image identity for a
	// dynamic deploy. CI owns the build and push; the deployer only verifies
	// that this digest already exists in the project's trusted repository.
	ImageDigest string `json:"image_digest,omitempty"`

	// BuildahPath and DigestFile are the legacy local/testing compatibility
	// mode. They are mutually exclusive with ImageDigest and are never used to
	// push an image.
	BuildahPath string `json:"buildah_path,omitempty"`
	DigestFile  string `json:"digest_file,omitempty"`

	// ArtifactKey is the retained S3 build tarball key for static deployment.
	// It is mutually exclusive with the legacy local DistPath.
	ArtifactKey string `json:"artifact_key,omitempty"`
	DistPath    string `json:"dist_path,omitempty"`
}
