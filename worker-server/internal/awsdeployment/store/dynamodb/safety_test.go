package dynamodb

import (
	"context"
	"errors"
	"testing"

	"Zero_Devops/worker_server/internal/awsdeployment/domain"
)

func TestDelayedOldSaveIsFencedAfterOwnershipChanges(t *testing.T) {
	for _, status := range []domain.ReleaseStatus{domain.StatusPending, domain.StatusLive} {
		f := &fakeDDB{}
		a := storage(t, f)
		b := storage(t, f)
		ctx := context.Background()
		if err := a.Lock(ctx, "my-app"); err != nil {
			t.Fatal(err)
		}
		f.transactionErr = context.DeadlineExceeded
		old := domain.Release{DeploymentID: "dep-01", Generation: 1, Project: "my-app", Version: 1, Type: domain.Static, Status: status, ArtifactKey: "old.tar"}
		if err := a.Save(ctx, old); !errors.Is(err, domain.ErrRecoveryRequired) {
			t.Fatalf("uncertain save=%v", err)
		}
		delayed := f.delayed
		// Simulates explicit operator recovery after stopping the old worker.
		if err := a.Unlock(ctx, "my-app"); err != nil {
			t.Fatal(err)
		}
		if err := b.Lock(ctx, "my-app"); err != nil {
			t.Fatal(err)
		}
		f.transactionErr = nil
		latest := old
		latest.DeploymentID = "dep-02"
		latest.Generation = 2
		latest.Version = 2
		latest.Status = domain.StatusLive
		latest.ArtifactKey = "new.tar"
		if err := b.Save(ctx, latest); err != nil {
			t.Fatal(err)
		}
		f.mu.Lock()
		_, err := f.applyTransaction(delayed)
		f.mu.Unlock()
		if err == nil {
			t.Fatal("old transaction committed under replacement owner")
		}
		if got, err := b.GetLatest(ctx, "my-app"); err != nil || got != latest {
			t.Fatalf("latest overwritten %+v %v", got, err)
		}
		if got, err := b.LatestLive(ctx, "my-app"); err != nil || got != latest {
			t.Fatalf("live overwritten %+v %v", got, err)
		}
	}
}
func TestSaveWithoutOwnedLockCannotWrite(t *testing.T) {
	f := &fakeDDB{}
	s := storage(t, f)
	if err := s.Save(context.Background(), domain.Release{Project: "my-app", Version: 1, Type: domain.Static, Status: domain.StatusLive}); err == nil {
		t.Fatal("saved without lock")
	}
	for _, call := range f.calls {
		if call == "transaction" {
			t.Fatal("unowned save reached database")
		}
	}
}
