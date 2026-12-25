package deployservice

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"Zero_Devops/worker_server/internal/awsdeployment/artifact"
	"Zero_Devops/worker_server/internal/awsdeployment/domain"
	"Zero_Devops/worker_server/internal/awsdeployment/routing"
)

// StaticDependencies remain SDK-independent. The caller must hold a project
// lock from release lookup through final persistence. Source artifacts must be
// retained and immutable; the previous live snapshot must survive pending saves.
type StaticDependencies struct {
	Artifacts       domain.StaticArtifacts
	Site            domain.SiteStore
	CDN             domain.StaticCDN
	Endpoint        domain.StaticEndpoint
	VersionChecker  domain.VersionChecker
	Releases        domain.ReleaseStore
	RollbackTimeout time.Duration
}

// DeployStatic uploads a prepared retained artifact, invalidates and waits,
// verifies the version, then prunes. Before activation it materializes and
// verifies the previous live artifact so rollback cannot depend on an absent
// local build. Any potentially applied upload/invalidation error triggers
// restoration when a previous build exists. First failures have no rollback.
func DeployStatic(ctx context.Context, req domain.DeployRequest, deps StaticDependencies) (release domain.Release, err error) {
	release = domain.Release{Project: req.Project, Version: req.Version, Type: domain.Static, ArtifactKey: req.ArtifactKey, Status: domain.StatusFailed}
	if err := validateStaticRequest(req, deps); err != nil {
		return release, err
	}
	previous, hasPrevious, err := previousStaticRelease(ctx, deps, req.Project)
	if err != nil {
		return release, err
	}
	if hasPrevious {
		release.PreviousArtifactKey = previous.ArtifactKey
		release.PreviousVersion = previous.Version
	}
	endpoint, err := deps.Endpoint.Endpoint(ctx, req.Project)
	if err != nil {
		return release, fmt.Errorf("static: resolve endpoint: %w", err)
	}
	release.OutputURL = endpoint
	resolve := func(key string) (string, func() error, error) {
		dir, cleanup, err := deps.Artifacts.Resolve(ctx, req.Project, key)
		if err != nil {
			return "", nil, err
		}
		if dir == "" || cleanup == nil {
			return "", nil, errors.New("static: artifact source returned no private directory or cleanup")
		}
		return dir, cleanup, nil
	}
	dir, cleanup, err := resolve(req.ArtifactKey)
	if err != nil {
		return release, fmt.Errorf("static: prepare artifact: %w", err)
	}
	defer func() {
		if cleanupErr := cleanup(); cleanupErr != nil {
			err = errors.Join(err, fmt.Errorf("static: clean artifact: %w", cleanupErr))
		}
	}()
	if err := artifact.ValidateBuild(ctx, dir, req.Version); err != nil {
		return release, fmt.Errorf("static: validate build: %w", err)
	}
	previousDir := ""
	if hasPrevious {
		var previousCleanup func() error
		previousDir, previousCleanup, err = resolve(previous.ArtifactKey)
		if err != nil {
			return release, fmt.Errorf("static: prepare rollback artifact: %w", err)
		}
		defer func() {
			if cleanupErr := previousCleanup(); cleanupErr != nil {
				err = errors.Join(err, fmt.Errorf("static: clean rollback artifact: %w", cleanupErr))
			}
		}()
		if err := artifact.ValidateBuild(ctx, previousDir, previous.Version); err != nil {
			return release, fmt.Errorf("static: validate rollback build: %w", err)
		}
	}
	if cause := activateStatic(ctx, deps, req.Project, endpoint, dir, req.Version); cause != nil {
		if !hasPrevious {
			return release, fmt.Errorf("%w: first static activation may have applied: %w", domain.ErrRecoveryRequired, cause)
		}
		rollbackCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), deps.RollbackTimeout)
		defer cancel()
		if rollbackErr := activateStatic(rollbackCtx, deps, req.Project, endpoint, previousDir, previous.Version); rollbackErr != nil {
			return release, fmt.Errorf("%w: %w: restore previous static artifact: %w; original error: %w", domain.ErrRecoveryRequired,
				domain.ErrRollbackFailed, rollbackErr, cause)
		}
		release.Status = domain.StatusRolledback
		if pruneErr := deps.Site.Prune(rollbackCtx, req.Project, previousDir); pruneErr != nil {
			return release, errors.Join(cause, fmt.Errorf("static: prune after verified rollback: %w", pruneErr))
		}
		return release, cause
	}
	// Prune is post-commit housekeeping, not a rollback trigger. A partial
	// failed prune cannot alter files in the verified manifest.
	release.Status = domain.StatusLive
	if err := deps.Site.Prune(ctx, req.Project, dir); err != nil {
		return release, fmt.Errorf("static: prune verified build: %w", err)
	}
	return release, nil
}

func validateStaticRequest(req domain.DeployRequest, deps StaticDependencies) error {
	if deps.Artifacts == nil || deps.Site == nil || deps.CDN == nil || deps.Endpoint == nil || deps.VersionChecker == nil || deps.Releases == nil ||
		deps.RollbackTimeout <= 0 {
		return errors.New("static: all dependencies and rollback timeout are required")
	}
	if req.Type != domain.Static || req.Version < 1 || req.DistPath != "" || req.ImageDigest != "" || req.BuildahPath != "" || req.DigestFile != "" {
		return fmt.Errorf("%w: static deployment requires only a retained artifact", domain.ErrInvalidRequest)
	}
	if err := routing.ValidateProject(req.Project); err != nil {
		return err
	}
	if err := artifact.ValidateKey(req.ArtifactKey); err != nil {
		return err
	}
	return nil
}

func activateStatic(ctx context.Context, deps StaticDependencies, project, endpoint, dir string, version int) error {
	if err := deps.Site.Upload(ctx, project, dir); err != nil {
		return fmt.Errorf("upload static build: %w", err)
	}
	if err := deps.CDN.InvalidateProject(ctx, project); err != nil {
		return fmt.Errorf("invalidate static build: %w", err)
	}
	served, err := deps.VersionChecker.Version(ctx, endpoint)
	if err != nil {
		return fmt.Errorf("verify static build: %w", err)
	}
	if served != strconv.Itoa(version) {
		return fmt.Errorf("static version mismatch: got %q, want %d", served, version)
	}
	return nil
}

func previousStaticRelease(ctx context.Context, deps StaticDependencies, project string) (domain.Release, bool, error) {
	previous, lookupErr := deps.Releases.LatestLive(ctx, project)
	if lookupErr != nil && !errors.Is(lookupErr, domain.ErrReleaseNotFound) {
		return domain.Release{}, false, fmt.Errorf("static: read previous release: %w", lookupErr)
	}
	hasPrevious := lookupErr == nil
	if hasPrevious {
		if previous.Project != project || previous.Type != domain.Static || previous.Status != domain.StatusLive || previous.Version < 1 ||
			previous.ArtifactKey == "" {
			return domain.Release{}, false, errors.New("static: invalid previous live release")
		}
		if err := artifact.ValidateKey(previous.ArtifactKey); err != nil {
			return domain.Release{}, false, err
		}
	}
	return previous, hasPrevious, nil
}
