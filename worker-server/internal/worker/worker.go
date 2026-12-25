// Package worker implements the deployment worker that processes jobs from RabbitMQ.
package worker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	awsdomain "Zero_Devops/worker_server/internal/awsdeployment/domain"
	"Zero_Devops/worker_server/internal/deploymentqueue"
	"Zero_Devops/worker_server/internal/deployments"
	"Zero_Devops/worker_server/internal/deployments/contract"
	"Zero_Devops/worker_server/internal/domain"

	appMiddleware "Zero_Devops/worker_server/internal/middleware"

	amqp "github.com/rabbitmq/amqp091-go"
	"github.com/spf13/viper"
	"go.uber.org/zap"
)

type deploymentCoordinator interface {
	DeployWithAdmission(context.Context, deploymentqueue.RequestV1, func() error) (awsdomain.Release, error)
}

type workerUsecase struct {
	queueClient        domain.QueueUsecase
	repo               domain.DeploymentRepository
	staticPublisher    domain.StaticArtifactPublisher
	imagePublisher     domain.ImageArtifactPublisher
	coordinator        deploymentCoordinator
	credentialProvider domain.CloneCredentialProvider
}

// NewWorkerUsecase creates a new WorkerUsecase with the given dependencies.
func NewWorkerUsecase(
	queueClient domain.QueueUsecase,
	repo domain.DeploymentRepository,
	staticPublisher domain.StaticArtifactPublisher,
	imagePublisher domain.ImageArtifactPublisher,
	coordinator deploymentCoordinator,
	credentialProvider domain.CloneCredentialProvider,
) domain.WorkerUsecase {
	return &workerUsecase{
		queueClient:        queueClient,
		repo:               repo,
		staticPublisher:    staticPublisher,
		imagePublisher:     imagePublisher,
		coordinator:        coordinator,
		credentialProvider: credentialProvider,
	}
}

func decodeBuildDelivery(msg amqp.Delivery) (contract.BuildRequestV1, contract.BuildRequestV2, contract.BuildRequestV3, error) {
	var version struct {
		Version int `json:"version"`
	}
	if err := json.Unmarshal(msg.Body, &version); err != nil {
		return contract.BuildRequestV1{}, contract.BuildRequestV2{}, contract.BuildRequestV3{}, err
	}
	if version.Version == contract.VersionV3 {
		request, err := contract.DecodeV3(msg.Body)
		if err == nil {
			err = contract.ValidateMetadataV3(request, msg.ContentType, msg.MessageId, msg.CorrelationId, msg.Headers)
		}
		return request.BuildRequestV1, contract.BuildRequestV2{}, request, err
	}
	if version.Version == contract.VersionV2 {
		request, err := contract.DecodeV2(msg.Body)
		if err == nil {
			err = contract.ValidateMetadataV2(request, msg.ContentType, msg.MessageId, msg.CorrelationId, msg.Headers)
		}
		return request.BuildRequestV1, request, contract.BuildRequestV3{}, err
	}
	request, err := contract.DecodeV1(msg.Body)
	if err == nil {
		err = contract.ValidateMetadata(request, msg.ContentType, msg.MessageId, msg.CorrelationId, msg.Headers)
	}
	return request, contract.BuildRequestV2{}, contract.BuildRequestV3{}, err
}

// StartWorker starts consuming deploy jobs from RabbitMQ and processing them.
func (w *workerUsecase) StartWorker(baseLogger *zap.Logger) error {
	r := w.queueClient.Channel()

	err := r.Qos(
		1,
		0,
		false,
	)

	if err != nil {
		baseLogger.Error("error creating worker", zap.Error(err))
		return err
	}

	msgs, err := r.Consume(
		"deploy.jobs",
		"",    // consumer tag (auto-generated)
		false, // autoAck is false, so we ack manually.
		false, false, false, nil,
	)
	if err != nil {
		return err
	}

	deploymentChannel, deploymentDeliveries, err := w.queueClient.ConsumeDeploymentRequests(1)
	if err != nil {
		return fmt.Errorf("register deployment consumer: %w", err)
	}
	if w.coordinator == nil {
		_ = deploymentChannel.Close()
		return errors.New("deployment coordinator is not configured")
	}
	baseLogger.Info("Worker consumer registered. Listening for 'deploy.jobs' messages on RabbitMQ...")
	go w.runOutboxDispatcher(baseLogger)
	go w.runDeploymentConsumer(deploymentDeliveries, baseLogger)

	w.consumeBuildJobs(msgs, baseLogger)
	return nil
}

