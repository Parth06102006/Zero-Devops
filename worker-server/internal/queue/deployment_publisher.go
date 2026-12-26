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
	GetNextPublishSeqNo() uint64
	PublishWithContext(context.Context, string, string, bool, bool, amqp.Publishing) error
}

type deploymentConfirmer struct {
	channel  confirmChannel
	confirms <-chan amqp.Confirmation
	returns  <-chan amqp.Return
	mu       sync.Mutex
	pending  uint64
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
	// A timed-out publish can still produce a mandatory return and a confirm.
	// Settle it before sending anything else on this channel.
	if p.pending != 0 {
		err := p.waitForConfirm(ctx)
		if p.pending != 0 {
			return fmt.Errorf("settle previous deployment publish: %w", err)
		}
	}
	tag := p.channel.GetNextPublishSeqNo()
	if err := p.channel.PublishWithContext(ctx, "", queue, true, false, publication); err != nil {
		return fmt.Errorf("publish deployment request: %w", err)
	}
	p.pending = tag
	return p.waitForConfirm(ctx)
}

func (p *deploymentConfirmer) waitForConfirm(ctx context.Context) error {
	select {
	case confirmation, ok := <-p.confirms:
		if !ok {
			return errors.New("deployment request publisher confirm channel closed")
		}
		if confirmation.DeliveryTag != p.pending {
			return fmt.Errorf("unexpected deployment confirmation tag %d, want %d", confirmation.DeliveryTag, p.pending)
		}
		p.pending = 0
		// RabbitMQ sends a mandatory return before its confirmation. The
		// buffered return is already available when the confirmation arrives.
		select {
		case returned, ok := <-p.returns:
			if !ok {
				return errors.New("deployment request return channel closed")
			}
			return fmt.Errorf("deployment request was unroutable: %s", returned.ReplyText)
		default:
		}
		if !confirmation.Ack {
			return errors.New("broker negatively acknowledged deployment request")
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
