package awsdeployment

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"Zero_Devops/worker_server/internal/awsdeployment/domain"
	"Zero_Devops/worker_server/internal/deploymentqueue"
)

type fakeState struct {
	mu        sync.Mutex
	locked    map[string]bool
	lockCalls []string
	releases  map[string]domain.Release
	unlock    []string
}

func newFakeState() *fakeState {
	return &fakeState{locked: map[string]bool{}, releases: map[string]domain.Release{}}
}
func (s *fakeState) Lock(_ context.Context, project string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lockCalls = append(s.lockCalls, project)
	if s.locked[project] {
		return domain.ErrLocked
	}
	s.locked[project] = true
	return nil
}
func (s *fakeState) Unlock(_ context.Context, project string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.locked, project)
	s.unlock = append(s.unlock, project)
	return nil
}
func (s *fakeState) Save(_ context.Context, release domain.Release) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.releases[release.Project+"/"+release.DeploymentID] = release
	s.latest(release)
	return nil
}
func (s *fakeState) latest(release domain.Release) { s.releases["latest/"+release.Project] = release }
func (s *fakeState) LatestLive(_ context.Context, project string) (domain.Release, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for key := range s.releases {
		release := s.releases[key]
		if release.Project == project && release.Status == domain.StatusLive {
			return release, nil
		}
	}
	return domain.Release{}, domain.ErrReleaseNotFound
}
func (s *fakeState) GetLatest(_ context.Context, project string) (domain.Release, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	release, ok := s.releases["latest/"+project]
	if !ok {
		return domain.Release{}, domain.ErrReleaseNotFound
	}
	return release, nil
}
func (s *fakeState) GetAttempt(_ context.Context, project string, version int) (domain.Release, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for key := range s.releases {
		release := s.releases[key]
		if release.Project == project && release.Version == version && release.DeploymentID != "" {
			return release, nil
		}
	}
	return domain.Release{}, domain.ErrReleaseNotFound
}

type fakeStatic struct {
	calls int
	err   error
}

func (d *fakeStatic) DeployStatic(_ context.Context, request domain.DeployRequest) (domain.Release, error) {
	d.calls++
	return domain.Release{Project: request.Project, Version: request.Version, Type: domain.Static, Status: domain.StatusLive, OutputURL: "https://static.example"}, d.err
}

type fakeDynamic struct {
	calls int
	err   error
}

func (d *fakeDynamic) DeployDynamic(_ context.Context, request domain.DeployRequest) (domain.Release, error) {
	d.calls++
	return domain.Release{Project: request.Project, Version: request.Version, Type: domain.Dynamic, Status: domain.StatusLive, OutputURL: "https://app.example"}, d.err
}

func validRequest() deploymentqueue.RequestV1 {
	return deploymentqueue.RequestV1{Version: deploymentqueue.VersionV1, DeploymentID: "dep-01", ProjectKey: "proj-abc", BuildNumber: 8, Generation: 12, Type: deploymentqueue.TypeStatic, ArtifactKey: "artifacts/proj-abc/sha256-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa.tar.gz"}
}

func TestCoordinatorDeduplicatesPersistedDeployment(t *testing.T) {
	state := newFakeState()
	request := validRequest()
	release := domain.Release{DeploymentID: request.DeploymentID, Project: request.ProjectKey, Version: int(request.BuildNumber), Generation: request.Generation, Type: domain.Static, ArtifactKey: request.ArtifactKey, Status: domain.StatusLive, OutputURL: "https://live.example"}
	state.releases[request.ProjectKey+"/"+request.DeploymentID] = release
	state.latest(release)
	static := &fakeStatic{}
	coordinator := Coordinator{State: state, Static: static, Dynamic: &fakeDynamic{}}
	got, err := coordinator.Deploy(context.Background(), request)
	if err != nil || got != release || static.calls != 0 || len(state.unlock) != 1 {
		t.Fatalf("duplicate Deploy() = %+v, %v; calls=%d unlock=%v", got, err, static.calls, state.unlock)
	}
}

