package pgsql

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"Zero_Devops/server/internal/deployments/contract"
	buildrepo "Zero_Devops/server/internal/deployments/repository/pgsql"
	"Zero_Devops/server/internal/domain"

	"github.com/google/uuid"
)

func TestPostgresManualAndWebhookBuildsKeepOutboxAndSequence(t *testing.T) {
	db := newTestProjectDB(t)
	t.Cleanup(func() { _ = db.Close() })
	user, installation, installationNumber := seedProjectParents(t, db)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	settings := domain.BuildConfiguration{Executable: "go", Args: []string{"build"}, WorkingDir: ".", ScannerPolicyVersion: "v1"}
	scan := domain.CommandScanResult{Status: domain.CommandScanStatusApproved, PolicyVersion: "v1"}
	project := &domain.Project{
		UserID: user.String(), InstallationID: installation.String(), Name: "Test builds",
		GitHubRepositoryID: 12345, RepositoryOwner: "owner", RepositoryName: "fixture", RepositoryFullName: "owner/fixture",
		ConfiguredBranch: "refs/heads/main", ProjectWebhookEnabled: true, RepositoryAvailable: true,
		BuildConfiguration: settings, ConfigurationVersion: 1, CommandPolicyVersion: "v1", CommandScanResult: scan,
		CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}
	if err := NewPgSQLProjectRepository(db).Store(ctx, project); err != nil {
		t.Fatal(err)
	}
	delivery := uuid.New()
	t.Cleanup(func() {
		cleanup, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		if _, err := db.ExecContext(cleanup, "DELETE FROM deployments WHERE project_id = $1", project.ID); err != nil {
			t.Error(err)
		}
		if _, err := db.ExecContext(cleanup, "DELETE FROM webhook_deliveries WHERE id = $1", delivery); err != nil {
			t.Error(err)
		}
	})
	if _, err := db.ExecContext(ctx, "INSERT INTO webhook_deliveries (id, delivery_id, event_name) VALUES ($1, $2, 'push')", delivery, uuid.New()); err != nil {
		t.Fatal(err)
	}

	const sha = "0123456789abcdef0123456789abcdef01234567"
	const cloneURL = "https://github.com/owner/fixture.git"
	repo := buildrepo.NewPgSQLDeploymentRepository(db)
	manual := domain.Deployment{
		UserID: user.String(), RepoID: project.GitHubRepositoryID, CloneURL: cloneURL, ProjectID: project.ID,
		GithubInstallationID: installation.String(), CommitSHA: sha, RequestedRef: project.ConfiguredBranch,
		ManualIdempotencyKey: uuid.NewString(), ConfigurationSnapshot: settings, ConfigurationVersion: 1,
		CommandPolicyVersion: "v1", CommandScanResult: scan,
	}
	storeManual := func() (*domain.Deployment, error) {
		candidate := manual
		return repo.StoreProjectBuildWithOutbox(ctx, domain.StoreProjectBuildWithOutboxParams{
			Deployment: &candidate, EventID: uuid.NewString(), CorrelationID: uuid.NewString(),
			InstallationID: installationNumber, RepositoryFullName: project.RepositoryFullName,
		})
	}
	first, err := storeManual()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := storeManual(); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("repeat manual idempotency key = %v, want conflict", err)
	}
	webhook := domain.StoreWebhookBuildParams{
		ProjectID: project.ID, UserID: user.String(), RepoID: project.GitHubRepositoryID, CloneURL: cloneURL,
		GithubInstallationID: installation.String(), InstallationID: installationNumber, WebhookDeliveryID: delivery.String(),
		CommitSHA: sha, RequestedRef: project.ConfiguredBranch, ConfigurationSnapshot: settings, ConfigurationVersion: 1,
		CommandPolicyVersion: "v1", CommandScanResult: scan, EventID: uuid.NewString(), CorrelationID: uuid.NewString(),
	}
	second, err := repo.StoreWebhookBuildWithOutbox(ctx, webhook)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.StoreWebhookBuildWithOutbox(ctx, webhook); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("repeat webhook delivery = %v, want conflict", err)
	}
	if first.BuildNumber < 1 || second.BuildNumber != first.BuildNumber+1 {
		t.Fatalf("manual and webhook builds did not share a contiguous sequence: %d, %d", first.BuildNumber, second.BuildNumber)
	}
	assertBuildOutbox(ctx, t, db, first, 1)
	assertBuildOutbox(ctx, t, db, second, 2)
	var generation, sequence int64
	if err := db.QueryRowContext(ctx, "SELECT desired_revision_generation, next_build_number FROM projects WHERE id = $1", project.ID).
		Scan(&generation, &sequence); err != nil {
		t.Fatal(err)
	}
	if generation != 2 || sequence != second.BuildNumber {
		t.Fatalf("duplicates advanced project counters: generation=%d, sequence=%d", generation, sequence)
	}
}

func assertBuildOutbox(ctx context.Context, t *testing.T, db *sql.DB, build *domain.Deployment, generation int64) {
	t.Helper()
	var payload []byte
	if err := db.QueryRowContext(ctx, "SELECT payload FROM deployment_outbox WHERE deployment_id = $1", build.ID).Scan(&payload); err != nil {
		t.Fatal(err)
	}
	request, err := contract.DecodeV3(payload)
	if err != nil || request.BuildNumber != build.BuildNumber || request.Generation != generation || request.DeploymentID != build.ID ||
		request.CommitSHA != build.CommitSHA || request.ProjectID != build.ProjectID || request.Trigger != build.Trigger {
		t.Fatalf("outbox does not match accepted build %d: %v", build.BuildNumber, err)
	}
}
