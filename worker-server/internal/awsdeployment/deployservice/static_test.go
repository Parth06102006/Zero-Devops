package deployservice

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"Zero_Devops/worker_server/internal/awsdeployment/domain"
	"Zero_Devops/worker_server/internal/awsdeployment/store"
)

type staticFakes struct {
	calls                                                []string
	root                                                 string
	resolveErr                                           error
	uploadErrAt, invalidateErrAt, checkErrAt, pruneErrAt int
	uploads, invalidates, checks, prunes                 int
	version                                              int
	cancel                                               context.CancelFunc
	cleanupCount                                         int
	rollbackCanceled                                     bool
	rollbackDeadline                                     bool
}

func (f *staticFakes) Resolve(_ context.Context, _ string, key string) (string, func() error, error) {
	f.calls = append(f.calls, "resolve:"+key)
	if f.resolveErr != nil {
		return "", nil, f.resolveErr
	}
	version := 2
	if key == "artifacts/my-app/1.tar" {
		version = 1
	}
	dir, err := os.MkdirTemp(f.root, "build-")
	if err != nil {
		return "", nil, err
	}
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("x"), 0600); err != nil {
		return "", nil, err
	}
	if err := os.WriteFile(filepath.Join(dir, "version.json"), []byte(fmt.Sprintf(`{"version":%d}`, version)), 0600); err != nil {
		return "", nil, err
	}
	return dir, func() error { f.cleanupCount++; return os.RemoveAll(dir) }, nil
}
func (f *staticFakes) Upload(ctx context.Context, _ string, dir string) error {
	f.uploads++
	f.calls = append(f.calls, "upload")
	if f.uploads == 2 {
		f.rollbackCanceled = ctx.Err() != nil
		_, f.rollbackDeadline = ctx.Deadline()
	}
	body, _ := os.ReadFile(filepath.Join(dir, "version.json"))
	if string(body) == `{"version":1}` {
		f.version = 1
	} else {
		f.version = 2
	}
	if f.uploads == f.uploadErrAt {
		if f.cancel != nil {
			f.cancel()
		}
		return errors.New("partial upload")
	}
	return nil
}
func (f *staticFakes) Prune(context.Context, string, string) error {
	f.prunes++
	f.calls = append(f.calls, "prune")
	if f.prunes == f.pruneErrAt {
		return errors.New("prune")
	}
	return nil
}
func (f *staticFakes) InvalidateProject(context.Context, string) error {
	f.invalidates++
	f.calls = append(f.calls, "invalidate")
	if f.invalidates == f.invalidateErrAt {
		return errors.New("invalidation")
	}
	return nil
}
func (f *staticFakes) Endpoint(context.Context, string) (string, error) {
	f.calls = append(f.calls, "endpoint")
	return "https://my-app.example.com", nil
}
func (f *staticFakes) Version(context.Context, string) (string, error) {
	f.checks++
	f.calls = append(f.calls, "version")
	if f.checks == f.checkErrAt {
		return "", errors.New("version")
	}
	return strconv.Itoa(f.version), nil
}
func staticSetup(t *testing.T, previous bool) (domain.DeployRequest, StaticDependencies, *staticFakes) {
	t.Helper()
	f := &staticFakes{root: t.TempDir()}
	releases := store.NewMemoryReleases()
	if previous {
		if err := releases.Save(context.Background(), domain.Release{Project: "my-app", Version: 1, Type: domain.Static, ArtifactKey: "artifacts/my-app/1.tar", Status: domain.StatusLive}); err != nil {
			t.Fatal(err)
		}
	}
	return domain.DeployRequest{Project: "my-app", Type: domain.Static, Version: 2, ArtifactKey: "artifacts/my-app/2.tar"}, StaticDependencies{Artifacts: f, Site: f, CDN: f, Endpoint: f, VersionChecker: f, Releases: releases, RollbackTimeout: time.Second}, f
}
func TestStaticSuccessOrderAndCleanup(t *testing.T) {
	req, deps, f := staticSetup(t, true)
	release, err := DeployStatic(context.Background(), req, deps)
	if err != nil || release.Status != domain.StatusLive || release.PreviousArtifactKey != "artifacts/my-app/1.tar" {
		t.Fatalf("release=%+v err=%v", release, err)
	}
	want := []string{"endpoint", "resolve:artifacts/my-app/2.tar", "resolve:artifacts/my-app/1.tar", "upload", "invalidate", "version", "prune"}
	if !slices.Equal(f.calls, want) || f.cleanupCount != 2 {
		t.Fatalf("calls=%v cleanup=%d", f.calls, f.cleanupCount)
	}
}
func TestStaticActivationFailuresRollbackThenPrune(t *testing.T) {
	for _, stage := range []string{"upload", "invalidate", "version"} {
		req, deps, f := staticSetup(t, true)
		switch stage {
		case "upload":
			f.uploadErrAt = 1
		case "invalidate":
			f.invalidateErrAt = 1
		case "version":
			f.checkErrAt = 1
		}
		release, err := DeployStatic(context.Background(), req, deps)
		if err == nil || release.Status != domain.StatusRolledback || f.version != 1 || f.prunes != 1 || f.cleanupCount != 2 {
			t.Fatalf("stage=%s release=%+v err=%v calls=%v", stage, release, err, f.calls)
		}
		last := f.calls[len(f.calls)-4:]
		if !slices.Equal(last, []string{"upload", "invalidate", "version", "prune"}) {
			t.Fatalf("unsafe rollback order %v", f.calls)
		}
	}
}
func TestStaticFirstFailureDoesNotPruneOrRollback(t *testing.T) {
	req, deps, f := staticSetup(t, false)
	f.uploadErrAt = 1
	release, err := DeployStatic(context.Background(), req, deps)
	if !errors.Is(err, domain.ErrRecoveryRequired) || release.Status != domain.StatusFailed || f.uploads != 1 || f.prunes != 0 {
		t.Fatalf("release=%+v err=%v calls=%v", release, err, f.calls)
	}
}
func TestStaticRollbackFailsClosedAndWrapsSentinel(t *testing.T) {
	req, deps, f := staticSetup(t, true)
	f.checkErrAt = 1
	f.uploadErrAt = 2
	release, err := DeployStatic(context.Background(), req, deps)
	if !errors.Is(err, domain.ErrRecoveryRequired) || !errors.Is(err, domain.ErrRollbackFailed) || release.Status != domain.StatusFailed || f.prunes != 0 {
		t.Fatalf("release=%+v err=%v", release, err)
	}
}
func TestStaticRollbackIgnoresCallerCancellationButHasDeadline(t *testing.T) {
	req, deps, f := staticSetup(t, true)
	f.uploadErrAt = 1
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f.cancel = cancel
	release, err := DeployStatic(ctx, req, deps)
	if err == nil || release.Status != domain.StatusRolledback || f.rollbackCanceled || !f.rollbackDeadline {
		t.Fatalf("release=%+v err=%v canceled=%v deadline=%v", release, err, f.rollbackCanceled, f.rollbackDeadline)
	}
}
func TestStaticPreflightFailureDoesNotActivate(t *testing.T) {
	req, deps, f := staticSetup(t, true)
	f.resolveErr = errors.New("missing artifact")
	if _, err := DeployStatic(context.Background(), req, deps); err == nil || f.uploads != 0 {
		t.Fatalf("activated on missing source: %v", err)
	}
	req, deps, f = staticSetup(t, true)
	if err := deps.Releases.Save(context.Background(), domain.Release{Project: req.Project, Type: domain.Static, Version: 1, Status: domain.StatusLive}); err != nil {
		t.Fatal(err)
	}
	if _, err := DeployStatic(context.Background(), req, deps); err == nil || f.uploads != 0 {
		t.Fatalf("activated without retained rollback: %v", err)
	}
}
func TestPruneFailureKeepsVerifiedLiveAndDoesNotRollback(t *testing.T) {
	req, deps, f := staticSetup(t, true)
	f.pruneErrAt = 1
	release, err := DeployStatic(context.Background(), req, deps)
	if err == nil || release.Status != domain.StatusLive || f.uploads != 1 {
		t.Fatalf("release=%+v err=%v calls=%v", release, err, f.calls)
	}
}
