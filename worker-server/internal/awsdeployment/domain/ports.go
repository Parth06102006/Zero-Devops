package domain

import "context"

// TODO: add Pull to ImageRegistry when the build cache is implemented:
//   Pull(ctx context.Context, project, digest, destPath string) error

// ImageRegistry stores container images, one repository per project.
//
// CI owns building and pushing images. The deployer derives the trusted
// repository, verifies that the supplied immutable digest already exists, and
// never pushes or deploys a mutable tag. CI must ensure the repository exists
// before pushing; the deployer's EnsureRepo call runs after the push.
type ImageRegistry interface {
	// EnsureRepo creates the project's repository if it is missing and
	// returns its URI. Safe to call on every deploy; an existing repository is
	// success.
	EnsureRepo(ctx context.Context, project string) (repoURI string, err error)

	// ImageExists reports whether this immutable digest is present in repoURI.
	// Implementations must not accept a caller-supplied foreign repository.
	ImageExists(ctx context.Context, repoURI, digest string) (bool, error)
}

// ServiceRunner runs a project's container (ECS in this repo).
type ServiceRunner interface {
	// EnsureService creates the service and its routing if they do not exist yet.
	EnsureService(ctx context.Context, project string) error

	// CurrentRevision returns the revision running now, used as the rollback
	// target. Returns "" when nothing is deployed yet (first deploy).
	CurrentRevision(ctx context.Context, project string) (string, error)

	// Deploy rolls out imageRef (repoURI@sha256:...) with the given build
	// number exposed to the app, and returns the new revision.
	Deploy(ctx context.Context, project, imageRef string, version int) (revision string, err error)

	// WaitStable blocks until the rollout has finished, or returns an error
	// on failure or timeout.
	WaitStable(ctx context.Context, project string) error

	// Rollback points the service back at an earlier revision.
	Rollback(ctx context.Context, project, revision string) error

	// Endpoint returns the public base URL of the deployed service.
	Endpoint(ctx context.Context, project string) (string, error)
}

// SiteStore holds static files (S3 in this repo).
type SiteStore interface {
	// Upload adds or overwrites the files from srcDir under the project's
	// prefix. Assets first, index.html last.
	Upload(ctx context.Context, project, srcDir string) error

	// Prune deletes files under the project's prefix that are not in srcDir.
	// Call only after the new version has been verified.
	Prune(ctx context.Context, project, srcDir string) error
}

// CDN serves the static files (CloudFront in this repo).
type CDN interface {
	// Invalidate drops cached copies of the given paths.
	Invalidate(ctx context.Context, paths []string) error
}

// StaticArtifacts resolves a retained build artifact into a private local
// directory. It must restrict keys to the trusted project namespace and extract
// archives safely with resource limits. Cleanup removes only that private copy.
// The source object must be immutable and retained for rollback.
type StaticArtifacts interface {
	Resolve(ctx context.Context, project, artifactKey string) (directory string, cleanup func() error, err error)
}

// StaticCDN invalidates only the project's hosting namespace and waits until
// invalidation completes. Failure may mean it applied remotely; rollback must
// not assume otherwise. It must invalidate all affected mutable paths and `/`.
type StaticCDN interface {
	InvalidateProject(ctx context.Context, project string) error
}

// StaticEndpoint returns the configured public base URL for a project.
// Implementations must not derive it from an arbitrary request URL.
type StaticEndpoint interface {
	Endpoint(ctx context.Context, project string) (string, error)
}

// VersionChecker asks a running service or site which version it serves.
type VersionChecker interface {
	// Version fetches the version string served at url.
	Version(ctx context.Context, url string) (string, error)
}

// ReleaseStore is the history of deployments.
type ReleaseStore interface {
	// Save creates or updates a release record.
	Save(ctx context.Context, r Release) error
	LatestLive(ctx context.Context, project string) (Release, error)
	GetLatest(ctx context.Context, project string) (Release, error)
	GetAttempt(ctx context.Context, project string, version int) (Release, error)
}

// Locker prevents two deploys of the same project running at once.
type Locker interface {
	// Lock returns ErrLocked if the project is already locked.
	Lock(ctx context.Context, project string) error

	// Unlock releases the lock. Call it with defer right after a successful Lock.
	Unlock(ctx context.Context, project string) error
}
