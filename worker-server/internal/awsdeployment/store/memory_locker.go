package store

import (
	"context"
	"sync"

	"Zero_Devops/worker_server/internal/awsdeployment/domain"
)

type MemoryLocker struct {
	mu   sync.Mutex
	held map[string]bool
}

func NewMemoryLocker() *MemoryLocker {
	return &MemoryLocker{held: map[string]bool{}}
}

func (l *MemoryLocker) Lock(_ context.Context, project string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.held[project] {
		return domain.ErrLocked
	}
	l.held[project] = true
	return nil
}

func (l *MemoryLocker) Unlock(_ context.Context, project string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.held, project)
	return nil
}
