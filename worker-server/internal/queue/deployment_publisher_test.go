package queue

import (
	"context"
	"errors"
	"testing"
	"time"

	"Zero_Devops/worker_server/internal/deploymentqueue"

	amqp "github.com/rabbitmq/amqp091-go"
)

type fakeConfirmChannel struct {
	confirm   amqp.Confirmation
	sequence  uint64
	onPublish func(amqp.Publishing)
	err       error
	pub       amqp.Publishing
	queue     string
	mandatory bool
}

func (f *fakeConfirmChannel) GetNextPublishSeqNo() uint64 {
	return f.sequence + 1
}

func (f *fakeConfirmChannel) PublishWithContext(_ context.Context, _, queue string, mandatory, _ bool, publication amqp.Publishing) error {
	f.queue, f.pub, f.mandatory = queue, publication, mandatory
	f.sequence++
	if f.onPublish != nil {
		f.onPublish(publication)
	}
	return f.err
}

func TestDeploymentPublisherRequiresBrokerConfirm(t *testing.T) {
	request := deploymentqueue.RequestV1{Version: deploymentqueue.VersionV1, DeploymentID: "dep-01", ProjectKey: "proj-abc", BuildNumber: 8, Generation: 12, Type: deploymentqueue.TypeDynamic, ImageDigest: "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}
	t.Run("ack", func(t *testing.T) {
		channel := &fakeConfirmChannel{confirm: amqp.Confirmation{Ack: true, DeliveryTag: 1}}
		confirms := make(chan amqp.Confirmation, 1)
		publisher := &deploymentConfirmer{channel: channel, confirms: confirms}
		confirms <- channel.confirm
		if err := publisher.Publish(context.Background(), request); err != nil {
			t.Fatal(err)
		}
		if channel.queue != deploymentRequestQueue || channel.pub.MessageId != request.DeploymentID || channel.pub.DeliveryMode != amqp.Persistent || !channel.mandatory {
			t.Fatalf("published to wrong durable queue: queue=%q message=%+v", channel.queue, channel.pub)
		}
	})

	t.Run("nack", func(t *testing.T) {
		channel := &fakeConfirmChannel{confirm: amqp.Confirmation{Ack: false, DeliveryTag: 1}}
		confirms := make(chan amqp.Confirmation, 1)
		publisher := &deploymentConfirmer{channel: channel, confirms: confirms}
		confirms <- channel.confirm
		if err := publisher.Publish(context.Background(), request); err == nil {
			t.Fatal("publisher accepted a broker nack")
		}
	})

	t.Run("publish failure", func(t *testing.T) {
		channel := &fakeConfirmChannel{err: errors.New("channel closed")}
		publisher := &deploymentConfirmer{channel: channel, confirms: make(chan amqp.Confirmation, 1)}
		if err := publisher.Publish(context.Background(), request); err == nil {
			t.Fatal("publisher ignored channel publish failure")
		}
	})

	t.Run("unroutable message is returned despite broker ack", func(t *testing.T) {
		channel := &fakeConfirmChannel{confirm: amqp.Confirmation{Ack: true, DeliveryTag: 1}}
		confirms := make(chan amqp.Confirmation, 1)
		returns := make(chan amqp.Return, 1)
		confirms <- channel.confirm
		returns <- amqp.Return{ReplyCode: 312, ReplyText: "NO_ROUTE"}
		publisher := &deploymentConfirmer{channel: channel, confirms: confirms, returns: returns}
		if err := publisher.Publish(context.Background(), request); err == nil {
			t.Fatal("publisher accepted a returned unroutable deployment request")
		}
	})

	t.Run("confirm wait honors context", func(t *testing.T) {
		channel := &fakeConfirmChannel{}
		publisher := &deploymentConfirmer{channel: channel, confirms: make(chan amqp.Confirmation)}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Millisecond)
		defer cancel()
		if err := publisher.Publish(ctx, request); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("Publish() error = %v, want deadline exceeded", err)
		}
	})
}

func TestLateConfirmationCannotSettleNextPublish(t *testing.T) {
	confirms := make(chan amqp.Confirmation, 1)
	returns := make(chan amqp.Return, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	channel := &fakeConfirmChannel{onPublish: func(msg amqp.Publishing) {
		if msg.MessageId == "A" {
			cancel()
			return
		}
		confirms <- amqp.Confirmation{DeliveryTag: 2, Ack: false}
	}}
	publisher := &deploymentConfirmer{channel: channel, confirms: confirms, returns: returns}
	if err := publisher.PublishMessage(ctx, deploymentRequestQueue, amqp.Publishing{MessageId: "A"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("publish A = %v, want context cancellation", err)
	}
	if err := publisher.PublishMessage(ctx, deploymentRequestQueue, amqp.Publishing{MessageId: "B"}); !errors.Is(err, context.Canceled) ||
		channel.sequence != 1 {
		t.Fatalf("publish B before A settled = %v, publish count = %d", err, channel.sequence)
	}

	returns <- amqp.Return{ReplyText: "NO_ROUTE"}
	confirms <- amqp.Confirmation{DeliveryTag: 1, Ack: true}
	wait, stop := context.WithTimeout(context.Background(), time.Second)
	defer stop()
	err := publisher.PublishMessage(wait, deploymentRequestQueue, amqp.Publishing{MessageId: "B"})
	if err == nil || err.Error() != "broker negatively acknowledged deployment request" || channel.sequence != 2 {
		t.Fatalf("publish B after late return and ack for A = %v, publish count = %d", err, channel.sequence)
	}
}
