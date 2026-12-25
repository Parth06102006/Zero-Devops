package domain

import (
	"context"
	"time"
)

// DeploymentRepository defines the interface for deployment data operations.
type DeploymentRepository interface {
	Insert(ctx context.Context, job DeployJob) error
	UpdateStatus(ctx context.Context, deploymentID string, status string, retryCount int) error
	UpdateOutputURL(ctx context.Context, deploymentID string, outputURL string) error
	ReadImageTag(ctx context.Context, deploymentID string) (string, error)
	MarkBuilding(ctx context.Context, deploymentID string) error
	MarkFailed(ctx context.Context, deploymentID string, errMsg string) error
	MarkCanceled(ctx context.Context, deploymentID string, errMsg string) error
	MarkFinished(ctx context.Context, deploymentID string, outputURL string) error
	CompleteBuildAndQueueDeployment(ctx context.Context, deploymentID string, artifact BuildArtifact, payload []byte) error
	ClaimDeploymentOutbox(ctx context.Context, limit int, lease time.Duration) ([]DeploymentOutboxEntry, error)
	MarkDeploymentOutboxSent(ctx context.Context, deploymentID, leaseToken string) error
	ReleaseDeploymentOutbox(ctx context.Context, deploymentID, leaseToken, message string, retryAfter time.Duration) error
}

// DeploymentOutboxEntry records a queued deployment and its publication lease.
type DeploymentOutboxEntry struct {
	DeploymentID string
	Payload      []byte
	LeaseToken   string
	Attempts     int
}
