package queue

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"Zero_Devops/worker_server/internal/deploymentqueue"

	amqp "github.com/rabbitmq/amqp091-go"
)

const (
	deploymentRequestQueue = "deployment.requests"
	deploymentRequestDLQ   = "deployment.requests.dlq"
)

type confirmChannel interface {
	PublishWithContext(context.Context, string, string, bool, bool, amqp.Publishing) error
}

type deploymentConfirmer struct {
	channel  confirmChannel
	confirms <-chan amqp.Confirmation
	returns  <-chan amqp.Return
	mu       sync.Mutex
}

func (p *deploymentConfirmer) Publish(ctx context.Context, request deploymentqueue.RequestV1) error {
	publication, err := deploymentqueue.Publishing(request)
	if err != nil {
		return err
	}
	return p.PublishMessage(ctx, deploymentRequestQueue, publication)
}

func (p *deploymentConfirmer) PublishMessage(ctx context.Context, queue string, publication amqp.Publishing) error {
	if p == nil || p.channel == nil || p.confirms == nil {
		return errors.New("confirmed RabbitMQ publisher is not initialized")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.channel.PublishWithContext(ctx, "", queue, true, false, publication); err != nil {
		return fmt.Errorf("publish deployment request: %w", err)
	}
	select {
	case returned, ok := <-p.returns:
		if !ok {
			return errors.New("deployment request return channel closed")
		}
		select {
		case _, ok := <-p.confirms:
			if !ok {
				return errors.New("deployment request publisher confirm channel closed")
			}
			return fmt.Errorf("deployment request was unroutable: %s", returned.ReplyText)
		case <-ctx.Done():
			return ctx.Err()
		}
	case confirmation, ok := <-p.confirms:
		if !ok {
			return errors.New("deployment request publisher confirm channel closed")
		}
		if !confirmation.Ack {
			return errors.New("broker negatively acknowledged deployment request")
		}
		select {
		case returned, ok := <-p.returns:
			if !ok {
				return errors.New("deployment request return channel closed")
			}
			return fmt.Errorf("deployment request was unroutable: %s", returned.ReplyText)
		default:
			return nil
		}
	case <-ctx.Done():
		return ctx.Err()
	}
}
