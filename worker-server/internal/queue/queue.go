// Package queue provides RabbitMQ queue operations for the worker server.
package queue

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"Zero_Devops/worker_server/internal/deploymentqueue"
	"Zero_Devops/worker_server/internal/deployments/contract"
	"Zero_Devops/worker_server/internal/domain"

	amqp "github.com/rabbitmq/amqp091-go"
	"go.uber.org/zap"
)

const brokerConfirmTimeout = 10 * time.Second

const deadLetterExchangeArgument = "x-dead-letter-exchange"

const deadLetterRoutingKeyArgument = "x-dead-letter-routing-key"

const deploymentDeadLetterExchange = "deploy.dlx"

type queueUsecase struct {
	queueClient        *domain.RabbitMQ
	logger             *zap.Logger
	publisherChannel   *amqp.Channel
	deploymentConsumer *amqp.Channel
	deploymentPub      *deploymentConfirmer
}

// NewQueueUsecase creates a new QueueUsecase with the given logger, connection, and channel.
func NewQueueUsecase(logger *zap.Logger, conn *amqp.Connection, channel *amqp.Channel) domain.QueueUsecase {
	return &queueUsecase{
		queueClient: &domain.RabbitMQ{
			Conn:    conn,
			Channel: channel,
		},
		logger: logger,
	}
}

func (r *queueUsecase) failOnError(err error, msg string) {
	if err != nil {
		r.logger.Panic(msg, zap.Error(err))
	}
}

// Close closes the RabbitMQ connection and channel.
func (r *queueUsecase) Close() {
	queueClient := r.queueClient
	if r.publisherChannel != nil {
		if cerr := r.publisherChannel.Close(); cerr != nil {
			r.logger.Error("failed to close deployment publisher channel", zap.Error(cerr))
		}
	}
	if r.deploymentConsumer != nil {
		if cerr := r.deploymentConsumer.Close(); cerr != nil {
			r.logger.Error("failed to close deployment consumer channel", zap.Error(cerr))
		}
	}
	if cerr := queueClient.Channel.Close(); cerr != nil {
		r.logger.Error("failed to close rabbitmq channel", zap.Error(cerr))
	}
	if cerr := queueClient.Conn.Close(); cerr != nil {
		r.logger.Error("failed to close rabbitmq connection", zap.Error(cerr))
	}
}

// Channel returns the RabbitMQ channel.
func (r *queueUsecase) Channel() *amqp.Channel {
	return r.queueClient.Channel
}

// SetUpQueues declares the exchanges and queues required for the worker.
func (r *queueUsecase) ensureExchange(name, kind string) error {
	ch, err := r.queueClient.Conn.Channel()
	if err != nil {
		return err
	}
	defer func() { _ = ch.Close() }()

	err = ch.ExchangeDeclarePassive(name, kind, true, false, false, false, nil)
	if err == nil {
		return nil
	}

	return r.queueClient.Channel.ExchangeDeclare(
		name, kind, true, false, false, false, nil,
	)
}

func (r *queueUsecase) ensureQueue(name string, args amqp.Table) error {
	ch, err := r.queueClient.Conn.Channel()
	if err != nil {
		return err
	}
	defer func() { _ = ch.Close() }()

	_, err = ch.QueueDeclarePassive(name, true, false, false, false, args)
	if err == nil {
		return nil
	}

	_, err = r.queueClient.Channel.QueueDeclare(name, true, false, false, false, args)
	return err
}

func (r *queueUsecase) ensureQueueWithDLQ(name, dlqName, _ string, args amqp.Table) error {
	if err := r.ensureQueue(dlqName, nil); err != nil {
		return err
	}

	if err := r.queueClient.Channel.QueueBind(dlqName, dlqName, deploymentDeadLetterExchange, false, nil); err != nil {
		return err
	}

	return r.ensureQueue(name, args)
}

func (r *queueUsecase) SetUpQueues() error {
	if err := r.ensureExchange(deploymentDeadLetterExchange, "direct"); err != nil {
		r.failOnError(err, "Failed to create the Exchange")
		return err
	}

	argsJobs := amqp.Table{
		deadLetterExchangeArgument:   deploymentDeadLetterExchange,
		deadLetterRoutingKeyArgument: "deploy.jobs.dlq",
	}
	if err := r.ensureQueueWithDLQ("deploy.jobs", "deploy.jobs.dlq", "deploy.jobs.dlq", argsJobs); err != nil {
		r.failOnError(err, "Failed to set up job queue")
		return err
	}

	argsStatus := amqp.Table{
		deadLetterExchangeArgument:   deploymentDeadLetterExchange,
		deadLetterRoutingKeyArgument: "deploy.status.dlq",
	}
	if err := r.ensureQueueWithDLQ("deploy.status", "deploy.status.dlq", "deploy.status.dlq", argsStatus); err != nil {
		r.failOnError(err, "Failed to set up status queue")
		return err
	}

	argsDeploymentRequests := amqp.Table{
		deadLetterExchangeArgument:   deploymentDeadLetterExchange,
		deadLetterRoutingKeyArgument: deploymentRequestDLQ,
	}
	if err := r.ensureQueueWithDLQ(deploymentRequestQueue, deploymentRequestDLQ, deploymentRequestDLQ, argsDeploymentRequests); err != nil {
		r.failOnError(err, "Failed to set up deployment request queue")
		return err
	}

	return r.setupDeploymentPublisher()
}