func TestCoordinatorRejectsStaleGenerationAndScopesLockPerProject(t *testing.T) {
	state := newFakeState()
	latest := domain.Release{Project: "proj-abc", DeploymentID: "dep-new", Version: 9, Generation: 14, Type: domain.Static, Status: domain.StatusLive}
	state.latest(latest)
	coordinator := Coordinator{State: state, Static: &fakeStatic{}, Dynamic: &fakeDynamic{}}
	request := validRequest()
	if _, err := coordinator.Deploy(context.Background(), request); !errors.Is(err, ErrStaleGeneration) {
		t.Fatalf("stale request error = %v, want ErrStaleGeneration", err)
	}
	if len(state.lockCalls) != 1 || state.lockCalls[0] != request.ProjectKey || len(state.unlock) != 1 {
		t.Fatalf("project lock scope = %v unlocked=%v", state.lockCalls, state.unlock)
	}
}

type blockingStatic struct {
	entered chan struct{}
	resume  chan struct{}
}

func (d *blockingStatic) DeployStatic(ctx context.Context, request domain.DeployRequest) (domain.Release, error) {
	close(d.entered)
	select {
	case <-d.resume:
	case <-ctx.Done():
		return domain.Release{}, ctx.Err()
	}
	return domain.Release{Project: request.Project, Version: request.Version, Type: domain.Static, Status: domain.StatusLive}, nil
}

func TestCoordinatorLocksAreScopedPerProject(t *testing.T) {
	state := newFakeState()
	static := &blockingStatic{entered: make(chan struct{}), resume: make(chan struct{})}
	coordinator := &Coordinator{State: state, Static: static, Dynamic: &fakeDynamic{}}
	first := validRequest()
	firstDone := make(chan error, 1)
	go func() { _, err := coordinator.Deploy(context.Background(), first); firstDone <- err }()
	<-static.entered
	second := validRequest()
	second.DeploymentID, second.ProjectKey, second.BuildNumber = "dep-02", "proj-def", 9
	second.Type, second.ArtifactKey, second.ImageDigest = deploymentqueue.TypeDynamic, "", "sha256:"+strings.Repeat("b", 64)
	if _, err := coordinator.Deploy(context.Background(), second); err != nil {
		t.Fatalf("different project blocked by first deployment: %v", err)
	}
	close(static.resume)
	if err := <-firstDone; err != nil {
		t.Fatal(err)
	}
	if len(state.lockCalls) != 2 || state.lockCalls[0] == state.lockCalls[1] {
		t.Fatalf("locks were not keyed by distinct projects: %v", state.lockCalls)
	}
}

func TestCoordinatorDispatchesStaticAndDynamicRequests(t *testing.T) {
	state := newFakeState()
	static := &fakeStatic{}
	dynamic := &fakeDynamic{}
	coordinator := Coordinator{State: state, Static: static, Dynamic: dynamic}
	request := validRequest()
	got, err := coordinator.Deploy(context.Background(), request)
	if err != nil || got.Status != domain.StatusLive || got.ArtifactKey != request.ArtifactKey || static.calls != 1 || dynamic.calls != 0 {
		t.Fatalf("static dispatch result=%+v err=%v static=%d dynamic=%d", got, err, static.calls, dynamic.calls)
	}
	request.DeploymentID, request.BuildNumber, request.Type, request.ArtifactKey, request.ImageDigest = "dep-02", 9, deploymentqueue.TypeDynamic, "", "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	got, err = coordinator.Deploy(context.Background(), request)
	if err != nil || got.Status != domain.StatusLive || got.Digest != request.ImageDigest || static.calls != 1 || dynamic.calls != 1 {
		t.Fatalf("dynamic dispatch result=%+v err=%v static=%d dynamic=%d", got, err, static.calls, dynamic.calls)
	}
}

func TestCoordinatorRetainsLockWhenOutcomeIsUncertain(t *testing.T) {
	state := newFakeState()
	static := &fakeStatic{err: domain.ErrRecoveryRequired}
	coordinator := Coordinator{State: state, Static: static, Dynamic: &fakeDynamic{}}
	if _, err := coordinator.Deploy(context.Background(), validRequest()); !errors.Is(err, domain.ErrRecoveryRequired) {
		t.Fatalf("uncertain deployment error = %v", err)
	}
	if !state.locked["proj-abc"] || len(state.unlock) != 0 {
		t.Fatalf("uncertain deployment released its lock: locked=%v unlock=%v", state.locked, state.unlock)
	}
}
