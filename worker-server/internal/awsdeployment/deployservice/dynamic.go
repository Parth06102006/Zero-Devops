package deployservice

import (
	"context"
	"fmt"
	"strconv"

	"Zero_Devops/worker_server/internal/awsdeployment/digest"
	"Zero_Devops/worker_server/internal/awsdeployment/domain"
)

// DynamicDependencies are the adapters required for a dynamic deployment.
type DynamicDependencies struct {
	Registry       domain.ImageRegistry
	Runner         domain.ServiceRunner
	VersionChecker domain.VersionChecker
}

// DeployDynamic deploys a CI-pushed immutable image digest. CI owns building
// and pushing; this function only ensures the trusted project repository,
// verifies that imageDigest already exists, and rolls the service back if it
// becomes unhealthy or serves a version other than the requested one.
//
// A missing digest fails closed with domain.ErrImageNotFound before any service
// or routing mutation. The deployer never pushes and never deploys a mutable
// tag: the runner always receives repoURI@sha256:....
func DeployDynamic(ctx context.Context, req domain.DeployRequest, imageDigest string, deps DynamicDependencies) (domain.Release, error) {
	release := domain.Release{Project: req.Project, Version: req.Version, Type: domain.Dynamic, Digest: imageDigest, Status: domain.StatusFailed}
	if err := digest.Validate(imageDigest); err != nil {
		return release, fmt.Errorf("%w: %v", domain.ErrInvalidDigest, err)
	}
	repo, err := deps.Registry.EnsureRepo(ctx, req.Project)
	if err != nil {
		return release, fmt.Errorf("ensure image repository: %w", err)
	}
	exists, err := deps.Registry.ImageExists(ctx, repo, imageDigest)
	if err != nil {
		return release, fmt.Errorf("check image: %w", err)
	}
	if !exists {
		return release, fmt.Errorf("%w: %s is not present in %s", domain.ErrImageNotFound, imageDigest, repo)
	}
	if err := deps.Runner.EnsureService(ctx, req.Project); err != nil {
		return release, fmt.Errorf("ensure service: %w", err)
	}
	previous, err := deps.Runner.CurrentRevision(ctx, req.Project)
	if err != nil {
		return release, fmt.Errorf("get current revision: %w", err)
	}
	release.PreviousRevision = previous
	revision, err := deps.Runner.Deploy(ctx, req.Project, repo+"@"+imageDigest, req.Version)
	release.Revision = revision
	if err != nil {
		// An error does not prove that the remote update had no effect (for
		// example, its response may have timed out). Restore the known prior
		// revision when possible, just as for later rollout failures.
		return rollbackRelease(ctx, deps.Runner, &release, previous, fmt.Errorf("deploy: %w", err))
	}
	if err = deps.Runner.WaitStable(ctx, req.Project); err != nil {
		return rollbackRelease(ctx, deps.Runner, &release, previous, fmt.Errorf("wait for service stability: %w", err))
	}
	endpoint, err := deps.Runner.Endpoint(ctx, req.Project)
	if err != nil {
		return rollbackRelease(ctx, deps.Runner, &release, previous, fmt.Errorf("get endpoint: %w", err))
	}
	release.OutputURL = endpoint
	version, err := deps.VersionChecker.Version(ctx, endpoint)
	if err != nil {
		return rollbackRelease(ctx, deps.Runner, &release, previous, fmt.Errorf("check deployed version: %w", err))
	}
	if version != strconv.Itoa(req.Version) {
		return rollbackRelease(ctx, deps.Runner, &release, previous, fmt.Errorf("deployed version mismatch: got %q, want %d", version, req.Version))
	}
	release.Status = domain.StatusLive
	return release, nil
}

// Deployer binds dynamic deployment ports for a sequence of requests.
type Deployer struct{ Dependencies DynamicDependencies }

// DeployDynamic rolls out a container image and verifies the resulting release.
func (d *Deployer) DeployDynamic(ctx context.Context, req domain.DeployRequest, imageDigest string) (domain.Release, error) {
	return DeployDynamic(ctx, req, imageDigest, d.Dependencies)
}

func rollbackRelease(ctx context.Context, runner domain.ServiceRunner, release *domain.Release, revision string, cause error) (domain.Release, error) {
	if revision == "" {
		return *release, fmt.Errorf("%w: first deployment has no confirmed rollback target: %w", domain.ErrRecoveryRequired, cause)
	}
	if err := runner.Rollback(context.WithoutCancel(ctx), release.Project, revision); err != nil {
		return *release, fmt.Errorf("%w: %w: rollback: %w; original deployment error: %w", domain.ErrRecoveryRequired, domain.ErrRollbackFailed, err, cause)
	}
	// A completed rollback means the attempted release did not go live, but
	// preserves that the prior revision was restored.
	release.Status = domain.StatusRolledback
	return *release, cause
}
