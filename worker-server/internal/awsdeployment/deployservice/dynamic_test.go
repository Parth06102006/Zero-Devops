package deployservice

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"Zero_Devops/worker_server/internal/awsdeployment/domain"
	"Zero_Devops/worker_server/internal/awsdeployment/testutil"
)

func testDigest() string { return "sha256:" + strings.Repeat("a", 64) }

func TestDeployDynamic(t *testing.T) {
	for _, tc := range []struct {
		name                            string
		waitErr, deployErr, rollbackErr error
		version                         string
		wantErr                         string
		wantRollback                    bool
		wantStatus                      domain.ReleaseStatus
	}{
		{name: "good deploy", version: "7", wantStatus: domain.StatusLive},
		{name: "wait fails and rolls back", waitErr: errors.New("unstable"), version: "7", wantRollback: true, wantErr: "unstable", wantStatus: domain.StatusRolledback},
		{name: "version mismatch rolls back", version: "6", wantRollback: true, wantErr: "mismatch", wantStatus: domain.StatusRolledback},
		{name: "deploy error restores previous revision", deployErr: errors.New("deploy failed"), version: "7", wantRollback: true, wantErr: "deploy failed", wantStatus: domain.StatusRolledback},
		{name: "first deploy fails without rollback", deployErr: errors.New("deploy failed"), version: "7", wantErr: "deploy failed", wantStatus: domain.StatusFailed},
		{name: "rollback error is wrapped", waitErr: errors.New("unstable"), rollbackErr: errors.New("rollback failed"), version: "7", wantRollback: true, wantErr: domain.ErrRollbackFailed.Error(), wantStatus: domain.StatusFailed},
		{name: "first deploy failure has no rollback", waitErr: errors.New("unstable"), version: "7", wantErr: "unstable", wantStatus: domain.StatusFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := &testutil.Recorder{}
			registry := &testutil.FakeRegistry{Recorder: rec, RepoURI: "registry/my-app", Exists: true}
			previous := "revision-old"
			if strings.HasPrefix(tc.name, "first deploy") {
				previous = ""
			}
			runner := &testutil.FakeRunner{Recorder: rec, Previous: previous, Revision: "revision-new", DeployErr: tc.deployErr, WaitErr: tc.waitErr, RollbackErr: tc.rollbackErr, EndpointURL: "https://app"}
			checker := &testutil.FakeChecker{Recorder: rec, VersionValue: tc.version}
			release, err := DeployDynamic(context.Background(), domain.DeployRequest{Project: "my-app", Type: domain.Dynamic, Version: 7}, testDigest(), DynamicDependencies{registry, runner, checker})
			if tc.wantErr == "" && err != nil {
				t.Fatalf("DeployDynamic() error = %v", err)
			}
			if tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
				t.Fatalf("DeployDynamic() error = %v, want %q", err, tc.wantErr)
			}
			if got := contains(rec.Snapshot(), "Rollback"); got != tc.wantRollback {
				t.Errorf("rollback called = %v, want %v", got, tc.wantRollback)
			}
			if contains(rec.Snapshot(), "Push") {
				t.Error("deployer-side Push must never be called")
			}
			if release.Status != tc.wantStatus {
				t.Errorf("status = %q, want %q", release.Status, tc.wantStatus)
			}
			if tc.rollbackErr != nil && !errors.Is(err, domain.ErrRollbackFailed) {
				t.Errorf("error %v does not wrap ErrRollbackFailed", err)
			}
			if tc.rollbackErr != nil && !errors.Is(err, tc.rollbackErr) {
				t.Errorf("error %v does not preserve rollback cause %v", err, tc.rollbackErr)
			}
			if tc.deployErr != nil && !errors.Is(err, tc.deployErr) {
				t.Errorf("error %v does not preserve deploy cause %v", err, tc.deployErr)
			}
			if release.Revision != "revision-new" || release.PreviousRevision != previous {
				t.Errorf("lost revision metadata: %+v", release)
			}
			if tc.waitErr != nil && !errors.Is(err, tc.waitErr) {
				t.Errorf("error %v does not preserve original cause %v", err, tc.waitErr)
			}
		})
	}
}

func TestDeployDynamicRequiresExistingImmutableDigest(t *testing.T) {
	rec := &testutil.Recorder{}
	registry := &testutil.FakeRegistry{Recorder: rec, RepoURI: "registry/my-app", Exists: false}
	runner := &testutil.FakeRunner{Recorder: rec, Previous: "old", Revision: "new"}
	release, err := DeployDynamic(context.Background(), domain.DeployRequest{Project: "my-app", Type: domain.Dynamic, Version: 7}, testDigest(), DynamicDependencies{
		Registry: registry, Runner: runner, VersionChecker: &testutil.FakeChecker{VersionValue: "7"},
	})
	if !errors.Is(err, domain.ErrImageNotFound) {
		t.Fatalf("missing image error = %v, want ErrImageNotFound", err)
	}
	if registry.ExistsRepoURI != "registry/my-app" || registry.ExistsDigest != testDigest() {
		t.Fatalf("digest lookup = repo %q digest %q", registry.ExistsRepoURI, registry.ExistsDigest)
	}
	if contains(rec.Snapshot(), "EnsureService") || contains(rec.Snapshot(), "Deploy") {
		t.Fatalf("missing image mutated service or routed a deploy: %v", rec.Snapshot())
	}
	if release.Status != domain.StatusFailed || release.Digest != testDigest() {
		t.Fatalf("release = %+v", release)
	}
}

