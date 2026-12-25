package pgsql

import (
	"bytes"
	"context"
	"database/sql"
	"os"
	"testing"
	"time"

	"Zero_Devops/worker_server/internal/deploymentqueue"
	"Zero_Devops/worker_server/internal/domain"

	_ "github.com/lib/pq"
)

func TestPostgresBuildCompletionOutboxLeaseAndByteExactPayload(t *testing.T) {
	dsn := os.Getenv("WORKER_DATABASE_DSN")
	if dsn == "" {
		t.Skip("set WORKER_DATABASE_DSN to run PostgreSQL integration test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	db, err := sql.Open("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if err := db.PingContext(ctx); err != nil {
		t.Fatal(err)
	}
	const deploymentID = "8ee39750-87f4-4d67-95df-fb2a1020abe3"
	if _, err := db.ExecContext(ctx, `DELETE FROM deployments WHERE id = $1`, deploymentID); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_, _ = db.ExecContext(context.Background(), `DELETE FROM deployments WHERE id = $1`, deploymentID)
	}()
	if _, err := db.ExecContext(ctx, `INSERT INTO deployments (id, clone_url) VALUES ($1, 'https://example.invalid/repo.git')`, deploymentID); err != nil {
		t.Fatal(err)
	}
	request := deploymentqueue.RequestV1{Version: deploymentqueue.VersionV1, DeploymentID: deploymentID, ProjectKey: "proj-it", BuildNumber: 17, Generation: 4, Type: deploymentqueue.TypeStatic, ArtifactKey: "artifacts/proj-it/sha256-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa.tar.gz"}
	publication, err := deploymentqueue.Publishing(request)
	if err != nil {
		t.Fatal(err)
	}
	artifact := domain.BuildArtifact{Type: domain.BuildArtifactStatic, ArtifactKey: request.ArtifactKey, SHA256: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", BuildNumber: request.BuildNumber, ProjectKey: request.ProjectKey, Generation: request.Generation}
	repo := NewPgSQLDeploymentRepository(db)
	if err := repo.CompleteBuildAndQueueDeployment(ctx, deploymentID, artifact, publication.Body); err != nil {
		t.Fatal(err)
	}
	entries, err := repo.ClaimDeploymentOutbox(ctx, 1, time.Minute)
	if err != nil || len(entries) != 1 || entries[0].DeploymentID != deploymentID || !bytes.Equal(entries[0].Payload, publication.Body) {
		t.Fatalf("claimed deployment outbox = %+v, %v", entries, err)
	}
	if err := repo.MarkDeploymentOutboxSent(ctx, deploymentID, entries[0].LeaseToken); err != nil {
		t.Fatal(err)
	}
	entries, err = repo.ClaimDeploymentOutbox(ctx, 1, time.Minute)
	if err != nil || len(entries) != 0 {
		t.Fatalf("published outbox row was claimed again: %+v, %v", entries, err)
	}
}