// PublishJob publishes a deploy job to the queue.
func (r *queueUsecase) PublishJob(job domain.DeployJob) error {
	body, err := json.Marshal(job)

	if err != nil {
		r.failOnError(err, "Failed to Receive Jobs")
		return err
	}

	return r.queueClient.Channel.Publish(
		"",
		"deploy.jobs",
		false,
		false,
		amqp.Publishing{
			ContentType:  "application/json",
			DeliveryMode: amqp.Persistent,
			Body:         body,
		},
	)
}

// PublishBuildRequest publishes a complete deploy.jobs V1 request.
func (r *queueUsecase) PublishBuildRequest(request contract.BuildRequestV1) error {
	publishing, err := contract.Publishing(request)
	if err != nil {
		return err
	}
	return r.queueClient.Channel.Publish("", "deploy.jobs", false, false, publishing)
}

// PublishBuildRequestV2 preserves the opt-in snapshot across worker retries.
func (r *queueUsecase) PublishBuildRequestV2(request contract.BuildRequestV2) error {
	publishing, err := contract.PublishingV2(request)
	if err != nil {
		return err
	}
	return r.queueClient.Channel.Publish("", "deploy.jobs", false, false, publishing)
}

// PublishBuildRequestV3 preserves deployment metadata across worker retries.
func (r *queueUsecase) PublishBuildRequestV3(request contract.BuildRequestV3) error {
	publishing, err := contract.PublishingV3(request)
	if err != nil {
		return err
	}
	return r.queueClient.Channel.Publish("", "deploy.jobs", false, false, publishing)
}

func (r *queueUsecase) setupDeploymentPublisher() error {
	if r.deploymentPub != nil {
		return nil
	}
	channel, err := r.queueClient.Conn.Channel()
	if err != nil {
		return err
	}
	if err := channel.Confirm(false); err != nil {
		_ = channel.Close()
		return err
	}
	r.publisherChannel = channel
	r.deploymentPub = &deploymentConfirmer{
		channel:  channel,
		confirms: channel.NotifyPublish(make(chan amqp.Confirmation, 1)),
		returns:  channel.NotifyReturn(make(chan amqp.Return, 1)),
	}
	return nil
}

// ConsumeDeploymentRequests creates a channel isolated from the build consumer.
func (r *queueUsecase) ConsumeDeploymentRequests(prefetch int) (*amqp.Channel, <-chan amqp.Delivery, error) {
	if prefetch < 1 || prefetch > 20 || r.deploymentConsumer != nil {
		return nil, nil, errors.New("invalid deployment consumer prefetch or consumer already open")
	}
	channel, err := r.queueClient.Conn.Channel()
	if err != nil {
		return nil, nil, err
	}
	if err := channel.Qos(prefetch, 0, false); err != nil {
		_ = channel.Close()
		return nil, nil, err
	}
	deliveries, err := channel.Consume(deploymentRequestQueue, "", false, false, false, false, nil)
	if err != nil {
		_ = channel.Close()
		return nil, nil, err
	}
	r.deploymentConsumer = channel
	return channel, deliveries, nil
}

// PublishDeploymentRequest waits for a RabbitMQ publisher confirm before returning.
func (r *queueUsecase) PublishDeploymentRequest(ctx context.Context, request deploymentqueue.RequestV1) error {
	if r.deploymentPub == nil {
		return errors.New("deployment request publisher is not initialized; call SetUpQueues first")
	}
	return r.deploymentPub.Publish(ctx, request)
}

// PublishStatusUpdate publishes a deployment status message to the queue.
func (r *queueUsecase) PublishStatusUpdate(status domain.DeployStatusMessage) error {
	body, err := json.Marshal(status)

	if err != nil {
		r.failOnError(err, "Failed to Publish Status")
		return err
	}

	if r.deploymentPub == nil {
		return errors.New("status publisher is not initialized; call SetUpQueues first")
	}
	ctx, cancel := context.WithTimeout(context.Background(), brokerConfirmTimeout)
	defer cancel()
	return r.deploymentPub.PublishMessage(ctx, "deploy.status", amqp.Publishing{
		ContentType: "application/json", DeliveryMode: amqp.Persistent, Body: body,
	})
}