func TestDeployDynamicExistingDigestSkipsBuildAndPush(t *testing.T) {
	rec := &testutil.Recorder{}
	runner := &testutil.FakeRunner{Recorder: rec, Previous: "old", Revision: "new", EndpointURL: "https://app"}
	release, err := DeployDynamic(context.Background(), domain.DeployRequest{Project: "my-app", Type: domain.Dynamic, Version: 7}, testDigest(), DynamicDependencies{
		Registry: &testutil.FakeRegistry{Recorder: rec, RepoURI: "registry/my-app", Exists: true},
		Runner:   runner, VersionChecker: &testutil.FakeChecker{Recorder: rec, VersionValue: "7"},
	})
	if err != nil {
		t.Fatal(err)
	}
	calls := rec.Snapshot()
	if contains(calls, "Push") || contains(calls, "Build") {
		t.Fatalf("existing digest caused a build/push: %v", calls)
	}
	if runner.DeployImageRef != "registry/my-app@"+testDigest() {
		t.Fatalf("image ref = %q", runner.DeployImageRef)
	}
	if release.Status != domain.StatusLive || release.Digest != testDigest() {
		t.Fatalf("release = %+v", release)
	}
}

func TestDeployDynamicRejectsMalformedDigestBeforeAdapters(t *testing.T) {
	rec := &testutil.Recorder{}
	_, err := DeployDynamic(context.Background(), domain.DeployRequest{Project: "my-app", Type: domain.Dynamic, Version: 7}, "sha256:abc", DynamicDependencies{
		Registry: &testutil.FakeRegistry{Recorder: rec, RepoURI: "registry/my-app", Exists: false},
		Runner:   &testutil.FakeRunner{Recorder: rec},
	})
	if !errors.Is(err, domain.ErrInvalidDigest) {
		t.Fatalf("error = %v, want ErrInvalidDigest", err)
	}
	if len(rec.Snapshot()) != 0 {
		t.Fatalf("adapters called for an invalid digest: %v", rec.Snapshot())
	}
}

func TestDeployDynamicRollbackUsesUncancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	runner := &testutil.FakeRunner{Previous: "old", Revision: "new", WaitErr: errors.New("unstable")}
	release, err := DeployDynamic(ctx, domain.DeployRequest{Project: "my-app", Type: domain.Dynamic, Version: 7}, testDigest(), DynamicDependencies{
		Registry: &testutil.FakeRegistry{RepoURI: "registry/my-app", Exists: true}, Runner: runner,
		VersionChecker: &testutil.FakeChecker{VersionValue: "7"},
	})
	if err == nil {
		t.Fatal("DeployDynamic() error = nil, want instability")
	}
	if runner.RollbackContextErr != nil {
		t.Fatalf("rollback context error = %v, want nil", runner.RollbackContextErr)
	}
	if release.Status != domain.StatusRolledback {
		t.Fatalf("status = %q, want rolled_back", release.Status)
	}
}

func TestDeployDynamicRollbackUsesExactPreviousRevision(t *testing.T) {
	for _, tc := range []struct {
		name     string
		previous string
		want     bool
	}{
		{name: "previous revision restored", previous: "revision-41", want: true},
		{name: "first deploy cannot roll back", previous: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runner := &testutil.FakeRunner{Previous: tc.previous, Revision: "revision-42", WaitErr: errors.New("unstable")}
			release, err := DeployDynamic(context.Background(), domain.DeployRequest{Project: "my-app", Type: domain.Dynamic, Version: 3}, testDigest(), DynamicDependencies{
				Registry:       &testutil.FakeRegistry{RepoURI: "registry/my-app", Exists: true},
				Runner:         runner,
				VersionChecker: &testutil.FakeChecker{VersionValue: "3"},
			})
			if err == nil {
				t.Fatal("DeployDynamic() error = nil, want instability")
			}
			if runner.RollbackWasCalled != tc.want {
				t.Fatalf("rollback called = %v, want %v", runner.RollbackWasCalled, tc.want)
			}
			if !tc.want {
				if !errors.Is(err, domain.ErrRecoveryRequired) {
					t.Fatalf("first failure did not require recovery: %v", err)
				}
				if release.Status != domain.StatusFailed {
					t.Fatalf("first deploy status = %q, want failed", release.Status)
				}
				return
			}
			if runner.RollbackRevision != tc.previous || runner.RollbackProject != "my-app" {
				t.Fatalf("rollback = project %q revision %q, want my-app/%s", runner.RollbackProject, runner.RollbackRevision, tc.previous)
			}
			if release.Status != domain.StatusRolledback || release.PreviousRevision != tc.previous || release.Revision != "revision-42" {
				t.Fatalf("release metadata = %+v", release)
			}
		})
	}
}