func (w *workerUsecase) consumeBuildJobs(msgs <-chan amqp.Delivery, baseLogger *zap.Logger) {
	for msg := range msgs {
		request, requestV2, requestV3, err := decodeBuildDelivery(msg)
		if err != nil {
			// requeue=false invokes the established deploy.jobs DLQ policy. Never
			// interpret malformed/legacy requests as the former job shape.
			baseLogger.Error("rejecting invalid deploy.jobs message", zap.Error(err))
			if nackErr := msg.Nack(false, false); nackErr != nil {
				baseLogger.Error("failed to nack message", zap.Error(nackErr))
			}
			continue
		}
		job := domain.DeployJob{
			DeploymentID:    request.DeploymentID,
			ContractVersion: request.Version,
			ProjectID:       request.ProjectID,
			Generation:      request.Generation,
			BuildNumber:     requestV3.BuildNumber,
			AWSProjectKey:   requestV3.AWSProjectKey,
			CloneURL:        request.CloneURL,
			CommitSHA:       request.CommitSHA,
			RetryCount:      request.RetryCount,
			RequestID:       request.CorrelationID,
			WorkingDir:      request.Configuration.WorkingDir,
			Dockerfile:      requestV2.Dockerfile != nil && *requestV2.Dockerfile || requestV3.Dockerfile != nil && *requestV3.Dockerfile,
		}

		logger := baseLogger.With(zap.String("request_id", job.RequestID))
		ctx := appMiddleware.WithLogger(context.Background(), logger)

		logger.Info("received deploy job message", zap.Uint64("delivery_tag", msg.DeliveryTag))

		err = w.buildAndQueueDeployment(ctx, job, logger)

		maxRetriesCount := viper.GetInt("MAX_RETRIES_COUNT")

		if maxRetriesCount == 0 {
			maxRetriesCount = 3
		}

		if err != nil {
			logger.Error("deployment job failed", zap.String("deployment_id", job.DeploymentID), zap.Error(err))
			request.RetryCount++
			job.RetryCount = request.RetryCount
			if request.RetryCount >= maxRetriesCount {
				errMsg := fmt.Sprintf("max retries (%d) exceeded: %s", maxRetriesCount, err.Error())
				if err := w.repo.MarkCanceled(ctx, job.DeploymentID, errMsg); err != nil {
					logger.Error("failed to mark deployment as canceled", zap.Error(err))
				}
				if pubErr := w.queueClient.PublishStatusUpdate(domain.DeployStatusMessage{
					DeploymentID: job.DeploymentID,
					Status:       "canceled",
					ErrorMessage: errMsg,
				}); pubErr != nil {
					logger.Error("failed to publish canceled status", zap.Error(pubErr))
				}
				if nackErr := msg.Nack(false, false); nackErr != nil {
					logger.Error("failed to nack message", zap.Error(nackErr))
				}
			} else {
				// Keep the accepted wire version and build selection on retries.
				var publishErr error
				switch request.Version {
				case contract.VersionV3:
					requestV3.RetryCount = request.RetryCount
					publishErr = w.queueClient.PublishBuildRequestV3(requestV3)
				case contract.VersionV2:
					requestV2.RetryCount = request.RetryCount
					publishErr = w.queueClient.PublishBuildRequestV2(requestV2)
				default:
					publishErr = w.queueClient.PublishBuildRequest(request)
				}
				if publishErr != nil {
					if nackErr := msg.Nack(false, true); nackErr != nil {
						logger.Error("failed to nack message", zap.Error(nackErr))
					}
					continue
				}
				if ackErr := msg.Ack(false); ackErr != nil {
					logger.Error("failed to ack message", zap.Error(ackErr))
				}
			}
			continue
		}

		logger.Info("deployment job completed", zap.String("deployment_id", job.DeploymentID))
		if ackErr := msg.Ack(false); ackErr != nil {
			logger.Error("failed to ack message", zap.Error(ackErr))
		}
	}

	baseLogger.Info("Worker consumer delivery channel closed")
}

func (w *workerUsecase) buildAndQueueDeployment(ctx context.Context, job domain.DeployJob, logger *zap.Logger) error {
	credential, err := w.credentialProvider.GetCloneCredential(ctx, job.DeploymentID)
	if err != nil {
		return fmt.Errorf("get clone credential: %w", err)
	}
	artifact, err := deployments.ProcessDeployment(ctx, w.repo, job, credential, w.staticPublisher, w.imagePublisher, w.queueClient, job.RetryCount, logger)
	if err != nil {
		return err
	}
	return w.completeBuild(ctx, job.DeploymentID, artifact)
}

func (w *workerUsecase) completeBuild(ctx context.Context, deploymentID string, artifact *domain.BuildArtifact) error {
	if artifact == nil {
		return errors.New("build completed without an artifact reference")
	}
	request := deploymentqueue.RequestV1{
		Version: deploymentqueue.VersionV1, DeploymentID: deploymentID,
		ProjectKey: artifact.ProjectKey, BuildNumber: artifact.BuildNumber, Generation: artifact.Generation,
	}
	switch artifact.Type {
	case domain.BuildArtifactStatic:
		request.Type, request.ArtifactKey = deploymentqueue.TypeStatic, artifact.ArtifactKey
	case domain.BuildArtifactDynamic:
		request.Type, request.ImageDigest = deploymentqueue.TypeDynamic, artifact.ImageDigest
	default:
		return fmt.Errorf("unknown build artifact type %q", artifact.Type)
	}
	publication, err := deploymentqueue.Publishing(request)
	if err != nil {
		return err
	}
	return w.repo.CompleteBuildAndQueueDeployment(ctx, deploymentID, *artifact, publication.Body)
}
