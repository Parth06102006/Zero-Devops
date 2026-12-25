package pgsql

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"Zero_Devops/worker_server/internal/deploymentqueue"
	"Zero_Devops/worker_server/internal/domain"

	"github.com/DATA-DOG/go-sqlmock"
)

func payloadForArtifact(deploymentID string, artifact domain.BuildArtifact) []byte {
	request := deploymentqueue.RequestV1{Version: deploymentqueue.VersionV1, DeploymentID: deploymentID, ProjectKey: artifact.ProjectKey, BuildNumber: artifact.BuildNumber, Generation: artifact.Generation}
	if artifact.Type == domain.BuildArtifactStatic {
		request.Type, request.ArtifactKey = deploymentqueue.TypeStatic, artifact.ArtifactKey
	} else {
		request.Type, request.ImageDigest = deploymentqueue.TypeDynamic, artifact.ImageDigest
	}
	publication, _ := deploymentqueue.Publishing(request)
	return publication.Body
}

func TestCompleteBuildAndQueueDeploymentCommitsArtifactAndOutboxTogether(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	artifact := domain.BuildArtifact{Type: domain.BuildArtifactStatic, ArtifactKey: "artifacts/proj-abc/sha256-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa.tar.gz", SHA256: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", BuildNumber: 8, ProjectKey: "proj-abc", Generation: 12}
	payload := payloadForArtifact("dep-01", artifact)
	mock.ExpectBegin()
	mock.ExpectExec("UPDATE deployments").WithArgs("dep-01", "static", artifact.ArtifactKey, nil, artifact.SHA256, int64(8), "proj-abc", int64(12)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("INSERT INTO deployment_outbox").WithArgs("dep-01", payload).WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectQuery("SELECT payload FROM deployment_outbox").WithArgs("dep-01").WillReturnRows(sqlmock.NewRows([]string{"payload"}).AddRow(payload))
	mock.ExpectCommit()

	repo := &pgSQLDeploymentRepository{Conn: db}
	if err := repo.CompleteBuildAndQueueDeployment(context.Background(), "dep-01", artifact, payload); err != nil {
		t.Fatal(err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestCompleteBuildAndQueueDeploymentRollsBackConflictingRetry(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	artifact := domain.BuildArtifact{Type: domain.BuildArtifactDynamic, ImageDigest: "sha256:" + strings.Repeat("b", 64), BuildNumber: 8, ProjectKey: "proj-abc", Generation: 12}
	payload := payloadForArtifact("dep-01", artifact)
	mock.ExpectBegin()
	mock.ExpectExec("UPDATE deployments").WithArgs("dep-01", "dynamic", nil, artifact.ImageDigest, nil, int64(8), "proj-abc", int64(12)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("INSERT INTO deployment_outbox").WithArgs("dep-01", payload).WillReturnResult(sqlmock.NewResult(1, 0))
	mock.ExpectQuery("SELECT payload FROM deployment_outbox").WithArgs("dep-01").WillReturnRows(sqlmock.NewRows([]string{"payload"}).AddRow([]byte(`{"version":1,"different":true}`)))
	mock.ExpectRollback()

	repo := &pgSQLDeploymentRepository{Conn: db}
	if err := repo.CompleteBuildAndQueueDeployment(context.Background(), "dep-01", artifact, payload); err == nil {
		t.Fatal("conflicting outbox retry was accepted")
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestCompleteBuildAndQueueDeploymentRejectsMismatchedPayloadBeforeTransaction(t *testing.T) {
	db, _, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	artifact := domain.BuildArtifact{Type: domain.BuildArtifactDynamic, ImageDigest: "sha256:" + strings.Repeat("b", 64), BuildNumber: 8, ProjectKey: "proj-abc", Generation: 12}
	payload := []byte(`{"version":1,"deployment_id":"different","project_key":"proj-abc","build_number":8,"generation":12,"type":"dynamic","image_digest":"sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"}`)
	repo := &pgSQLDeploymentRepository{Conn: db}
	if err := repo.CompleteBuildAndQueueDeployment(context.Background(), "dep-01", artifact, payload); err == nil || !strings.Contains(err.Error(), "payload metadata") {
		t.Fatalf("CompleteBuildAndQueueDeployment error = %v, want payload metadata mismatch", err)
	}
}

func TestOutboxClaimLeaseThenPublishOrRetry(t *testing.T) {
	t.Run("claim and mark sent", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = db.Close() }()
		payload := []byte(`{"version":1}`)
		mock.ExpectQuery("WITH ready AS").WithArgs(5, sqlmock.AnyArg(), int64(30)).WillReturnRows(sqlmock.NewRows([]string{"deployment_id", "payload", "lease_token", "attempts"}).AddRow("dep-01", payload, "lease-01", 1))
		mock.ExpectExec("UPDATE deployment_outbox SET published_at").WithArgs("dep-01", "lease-01").WillReturnResult(sqlmock.NewResult(0, 1))
		repo := &pgSQLDeploymentRepository{Conn: db}
		entries, err := repo.ClaimDeploymentOutbox(context.Background(), 5, 30*time.Second)
		if err != nil || len(entries) != 1 || entries[0].LeaseToken != "lease-01" || !bytes.Equal(entries[0].Payload, payload) {
			t.Fatalf("ClaimDeploymentOutbox() = %+v, %v", entries, err)
		}
		if err := repo.MarkDeploymentOutboxSent(context.Background(), "dep-01", "lease-01"); err != nil {
			t.Fatal(err)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("failed publish unlocks with retry delay", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = db.Close() }()
		mock.ExpectExec("UPDATE deployment_outbox SET locked_until = NULL").WithArgs("message broker unavailable", int64(10), "dep-01", "lease-01").WillReturnResult(sqlmock.NewResult(0, 1))
		repo := &pgSQLDeploymentRepository{Conn: db}
		if err := repo.ReleaseDeploymentOutbox(context.Background(), "dep-01", "lease-01", "message broker unavailable", 10*time.Second); err != nil {
			t.Fatal(err)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatal(err)
		}
	})
}

func TestOutboxRejectsInvalidClaimParameters(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	repo := &pgSQLDeploymentRepository{Conn: db}
	if _, err := repo.ClaimDeploymentOutbox(context.Background(), 0, time.Second); err == nil {
		t.Fatal("ClaimDeploymentOutbox accepted zero limit")
	}
	mock.ExpectExec("UPDATE deployment_outbox SET published_at").WithArgs("dep", "lease").WillReturnResult(sqlmock.NewResult(0, 0))
	if err := repo.MarkDeploymentOutboxSent(context.Background(), "dep", "lease"); !errors.Is(err, ErrOutboxLeaseLost) {
		t.Fatalf("MarkDeploymentOutboxSent() error = %v, want stale lease", err)
	}
}
