package worker

import (
	"context"
	"testing"
	"time"

	awsdomain "Zero_Devops/worker_server/internal/awsdeployment/domain"
	"Zero_Devops/worker_server/internal/deploymentqueue"
	"Zero_Devops/worker_server/internal/deployments/contract"
	"Zero_Devops/worker_server/internal/domain"

	amqp "github.com/rabbitmq/amqp091-go"
)

type fakeQueueUsecase struct {
	channel    *amqp.Channel
	publishErr error
	published  []deploymentqueue.RequestV1
	statuses   []domain.DeployStatusMessage
	statusErr  error
}

func (f *fakeQueueUsecase) Close() {
}

func (f *fakeQueueUsecase) Channel() *amqp.Channel {
	return f.channel
}

func (f *fakeQueueUsecase) SetUpQueues() error {
	return nil
}

func (f *fakeQueueUsecase) PublishJob(_ domain.DeployJob) error {
	return nil
}

func (f *fakeQueueUsecase) PublishBuildRequest(_ contract.BuildRequestV1) error   { return nil }
func (f *fakeQueueUsecase) PublishBuildRequestV2(_ contract.BuildRequestV2) error { return nil }
func (f *fakeQueueUsecase) PublishBuildRequestV3(_ contract.BuildRequestV3) error { return nil }
func (f *fakeQueueUsecase) PublishDeploymentRequest(_ context.Context, request deploymentqueue.RequestV1) error {
	f.published = append(f.published, request)
	return f.publishErr
}
func (f *fakeQueueUsecase) ConsumeDeploymentRequests(_ int) (*amqp.Channel, <-chan amqp.Delivery, error) {
	return nil, nil, nil
}

func (f *fakeQueueUsecase) PublishStatusUpdate(status domain.DeployStatusMessage) error {
	f.statuses = append(f.statuses, status)
	return f.statusErr
}

type fakeCoordinator struct {
	release         awsdomain.Release
	err             error
	admissionCalled bool
	skipAdmission   bool
}

func (f *fakeCoordinator) DeployWithAdmission(_ context.Context, _ deploymentqueue.RequestV1, onDeploying func() error) (awsdomain.Release, error) {
	if onDeploying != nil && !f.skipAdmission {
		if err := onDeploying(); err != nil {
			return awsdomain.Release{}, err
		}
		f.admissionCalled = true
	}
	return f.release, f.err
}

type fakeCredentialProvider struct{}

func (f *fakeCredentialProvider) GetCloneCredential(_ context.Context, _ string) (domain.CloneCredential, error) {
	return domain.CloneCredential{Username: "x-access-token", Token: "token"}, nil
}

type fakeStaticPublisher struct{}

func (f *fakeStaticPublisher) Publish(_ context.Context, projectKey string, _ int64, _ string) (string, string, error) {
	return "artifacts/" + projectKey + "/sha256-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa.tar.gz", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", nil
}

type fakeImagePublisher struct{}

func (f *fakeImagePublisher) Publish(_ context.Context, _, _, _ string) (string, error) {
	return "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", nil
}

type fakeDeploymentRepo struct {
	outbox     []domain.DeploymentOutboxEntry
	marked     string
	released   string
	retryAfter time.Duration
}

func (f *fakeDeploymentRepo) Insert(_ context.Context, _ domain.DeployJob) error {
	return nil
}
func (f *fakeDeploymentRepo) UpdateStatus(_ context.Context, _, _ string, _ int) error {
	return nil
}
func (f *fakeDeploymentRepo) UpdateOutputURL(_ context.Context, _, _ string) error {
	return nil
}
func (f *fakeDeploymentRepo) ReadImageTag(_ context.Context, _ string) (string, error) {
	return "", nil
}
func (f *fakeDeploymentRepo) MarkBuilding(_ context.Context, _ string) error {
	return nil
}
func (f *fakeDeploymentRepo) MarkFailed(_ context.Context, _, _ string) error {
	return nil
}
func (f *fakeDeploymentRepo) MarkCanceled(_ context.Context, _, _ string) error {
	return nil
}
func (f *fakeDeploymentRepo) MarkFinished(_ context.Context, _, _ string) error {
	return nil
}
func (f *fakeDeploymentRepo) CompleteBuildAndQueueDeployment(_ context.Context, _ string, _ domain.BuildArtifact, _ []byte) error {
	return nil
}
func (f *fakeDeploymentRepo) ClaimDeploymentOutbox(_ context.Context, _ int, _ time.Duration) ([]domain.DeploymentOutboxEntry, error) {
	return f.outbox, nil
}
func (f *fakeDeploymentRepo) MarkDeploymentOutboxSent(_ context.Context, deploymentID, _ string) error {
	f.marked = deploymentID
	return nil
}
func (f *fakeDeploymentRepo) ReleaseDeploymentOutbox(_ context.Context, deploymentID, _, _ string, retryAfter time.Duration) error {
	f.released, f.retryAfter = deploymentID, retryAfter
	return nil
}

func TestNewWorkerUsecaseStoresDependencies(t *testing.T) {
	queueClient := &fakeQueueUsecase{channel: &amqp.Channel{}}
	repo := &fakeDeploymentRepo{}
	staticPublisher := &fakeStaticPublisher{}
	imagePublisher := &fakeImagePublisher{}
	coordinator := &fakeCoordinator{}
	credentials := &fakeCredentialProvider{}

	usecase := NewWorkerUsecase(queueClient, repo, staticPublisher, imagePublisher, coordinator, credentials)

	workerClient, ok := usecase.(*workerUsecase)
	if !ok {
		t.Fatalf("NewWorkerUsecase returned %T, want *workerUsecase", usecase)
	}
	if workerClient.queueClient != queueClient {
		t.Fatal("queue dependency was not stored")
	}
	if workerClient.repo != repo {
		t.Fatal("repo dependency was not stored")
	}
	if workerClient.staticPublisher != staticPublisher || workerClient.imagePublisher != imagePublisher {
		t.Fatal("artifact publisher dependencies were not stored")
	}
	if workerClient.coordinator != coordinator {
		t.Fatal("deployment coordinator dependency was not stored")
	}
	if workerClient.credentialProvider != credentials {
		t.Fatal("credential dependency was not stored")
	}
}

func TestWorkerUsecaseImplementsDomainInterface(_ *testing.T) {
	var _ domain.WorkerUsecase = (*workerUsecase)(nil)
}
