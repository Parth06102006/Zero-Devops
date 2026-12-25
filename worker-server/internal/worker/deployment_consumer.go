package worker

import (
	"context"
	"errors"
	"time"

	"Zero_Devops/worker_server/internal/awsdeployment"
	awsdomain "Zero_Devops/worker_server/internal/awsdeployment/domain"
	"Zero_Devops/worker_server/internal/deploymentqueue"
	"Zero_Devops/worker_server/internal/domain"

	amqp "github.com/rabbitmq/amqp091-go"
	"go.uber.org/zap"
)

const deploymentStatusSuccess = "success"

const deploymentTimeout = 30 * time.Minute

func (w *workerUsecase) runDeploymentConsumer(deliveries <-chan amqp.Delivery, baseLogger *zap.Logger) {
	for message := range deliveries {
		request, err := deploymentqueue.DecodeV1(message.Body)
		if err == nil {
			err = deploymentqueue.ValidateMetadata(request, message.ContentType, message.MessageId, message.CorrelationId, message.Headers)
		}
		if err != nil {
			baseLogger.Error("rejecting invalid deployment request", zap.Error(err))
			if nackErr := message.Nack(false, false); nackErr != nil {
				baseLogger.Error("failed to reject deployment request", zap.Error(nackErr))
			}
			continue
		}
		logger := baseLogger.With(zap.String("deployment_id", request.DeploymentID), zap.String("project_key", request.ProjectKey))
		ctx, cancel := context.WithTimeout(context.Background(), deploymentTimeout)
		release, deployErr := w.coordinator.DeployWithAdmission(ctx, request, func() error {
			return w.queueClient.PublishStatusUpdate(statusMessage(request, "deploying", "", ""))
		})
		cancel()
		if errors.Is(deployErr, awsdomain.ErrRecoveryRequired) {
			logger.Error("deployment requires operator recovery; dead-lettering request", zap.Error(deployErr))
			if nackErr := message.Nack(false, false); nackErr != nil {
				logger.Error("failed to dead-letter recovery-required deployment", zap.Error(nackErr))
			}
			continue
		}
		if errors.Is(deployErr, awsdomain.ErrLocked) {
			logger.Info("project already has an active deployment; requeueing request")
			if nackErr := message.Nack(false, true); nackErr != nil {
				logger.Error("failed to requeue locked deployment", zap.Error(nackErr))
			}
			continue
		}
		if release.DeploymentID == "" && !errors.Is(deployErr, awsdeployment.ErrStaleGeneration) {
			if errors.Is(deployErr, awsdeployment.ErrDeploymentConflict) {
				logger.Error("deployment request conflicts with persisted release; dead-lettering", zap.Error(deployErr))
				if nackErr := message.Nack(false, false); nackErr != nil {
					logger.Error("failed to dead-letter conflicting deployment", zap.Error(nackErr))
				}
			} else {
				logger.Error("deployment admission failed before persisted result; requeueing", zap.Error(deployErr))
				if nackErr := message.Nack(false, true); nackErr != nil {
					logger.Error("failed to requeue deployment admission", zap.Error(nackErr))
				}
			}
			continue
		}
		status := terminalStatus(release, deployErr)
		errorMessage := release.ErrorMessage
		if deployErr != nil && errorMessage == "" {
			errorMessage = deployErr.Error()
		}
		logger.Info("deployment completed", zap.String("status", status), zap.Error(deployErr))
		if err := w.queueClient.PublishStatusUpdate(statusMessage(request, status, release.OutputURL, errorMessage)); err != nil {
			logger.Error("failed to publish terminal deployment status; requeueing", zap.Error(err))
			if nackErr := message.Nack(false, true); nackErr != nil {
				logger.Error("failed to requeue deployment after status failure", zap.Error(nackErr))
			}
			continue
		}
		if err := message.Ack(false); err != nil {
			logger.Error("failed to ack deployment request", zap.Error(err))
		}
	}
	baseLogger.Info("Deployment consumer delivery channel closed")
}

func terminalStatus(release awsdomain.Release, deployErr error) string {
	switch release.Status {
	case awsdomain.StatusLive:
		return deploymentStatusSuccess
	case awsdomain.StatusRolledback:
		return "rolled_back"
	case awsdomain.StatusPending:
		if deployErr != nil {
			return "failed"
		}
	}
	if errors.Is(deployErr, awsdeployment.ErrStaleGeneration) {
		return "canceled"
	}
	return "failed"
}

func statusMessage(request deploymentqueue.RequestV1, status, outputURL, errorMessage string) domain.DeployStatusMessage {
	return domain.DeployStatusMessage{
		DeploymentID: request.DeploymentID, ProjectKey: request.ProjectKey,
		BuildNumber: request.BuildNumber, Generation: request.Generation,
		Status: status, OutputURL: outputURL, ErrorMessage: errorMessage,
	}
}
