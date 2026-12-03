package worker

import (
	"errors"
	"testing"

	awsdomain "Zero_Devops/worker_server/internal/awsdeployment/domain"
	"Zero_Devops/worker_server/internal/deploymentqueue"

	amqp "github.com/rabbitmq/amqp091-go"
	"go.uber.org/zap"
)

type fakeAcknowledger struct {
	calls   int
	acks    int
	nacks   int
	requeue bool
}

func (a *fakeAcknowledger) Ack(_ uint64, _ bool) error {
	a.calls++
	a.acks++
	return nil
}
func (a *fakeAcknowledger) Nack(_ uint64, _ bool, requeue bool) error {
	a.calls++
	a.nacks++
	a.requeue = requeue
	return nil
}
func (a *fakeAcknowledger) Reject(_ uint64, requeue bool) error {
	a.calls++
	a.nacks++
	a.requeue = requeue
	return nil
}

func requestDelivery(t *testing.T, request deploymentqueue.RequestV1) amqp.Delivery {
	t.Helper()
	publication, err := deploymentqueue.Publishing(request)
	if err != nil {
		t.Fatal(err)
	}
	return amqp.Delivery{Acknowledger: &fakeAcknowledger{}, DeliveryTag: 4, ContentType: publication.ContentType,
		MessageId: publication.MessageId, CorrelationId: publication.CorrelationId, Headers: publication.Headers, Body: publication.Body}
}

func runOneDeploymentMessage(t *testing.T, usecase *workerUsecase, message amqp.Delivery) *fakeAcknowledger {
	t.Helper()
	deliveries := make(chan amqp.Delivery, 1)
	deliveries <- message
	close(deliveries)
	usecase.runDeploymentConsumer(deliveries, zap.NewNop())
	ack, ok := message.Acknowledger.(*fakeAcknowledger)
	if !ok {
		t.Fatal("unexpected acknowledger")
	}
	return ack
}

func TestDeploymentConsumerPublishesDeployingThenVerifiedTerminalStatus(t *testing.T) {
	request := deploymentqueue.RequestV1{Version: deploymentqueue.VersionV1, DeploymentID: "dep-01", ProjectKey: "proj-abc", BuildNumber: 8, Generation: 12, Type: deploymentqueue.TypeDynamic, ImageDigest: "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}
	queue := &fakeQueueUsecase{}
	coordinator := &fakeCoordinator{release: awsdomain.Release{DeploymentID: request.DeploymentID, Project: request.ProjectKey, Version: int(request.BuildNumber), Generation: request.Generation, Type: awsdomain.Dynamic, Digest: request.ImageDigest, Status: awsdomain.StatusLive, OutputURL: "https://app.example"}}
	usecase := &workerUsecase{queueClient: queue, coordinator: coordinator}
	ack := runOneDeploymentMessage(t, usecase, requestDelivery(t, request))
	if !coordinator.admissionCalled || len(queue.statuses) != 2 || queue.statuses[0].Status != "deploying" || queue.statuses[1].Status != "success" || queue.statuses[1].OutputURL != "https://app.example" || ack.calls != 1 {
		t.Fatalf("consumer result: admission=%v statuses=%+v ack=%+v", coordinator.admissionCalled, queue.statuses, ack)
	}
}

func TestRecoveryRequiredDeploymentIsDeadLetteredWithoutFalseTerminalStatus(t *testing.T) {
	request := deploymentqueue.RequestV1{Version: deploymentqueue.VersionV1, DeploymentID: "dep-01", ProjectKey: "proj-abc", BuildNumber: 8, Generation: 12, Type: deploymentqueue.TypeDynamic, ImageDigest: "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}
	queue := &fakeQueueUsecase{}
	coordinator := &fakeCoordinator{release: awsdomain.Release{DeploymentID: request.DeploymentID, Status: awsdomain.StatusPending}, err: awsdomain.ErrRecoveryRequired}
	usecase := &workerUsecase{queueClient: queue, coordinator: coordinator}
	ack := runOneDeploymentMessage(t, usecase, requestDelivery(t, request))
	if len(queue.statuses) != 1 || queue.statuses[0].Status != "deploying" || ack.acks != 0 || ack.nacks != 1 || ack.requeue {
		t.Fatalf("recovery-required outcome was reported terminal or requeued: statuses=%+v ack=%+v", queue.statuses, ack)
	}
}

func TestDuplicateTerminalDeploymentDoesNotRegressToDeploying(t *testing.T) {
	request := deploymentqueue.RequestV1{Version: deploymentqueue.VersionV1, DeploymentID: "dep-01", ProjectKey: "proj-abc", BuildNumber: 8, Generation: 12, Type: deploymentqueue.TypeDynamic, ImageDigest: "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}
	queue := &fakeQueueUsecase{}
	coordinator := &fakeCoordinator{skipAdmission: true, release: awsdomain.Release{DeploymentID: request.DeploymentID, Project: request.ProjectKey, Version: int(request.BuildNumber), Generation: request.Generation, Type: awsdomain.Dynamic, Digest: request.ImageDigest, Status: awsdomain.StatusLive}}
	usecase := &workerUsecase{queueClient: queue, coordinator: coordinator}
	_ = runOneDeploymentMessage(t, usecase, requestDelivery(t, request))
	if coordinator.admissionCalled || len(queue.statuses) != 1 || queue.statuses[0].Status != "success" {
		t.Fatalf("duplicate delivery regressed status: admission=%v statuses=%+v", coordinator.admissionCalled, queue.statuses)
	}
}

func TestDeploymentConsumerRequeuesWhenDeployingStatusCannotBeConfirmed(t *testing.T) {
	request := deploymentqueue.RequestV1{Version: deploymentqueue.VersionV1, DeploymentID: "dep-01", ProjectKey: "proj-abc", BuildNumber: 8, Generation: 12, Type: deploymentqueue.TypeDynamic, ImageDigest: "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}
	queue := &fakeQueueUsecase{statusErr: errors.New("broker unavailable")}
	coordinator := &fakeCoordinator{release: awsdomain.Release{DeploymentID: request.DeploymentID, Status: awsdomain.StatusLive}}
	usecase := &workerUsecase{queueClient: queue, coordinator: coordinator}
	ack := runOneDeploymentMessage(t, usecase, requestDelivery(t, request))
	if coordinator.admissionCalled || len(queue.statuses) != 1 || !ack.requeue {
		t.Fatalf("consumer ran deployment without a confirmed deploying status: admitted=%v statuses=%+v requeue=%v", coordinator.admissionCalled, queue.statuses, ack.requeue)
	}
}
