package testutil

import (
	"context"
	"sync"

	"Zero_Devops/worker_server/internal/awsdeployment/domain"
)

type Recorder struct {
	mu    sync.Mutex
	Calls []string
}

func (r *Recorder) Add(call string) { r.mu.Lock(); r.Calls = append(r.Calls, call); r.mu.Unlock() }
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

func (f *FakeRegistry) EnsureRepo(context.Context, string) (string, error) {
	record(f.Recorder, "EnsureRepo")
	return f.RepoURI, f.Err
}
func (f *FakeRegistry) ImageExists(_ context.Context, repoURI, digest string) (bool, error) {
	record(f.Recorder, "ImageExists")
	f.ExistsRepoURI = repoURI
	f.ExistsDigest = digest
	return f.Exists, f.ExistsErr
}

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

func (f *FakeRunner) EnsureService(context.Context, string) error {
	record(f.Recorder, "EnsureService")
	return f.EnsureErr
}
func (f *FakeRunner) CurrentRevision(context.Context, string) (string, error) {
	record(f.Recorder, "CurrentRevision")
	return f.Previous, f.CurrentErr
}
func (f *FakeRunner) Deploy(_ context.Context, _ string, imageRef string, version int) (string, error) {
	record(f.Recorder, "Deploy")
	f.DeployImageRef = imageRef
	f.DeployVersion = version
	return f.Revision, f.DeployErr
}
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
func (f *FakeRunner) Rollback(ctx context.Context, project, revision string) error {
	record(f.Recorder, "Rollback")
	f.RollbackWasCalled = true
	f.RollbackProject = project
	f.RollbackRevision = revision
	f.RollbackContextErr = ctx.Err()
	return f.RollbackErr
}
func (f *FakeRunner) Endpoint(context.Context, string) (string, error) {
	record(f.Recorder, "Endpoint")
	return f.EndpointURL, f.EndpointErr
}

type FakeChecker struct {
	Recorder     *Recorder
	VersionValue string
	Err          error
}

func (f *FakeChecker) Version(context.Context, string) (string, error) {
	record(f.Recorder, "Version")
	return f.VersionValue, f.Err
}

var (
	_ domain.ImageRegistry  = (*FakeRegistry)(nil)
	_ domain.ServiceRunner  = (*FakeRunner)(nil)
	_ domain.VersionChecker = (*FakeChecker)(nil)
)