func TestDeployDynamicPassesImmutableImageAndVersion(t *testing.T) {
	runner := &testutil.FakeRunner{Previous: "old", Revision: "new", EndpointURL: "https://app"}
	imageDigest := "sha256:" + strings.Repeat("b", 64)
	release, err := DeployDynamic(context.Background(), domain.DeployRequest{Project: "my-app", Type: domain.Dynamic, Version: 9}, imageDigest, DynamicDependencies{
		Registry:       &testutil.FakeRegistry{RepoURI: "registry/my-app", Exists: true},
		Runner:         runner,
		VersionChecker: &testutil.FakeChecker{VersionValue: "9"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := "registry/my-app@" + imageDigest; runner.DeployImageRef != want {
		t.Fatalf("image ref = %q, want %q", runner.DeployImageRef, want)
	}
	if strings.Contains(runner.DeployImageRef, ":v") || strings.Contains(runner.DeployImageRef, ":latest") {
		t.Fatalf("mutable tag deployed: %q", runner.DeployImageRef)
	}
	if runner.DeployVersion != 9 {
		t.Fatalf("version = %d, want 9", runner.DeployVersion)
	}
	if release.Digest != imageDigest {
		t.Fatalf("release digest = %q, want %q", release.Digest, imageDigest)
	}
}

func TestDeployDynamicGetsCurrentRevisionBeforeDeploy(t *testing.T) {
	rec := &testutil.Recorder{}
	_, err := DeployDynamic(context.Background(), domain.DeployRequest{Project: "my-app", Type: domain.Dynamic, Version: 7}, testDigest(), DynamicDependencies{
		Registry:       &testutil.FakeRegistry{Recorder: rec, RepoURI: "registry/my-app", Exists: true},
		Runner:         &testutil.FakeRunner{Recorder: rec, Previous: "revision-old", Revision: "revision-new", EndpointURL: "https://app"},
		VersionChecker: &testutil.FakeChecker{Recorder: rec, VersionValue: "7"},
	})
	if err != nil {
		t.Fatal(err)
	}
	calls := rec.Snapshot()
	want := []string{"EnsureRepo", "ImageExists", "EnsureService", "CurrentRevision", "Deploy", "WaitStable", "Endpoint", "Version"}
	if !reflect.DeepEqual(calls, want) {
		t.Fatalf("calls = %v, want %v", calls, want)
	}
}

func TestDeployDynamicDependencyFailures(t *testing.T) {
	for _, stage := range []string{"repo", "exists", "service", "current", "endpoint", "version"} {
		t.Run(stage, func(t *testing.T) {
			cause := errors.New("dependency failed")
			rec := &testutil.Recorder{}
			registry := &testutil.FakeRegistry{Recorder: rec, RepoURI: "registry/app", Exists: true}
			runner := &testutil.FakeRunner{Recorder: rec, Previous: "old", Revision: "new", EndpointURL: "https://app"}
			checker := &testutil.FakeChecker{Recorder: rec, VersionValue: "7"}
			switch stage {
			case "repo":
				registry.Err = cause
			case "exists":
				registry.ExistsErr = cause
			case "service":
				runner.EnsureErr = cause
			case "current":
				runner.CurrentErr = cause
			case "endpoint":
				runner.EndpointErr = cause
			case "version":
				checker.Err = cause
			}
			rel, err := DeployDynamic(context.Background(), domain.DeployRequest{Project: "app", Type: domain.Dynamic, Version: 7}, testDigest(), DynamicDependencies{registry, runner, checker})
			if !errors.Is(err, cause) {
				t.Fatalf("error = %v, want original cause", err)
			}
			wantRollback := stage == "endpoint" || stage == "version"
			if contains(rec.Snapshot(), "Rollback") != wantRollback {
				t.Fatalf("unexpected rollback: %v", rec.Snapshot())
			}
			wantStatus := domain.StatusFailed
			if wantRollback {
				wantStatus = domain.StatusRolledback
			}
			if rel.Status != wantStatus {
				t.Fatalf("status = %v, want %v", rel.Status, wantStatus)
			}
			if !wantRollback && contains(rec.Snapshot(), "Deploy") {
				t.Fatalf("deployed despite prerequisite failure: %v", rec.Snapshot())
			}
		})
	}
}

func contains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}
