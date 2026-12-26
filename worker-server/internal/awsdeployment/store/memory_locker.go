// Package store provides in-memory stores for deployment state.
package store

import (
	"context"
	"sync"

	"Zero_Devops/worker_server/internal/awsdeployment/domain"
)

// MemoryLocker tracks locks in process memory.
type MemoryLocker struct {
	mu   sync.Mutex
	held map[string]bool
}

// NewMemoryLocker creates an empty in-memory locker.
func NewMemoryLocker() *MemoryLocker {
	return &MemoryLocker{held: map[string]bool{}}
}

// Lock acquires an in-memory project lock.
func (l *MemoryLocker) Lock(_ context.Context, project string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.held[project] {
		return domain.ErrLocked
	}
	l.held[project] = true
	return nil
}

// Unlock releases an in-memory project lock.
func (l *MemoryLocker) Unlock(_ context.Context, project string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.held, project)
	return nil
}
