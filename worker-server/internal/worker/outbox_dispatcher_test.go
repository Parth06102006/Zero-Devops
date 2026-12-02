package worker

import (
	"context"
	"errors"
	"testing"
	"time"

	"Zero_Devops/worker_server/internal/deploymentqueue"
	"Zero_Devops/worker_server/internal/domain"
)

func TestDispatchOutboxOnceMarksSentOnlyAfterConfirmedPublish(t *testing.T) {
	request := deploymentqueue.RequestV1{Version: deploymentqueue.VersionV1, DeploymentID: "dep-01", ProjectKey: "proj-abc", BuildNumber: 8, Generation: 12, Type: deploymentqueue.TypeDynamic, ImageDigest: "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}
	publication, err := deploymentqueue.Publishing(request)
	if err != nil {
		t.Fatal(err)
	}
	repo := &fakeDeploymentRepo{outbox: []domain.DeploymentOutboxEntry{{DeploymentID: request.DeploymentID, Payload: publication.Body, LeaseToken: "lease-01", Attempts: 1}}}
	queue := &fakeQueueUsecase{}
	if err := dispatchOutboxOnce(context.Background(), repo, queue, nil); err != nil {
		t.Fatal(err)
	}
	if len(queue.published) != 1 || repo.marked != request.DeploymentID || repo.released != "" {
		t.Fatalf("outbox dispatch state: published=%d marked=%q released=%q", len(queue.published), repo.marked, repo.released)
	}
}

func TestDispatchOutboxOnceReleasesOnPublishFailure(t *testing.T) {
	request := deploymentqueue.RequestV1{Version: deploymentqueue.VersionV1, DeploymentID: "dep-01", ProjectKey: "proj-abc", BuildNumber: 8, Generation: 12, Type: deploymentqueue.TypeDynamic, ImageDigest: "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}
	publication, err := deploymentqueue.Publishing(request)
	if err != nil {
		t.Fatal(err)
	}
	repo := &fakeDeploymentRepo{outbox: []domain.DeploymentOutboxEntry{{DeploymentID: request.DeploymentID, Payload: publication.Body, LeaseToken: "lease-01", Attempts: 2}}}
	queue := &fakeQueueUsecase{publishErr: errors.New("broker nack")}
	if err := dispatchOutboxOnce(context.Background(), repo, queue, nil); err == nil {
		t.Fatal("dispatcher ignored publish failure")
	}
	if repo.marked != "" || repo.released != request.DeploymentID || repo.retryAfter < time.Second || queue.published[0].DeploymentID != request.DeploymentID {
		t.Fatalf("failed dispatch was not leased for retry: %+v", repo)
	}
}

func TestDispatchOutboxOnceReleasesMalformedPayload(t *testing.T) {
	repo := &fakeDeploymentRepo{outbox: []domain.DeploymentOutboxEntry{{DeploymentID: "dep-01", Payload: []byte(`{"unknown":true}`), LeaseToken: "lease-01", Attempts: 1}}}
	queue := &fakeQueueUsecase{}
	if err := dispatchOutboxOnce(context.Background(), repo, queue, nil); err == nil {
		t.Fatal("dispatcher ignored malformed outbox payload")
	}
	if repo.released != "dep-01" || len(queue.published) != 0 {
		t.Fatalf("malformed event was not isolated: %+v", repo)
	}
}
