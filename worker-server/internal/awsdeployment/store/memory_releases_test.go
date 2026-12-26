package store

import (
	"context"
	"errors"
	"sync"
	"testing"

	"Zero_Devops/worker_server/internal/awsdeployment/domain"
)

func TestMemoryReleases(t *testing.T) {
	ctx := context.Background()
	s := NewMemoryReleases()
	for _, get := range []func(context.Context, string) (domain.Release, error){s.GetLatest, s.LatestLive} {
		if _, err := get(ctx, "missing"); !errors.Is(err, domain.ErrReleaseNotFound) {
			t.Fatalf("missing project error = %v", err)
		}
	}
	save := func(version int, status domain.ReleaseStatus) {
		t.Helper()
		if err := s.Save(ctx, domain.Release{Project: "app", Version: version, Status: status}); err != nil {
			t.Fatal(err)
		}
	}
	save(1, domain.StatusLive)
	save(2, domain.StatusLive)
	// Retrying an older version must become the latest attempt, not remain
	// hidden behind the record that was originally inserted after it.
	save(1, domain.StatusPending)
	latest, err := s.GetLatest(ctx, "app")
	if err != nil || latest.Version != 1 || latest.Status != domain.StatusPending {
		t.Fatalf("latest retry = %+v, %v", latest, err)
	}
	live, err := s.LatestLive(ctx, "app")
	if err != nil || live.Version != 2 {
		t.Fatalf("latest live during retry = %+v, %v", live, err)
	}
	save(1, domain.StatusLive)
	live, err = s.LatestLive(ctx, "app")
	if err != nil || live.Version != 1 {
		t.Fatalf("latest live after retry = %+v, %v", live, err)
	}
	if len(s.releases["app"]) != 2 {
		t.Fatalf("updates duplicated release records: %+v", s.releases["app"])
	}
	if _, err := s.GetLatest(ctx, "another-app"); !errors.Is(err, domain.ErrReleaseNotFound) {
		t.Fatalf("project isolation error = %v", err)
	}
}

func TestLatestLiveSurvivesFailedRetry(t *testing.T) {
	ctx := context.Background()
	s := NewMemoryReleases()
	live := domain.Release{Project: "app", Version: 1, Status: domain.StatusLive, Revision: "old", Digest: "original"}
	if err := s.Save(ctx, live); err != nil {
		t.Fatal(err)
	}
	for _, status := range []domain.ReleaseStatus{domain.StatusPending, domain.StatusRolledback, domain.StatusFailed} {
		retry := domain.Release{Project: "app", Version: 1, Status: status, Digest: "retry"}
		if err := s.Save(ctx, retry); err != nil {
			t.Fatal(err)
		}
		got, err := s.LatestLive(ctx, "app")
		if err != nil || got != live {
			t.Fatalf("LatestLive after %s = %+v, %v; want original successful release", status, got, err)
		}
		latest, err := s.GetLatest(ctx, "app")
		if err != nil || latest != retry {
			t.Fatalf("GetLatest = %+v, %v", latest, err)
		}
	}
}

func TestMemoryReleasesConcurrentAccess(t *testing.T) {
	s := NewMemoryReleases()
	var wg sync.WaitGroup
	for i := 1; i <= 20; i++ {
		wg.Add(1)
		go func(version int) {
			defer wg.Done()
			ctx := context.Background()
			if err := s.Save(ctx, domain.Release{Project: "app", Version: version, Status: domain.StatusLive}); err != nil {
				t.Error(err)
			}
			_, _ = s.GetLatest(ctx, "app")
			_, _ = s.LatestLive(ctx, "app")
		}(i)
	}
	wg.Wait()
	if len(s.releases["app"]) != 20 {
		t.Fatalf("lost concurrent writes: %d", len(s.releases["app"]))
	}
}
