// Package testutil provides test doubles for deployment services.
package testutil

import (
	"context"
	"sync"

	"Zero_Devops/worker_server/internal/awsdeployment/domain"
)

// Recorder captures calls made to deployment test doubles.
type Recorder struct {
	mu    sync.Mutex
	Calls []string
}

// Add records a call.
func (r *Recorder) Add(call string) { r.mu.Lock(); r.Calls = append(r.Calls, call); r.mu.Unlock() }

// Snapshot returns a copy of the recorded calls.
func (r *Recorder) Snapshot() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.Calls...)
}

func record(r *Recorder, call string) {
	if r != nil {
		r.Add(call)
	}
}

// FakeRegistry simulates registry operations.
type FakeRegistry struct {
	Recorder  *Recorder
	RepoURI   string
	Exists    bool
	Err       error
	ExistsErr error

	// Observed arguments, so tests can prove the trusted repository and the
	// exact immutable digest were checked.
	ExistsRepoURI string
	ExistsDigest  string
}

// EnsureRepo simulates creating or looking up a repository.
func (f *FakeRegistry) EnsureRepo(context.Context, string) (string, error) {
	record(f.Recorder, "EnsureRepo")
	return f.RepoURI, f.Err
}

// ImageExists reports the configured image availability.
func (f *FakeRegistry) ImageExists(_ context.Context, repoURI, digest string) (bool, error) {
	record(f.Recorder, "ImageExists")
	f.ExistsRepoURI = repoURI
	f.ExistsDigest = digest
	return f.Exists, f.ExistsErr
}

// FakeRunner simulates operations on a container service.
type FakeRunner struct {
	Recorder           *Recorder
	Revision           string
	Previous           string
	EnsureErr          error
	CurrentErr         error
	EndpointErr        error
	DeployErr          error
	WaitErr            error
	RollbackErr        error
	EndpointURL        string
	WaitBlock          <-chan struct{}
	RollbackContextErr error

	// Observed arguments, so tests can assert the immutable image reference
	// and the exact revision used for rollback.
	DeployImageRef    string
	DeployVersion     int
	RollbackRevision  string
	RollbackProject   string
	RollbackWasCalled bool
}

// EnsureService records a service initialization.
func (f *FakeRunner) EnsureService(context.Context, string) error {
	record(f.Recorder, "EnsureService")
	return f.EnsureErr
}

// CurrentRevision returns the configured revision.
func (f *FakeRunner) CurrentRevision(context.Context, string) (string, error) {
	record(f.Recorder, "CurrentRevision")
	return f.Previous, f.CurrentErr
}

// Deploy records a rollout attempt.
func (f *FakeRunner) Deploy(_ context.Context, _, imageRef string, version int) (string, error) {
	record(f.Recorder, "Deploy")
	f.DeployImageRef = imageRef
	f.DeployVersion = version
	return f.Revision, f.DeployErr
}

// WaitStable simulates waiting for a stable revision.
func (f *FakeRunner) WaitStable(ctx context.Context, _ string) error {
	record(f.Recorder, "WaitStable")
	if f.WaitBlock != nil {
		select {
		case <-f.WaitBlock:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return f.WaitErr
}

// Rollback simulates reverting to the previous revision.
func (f *FakeRunner) Rollback(ctx context.Context, project, revision string) error {
	record(f.Recorder, "Rollback")
	f.RollbackWasCalled = true
	f.RollbackProject = project
	f.RollbackRevision = revision
	f.RollbackContextErr = ctx.Err()
	return f.RollbackErr
}

// Endpoint returns the configured service endpoint.
func (f *FakeRunner) Endpoint(context.Context, string) (string, error) {
	record(f.Recorder, "Endpoint")
	return f.EndpointURL, f.EndpointErr
}

// FakeChecker simulates release version checks.
type FakeChecker struct {
	Recorder     *Recorder
	VersionValue string
	Err          error
}

// Version returns the configured version check result.
func (f *FakeChecker) Version(context.Context, string) (string, error) {
	record(f.Recorder, "Version")
	return f.VersionValue, f.Err
}

var (
	_ domain.ImageRegistry  = (*FakeRegistry)(nil)
	_ domain.ServiceRunner  = (*FakeRunner)(nil)
	_ domain.VersionChecker = (*FakeChecker)(nil)
)
