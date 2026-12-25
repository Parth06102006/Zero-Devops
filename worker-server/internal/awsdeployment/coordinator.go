package awsdeployment

import (
	"context"
	"errors"
	"fmt"
	"time"

	"Zero_Devops/worker_server/internal/awsdeployment/domain"
	"Zero_Devops/worker_server/internal/deploymentqueue"
)

const projectUnlockTimeout = 10 * time.Second

var (
	// ErrStaleGeneration indicates a request superseded by a newer build.
	ErrStaleGeneration = errors.New("deployment request is older than the latest accepted generation")
	// ErrDeploymentConflict indicates that the build identity already belongs to another release.
	ErrDeploymentConflict = errors.New("deployment ID or build number conflicts with persisted release")
)

type staticDeployer interface {
	DeployStatic(context.Context, domain.DeployRequest) (domain.Release, error)
}
type dynamicDeployer interface {
	DeployDynamic(context.Context, domain.DeployRequest) (domain.Release, error)
}
type deploymentState interface {
	domain.Locker
	domain.ReleaseStore
}

// Coordinator serializes per-project deployment mutations and makes redelivered
// queue messages idempotent through persisted attempt snapshots.
type Coordinator struct {
	State   deploymentState
	Static  staticDeployer
	Dynamic dynamicDeployer
}

// Deploy deploys a queued release under the project lock.
func (c *Coordinator) Deploy(ctx context.Context, request deploymentqueue.RequestV1) (domain.Release, error) {
	return c.DeployWithAdmission(ctx, request, nil)
}

// DeployWithAdmission calls onDeploying for a new release before persisting its pending state.
func (c *Coordinator) DeployWithAdmission(
	ctx context.Context, request deploymentqueue.RequestV1, onDeploying func() error,
) (release domain.Release, retErr error) {
	if c == nil || c.State == nil {
		return release, errors.New("deployment coordinator is not configured")
	}
	if err := request.Validate(); err != nil {
		return release, err
	}
	project := request.ProjectKey
	if err := c.State.Lock(ctx, project); err != nil {
		return release, err
	}
	retainLock := false
	defer func() {
		if retainLock {
			return
		}
		unlockCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), projectUnlockTimeout)
		defer cancel()
		if err := c.State.Unlock(unlockCtx, project); err != nil {
			retErr = errors.Join(retErr, fmt.Errorf("release project lock: %w", err))
		}
	}()

	attempt, err := c.State.GetAttempt(ctx, project, int(request.BuildNumber))
	if err == nil {
		if !sameRequest(attempt, request) {
			return release, ErrDeploymentConflict
		}
		if attempt.Status == domain.StatusPending {
			retainLock = true
			return attempt, fmt.Errorf("%w: persisted pending deployment requires reconciliation", domain.ErrRecoveryRequired)
		}
		return attempt, nil
	}
	if !errors.Is(err, domain.ErrReleaseNotFound) {
		return release, fmt.Errorf("read deployment attempt: %w", err)
	}
	latest, err := c.State.GetLatest(ctx, project)
	if err != nil && !errors.Is(err, domain.ErrReleaseNotFound) {
		return release, fmt.Errorf("read latest deployment: %w", err)
	}
	if err == nil && supersedesRequest(latest, request) {
		return release, ErrStaleGeneration
	}

	if onDeploying != nil {
		if err := onDeploying(); err != nil {
			return release, fmt.Errorf("publish deploying status: %w", err)
		}
	}
	release = releaseFor(request, domain.StatusPending)
	if err := c.State.Save(ctx, release); err != nil {
		retainLock = errors.Is(err, domain.ErrRecoveryRequired)
		return release, fmt.Errorf("persist pending deployment: %w", err)
	}

	release, deployErr := c.deploy(ctx, request)
	release = normalizeRelease(release, request, deployErr)
	if errors.Is(deployErr, domain.ErrRecoveryRequired) {
		retainLock = true
	}
	if err := c.State.Save(ctx, release); err != nil {
		retainLock = true
		return release, fmt.Errorf("persist deployment result: %w", err)
	}
	return release, deployErr
}

func supersedesRequest(latest domain.Release, request deploymentqueue.RequestV1) bool {
	return latest.Generation > request.Generation ||
		(latest.Generation == request.Generation && latest.Version > int(request.BuildNumber))
}

func (c *Coordinator) deploy(ctx context.Context, request deploymentqueue.RequestV1) (domain.Release, error) {
	deployRequest := domain.DeployRequest{
		Project: request.ProjectKey, Version: int(request.BuildNumber),
	}
	if request.Type == deploymentqueue.TypeStatic {
		deployRequest.Type, deployRequest.ArtifactKey = domain.Static, request.ArtifactKey
	} else {
		deployRequest.Type, deployRequest.ImageDigest = domain.Dynamic, request.ImageDigest
	}
	var release domain.Release
	var deployErr error
	switch request.Type {
	case deploymentqueue.TypeStatic:
		if c.Static == nil {
			deployErr = errors.New("static deployment is not configured")
		} else {
			release, deployErr = c.Static.DeployStatic(ctx, deployRequest)
		}
	case deploymentqueue.TypeDynamic:
		if c.Dynamic == nil {
			deployErr = errors.New("dynamic deployment is not configured")
		} else {
			release, deployErr = c.Dynamic.DeployDynamic(ctx, deployRequest)
		}
	}
	return release, deployErr
}

func sameRequest(release domain.Release, request deploymentqueue.RequestV1) bool {
	if release.DeploymentID != request.DeploymentID || release.Project != request.ProjectKey || release.Version != int(request.BuildNumber) ||
		release.Generation != request.Generation {
		return false
	}
	if request.Type == deploymentqueue.TypeStatic {
		return release.Type == domain.Static && release.ArtifactKey == request.ArtifactKey
	}
	return release.Type == domain.Dynamic && release.Digest == request.ImageDigest
}

func releaseFor(request deploymentqueue.RequestV1, status domain.ReleaseStatus) domain.Release {
	release := domain.Release{
		DeploymentID: request.DeploymentID, Generation: request.Generation, Project: request.ProjectKey,
		Version: int(request.BuildNumber), Status: status,
	}
	if request.Type == deploymentqueue.TypeStatic {
		release.Type, release.ArtifactKey = domain.Static, request.ArtifactKey
	} else {
		release.Type, release.Digest = domain.Dynamic, request.ImageDigest
	}
	return release
}

func normalizeRelease(release domain.Release, request deploymentqueue.RequestV1, deployErr error) domain.Release {
	defaults := releaseFor(request, domain.StatusFailed)
	if release.Project == "" {
		release.Project = defaults.Project
	}
	if release.DeploymentID == "" {
		release.DeploymentID = defaults.DeploymentID
	}
	if release.Generation == 0 {
		release.Generation = defaults.Generation
	}
	if release.Version == 0 {
		release.Version = defaults.Version
	}
	if release.Type == "" {
		release.Type = defaults.Type
	}
	if release.ArtifactKey == "" {
		release.ArtifactKey = defaults.ArtifactKey
	}
	if release.Digest == "" {
		release.Digest = defaults.Digest
	}
	if release.Status == "" {
		release.Status = domain.StatusFailed
	}
	if deployErr != nil {
		release.ErrorMessage = deployErr.Error()
	}
	return release
}
