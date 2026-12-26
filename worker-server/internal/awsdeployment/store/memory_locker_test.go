package store

import (
	"context"
	"errors"
	"testing"

	"Zero_Devops/worker_server/internal/awsdeployment/domain"
)

func TestMemoryLocker(t *testing.T) {
	locker := NewMemoryLocker()
	ctx := context.Background()

	if err := locker.Lock(ctx, "my-app"); err != nil {
		t.Fatalf("first Lock() = %v, want nil", err)
	}
	if err := locker.Lock(ctx, "my-app"); !errors.Is(err, domain.ErrLocked) {
		t.Fatalf("second Lock() = %v, want ErrLocked", err)
	}
	if err := locker.Lock(ctx, "other-app"); err != nil {
		t.Fatalf("Lock(other-app) = %v, want nil", err)
	}

	if err := locker.Unlock(ctx, "my-app"); err != nil {
		t.Fatalf("Unlock() = %v, want nil", err)
	}
	if err := locker.Lock(ctx, "my-app"); err != nil {
		t.Fatalf("Lock() after Unlock() = %v, want nil", err)
	}
}
