package store

import (
	"context"
	"sync"

	"Zero_Devops/worker_server/internal/awsdeployment/domain"
)

// ErrReleaseNotFound is retained as an alias for existing store callers.
var ErrReleaseNotFound = domain.ErrReleaseNotFound

// MemoryReleases stores release records in process memory.
type MemoryReleases struct {
	mu         sync.RWMutex
	releases   map[string][]domain.Release
	latestLive map[string]domain.Release
}

// NewMemoryReleases creates an empty in-memory release store.
func NewMemoryReleases() *MemoryReleases {
	return &MemoryReleases{
		releases:   make(map[string][]domain.Release),
		latestLive: make(map[string]domain.Release),
	}
}

// Save records a release attempt.
func (s *MemoryReleases) Save(_ context.Context, release domain.Release) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	// Retrying the same version must not erase the last successful release
	// while the new attempt is pending, failed, or rolled back.
	if release.Status == domain.StatusLive {
		s.latestLive[release.Project] = release
	}
	items := s.releases[release.Project]
	for i := range items {
		if items[i].Version == release.Version {
			// Keep records in last-save order so retrying an earlier version
			// is visible through GetLatest and LatestLive.
			copy(items[i:], items[i+1:])
			items[len(items)-1] = release
			s.releases[release.Project] = items
			return nil
		}
	}
	s.releases[release.Project] = append(items, release)
	return nil
}

// LatestLive returns the project's live release.
func (s *MemoryReleases) LatestLive(_ context.Context, project string) (domain.Release, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if release, ok := s.latestLive[project]; ok {
		return release, nil
	}
	return domain.Release{}, ErrReleaseNotFound
}

// GetAttempt returns the release for a specific build.
func (s *MemoryReleases) GetAttempt(_ context.Context, project string, version int) (domain.Release, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for index := range s.releases[project] {
		release := &s.releases[project][index]
		if release.Version == version {
			return *release, nil
		}
	}
	return domain.Release{}, ErrReleaseNotFound
}

// GetLatest returns the latest release for a project.
func (s *MemoryReleases) GetLatest(_ context.Context, project string) (domain.Release, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	items := s.releases[project]
	if len(items) == 0 {
		return domain.Release{}, ErrReleaseNotFound
	}
	return items[len(items)-1], nil
}

var _ domain.ReleaseStore = (*MemoryReleases)(nil)
