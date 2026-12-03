// Package domain defines core domain types and interfaces for the worker server.
package domain

import (
	"context"

	"Zero_Devops/worker_server/internal/deploymentqueue"
	"Zero_Devops/worker_server/internal/deployments/contract"

	amqp "github.com/rabbitmq/amqp091-go"
)

// RabbitMQ holds the connection and channel for RabbitMQ messaging.
type RabbitMQ struct {
	Conn    *amqp.Connection
	Channel *amqp.Channel
}

// DeployJob represents a deployment job to be processed by the worker.
type DeployJob struct {
	DeploymentID    string `json:"deployment_id"`
	ContractVersion int    `json:"contract_version,omitempty"`
	ProjectID       string `json:"project_id,omitempty"`
	AWSProjectKey   string `json:"aws_project_key,omitempty"`
	BuildNumber     int64  `json:"build_number,omitempty"`
	Generation      int64  `json:"generation,omitempty"`
	CloneURL        string `json:"clone_url"`
	CommitSHA       string `json:"commit_sha"`
	RetryCount      int    `json:"retry_count"`
	RequestID       string `json:"request_id"`
	WorkingDir      string `json:"working_dir,omitempty"`
	Dockerfile      bool   `json:"dockerfile,omitempty"`
}

// DeployStatusMessage represents a status update for a deployment.
type DeployStatusMessage struct {
	DeploymentID string `json:"deployment_id"`
	ProjectKey   string `json:"project_key,omitempty"`
	BuildNumber  int64  `json:"build_number,omitempty"`
	Generation   int64  `json:"generation,omitempty"`
	Status       string `json:"status"`
	OutputURL    string `json:"output_url,omitempty"`
	ErrorMessage string `json:"error_message,omitempty"`
}

// QueueUsecase defines the interface for queue operations.
type QueueUsecase interface {
	Close()
	Channel() *amqp.Channel
	SetUpQueues() error
	PublishJob(job DeployJob) error
	PublishBuildRequest(request contract.BuildRequestV1) error
	PublishBuildRequestV2(request contract.BuildRequestV2) error
	PublishBuildRequestV3(request contract.BuildRequestV3) error
	PublishDeploymentRequest(ctx context.Context, request deploymentqueue.RequestV1) error
	ConsumeDeploymentRequests(prefetch int) (*amqp.Channel, <-chan amqp.Delivery, error)
	PublishStatusUpdate(status DeployStatusMessage) error
}
