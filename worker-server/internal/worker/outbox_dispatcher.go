package worker

import (
	"context"
	"errors"
	"fmt"
	"time"

	"Zero_Devops/worker_server/internal/deploymentqueue"
	"Zero_Devops/worker_server/internal/domain"

	"go.uber.org/zap"
)

const maxOutboxBackoffShift = 6

const (
	outboxBatchSize = 20
	outboxLease     = 30 * time.Second
)

func dispatchOutboxOnce(ctx context.Context, repo domain.DeploymentRepository, queue domain.QueueUsecase, logger *zap.Logger) error {
	if logger == nil {
		logger = zap.NewNop()
	}
	entries, err := repo.ClaimDeploymentOutbox(ctx, outboxBatchSize, outboxLease)
	if err != nil {
		return fmt.Errorf("claim deployment outbox: %w", err)
	}
	var dispatchErr error
	for _, entry := range entries {
		request, err := deploymentqueue.DecodeV1(entry.Payload)
		if err == nil && request.DeploymentID != entry.DeploymentID {
			err = errors.New("outbox payload deployment ID does not match row")
		}
		if err == nil {
			err = queue.PublishDeploymentRequest(ctx, request)
		}
		if err != nil {
			retryAfter := outboxRetryDelay(entry.Attempts)
			if releaseErr := repo.ReleaseDeploymentOutbox(ctx, entry.DeploymentID, entry.LeaseToken, err.Error(), retryAfter); releaseErr != nil {
				dispatchErr = errors.Join(dispatchErr, fmt.Errorf("release deployment outbox %s: %w", entry.DeploymentID, releaseErr))
			}
			logger.Warn("deployment request publish deferred", zap.String("deployment_id", entry.DeploymentID), zap.Error(err), zap.Duration("retry_after", retryAfter))
			dispatchErr = errors.Join(dispatchErr, fmt.Errorf("publish deployment request %s: %w", entry.DeploymentID, err))
			continue
		}
		if err := repo.MarkDeploymentOutboxSent(ctx, entry.DeploymentID, entry.LeaseToken); err != nil {
			logger.Error("published deployment request but failed to mark outbox sent", zap.String("deployment_id", entry.DeploymentID), zap.Error(err))
			dispatchErr = errors.Join(dispatchErr, fmt.Errorf("mark deployment request %s sent: %w", entry.DeploymentID, err))
		}
	}
	return dispatchErr
}

func outboxRetryDelay(attempts int) time.Duration {
	shift := min(max(attempts-1, 0), maxOutboxBackoffShift)
	return time.Duration(1<<shift) * time.Second
}

func (w *workerUsecase) runOutboxDispatcher(logger *zap.Logger) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		if err := dispatchOutboxOnce(context.Background(), w.repo, w.queueClient, logger); err != nil {
			logger.Warn("deployment outbox pass had errors", zap.Error(err))
		}
		<-ticker.C
	}
}
