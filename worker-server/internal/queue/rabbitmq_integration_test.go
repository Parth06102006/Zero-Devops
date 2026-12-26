package queue

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
)

func TestRabbitMQConfirmedDeploymentPublisher(t *testing.T) {
	address := os.Getenv("RABBITMQ_TEST_URL")
	if address == "" {
		t.Skip("set RABBITMQ_TEST_URL to run the RabbitMQ integration test")
	}
	conn, err := amqp.DialConfig(address, amqp.Config{Dial: amqp.DefaultDial(5 * time.Second)})
	if err != nil {
		t.Fatal("connect to test broker:", err)
	}
	defer func() { _ = conn.Close() }()
	channel, err := conn.Channel()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = channel.Close() }()
	queue, err := channel.QueueDeclare("", false, true, true, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := channel.Confirm(false); err != nil {
		t.Fatal(err)
	}
	publisher := &deploymentConfirmer{
		channel: channel, confirms: channel.NotifyPublish(make(chan amqp.Confirmation, 1)),
		returns: channel.NotifyReturn(make(chan amqp.Return, 1)),
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	message := amqp.Publishing{MessageId: "fixture", Body: []byte("deployment fixture"), DeliveryMode: amqp.Persistent}
	if err := publisher.PublishMessage(ctx, queue.Name+"-missing", message); err == nil || !strings.Contains(err.Error(), "unroutable") {
		t.Fatalf("mandatory unroutable publish = %v", err)
	}
	if err := publisher.PublishMessage(ctx, queue.Name, message); err != nil {
		t.Fatal(err)
	}
	got, ok, err := channel.Get(queue.Name, true)
	if err != nil || !ok || got.MessageId != message.MessageId || !bytes.Equal(got.Body, message.Body) {
		t.Fatalf("confirmed message did not arrive in the test queue: found=%t, error=%v", ok, err)
	}
}
