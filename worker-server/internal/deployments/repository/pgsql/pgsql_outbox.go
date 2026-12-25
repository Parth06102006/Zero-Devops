package pgsql

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"Zero_Devops/worker_server/internal/deploymentqueue"
	"Zero_Devops/worker_server/internal/domain"
)

const maxOutboxErrorBytes = 2000

const outboxLeaseTokenBytes = 16

// ErrOutboxLeaseLost indicates the worker no longer owns the outbox entry.
var ErrOutboxLeaseLost = errors.New("deployment outbox lease was lost")

func (m *pgSQLDeploymentRepository) CompleteBuildAndQueueDeployment(
	ctx context.Context, deploymentID string, artifact domain.BuildArtifact, payload []byte,
) error {
	artifactKey, imageDigest, artifactSHA, err := validateBuildArtifact(deploymentID, artifact, payload)
	if err != nil {
		return err
	}

	tx, err := m.Conn.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin build completion transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	result, err := tx.ExecContext(ctx, `
		UPDATE deployments SET
			status = 'deploying', artifact_type = $2, artifact_key = $3,
			image_digest = $4, artifact_sha256 = $5, build_number = $6,
			project_key = $7, revision_generation = $8, error_message = '', updated_at = now()
		WHERE id = $1 AND (
			artifact_type IS NULL OR (artifact_type = $2 AND artifact_key IS NOT DISTINCT FROM $3
			AND image_digest IS NOT DISTINCT FROM $4 AND artifact_sha256 IS NOT DISTINCT FROM $5
			AND build_number = $6 AND project_key = $7 AND revision_generation = $8)
		)`, deploymentID, string(artifact.Type), artifactKey, imageDigest, artifactSHA, artifact.BuildNumber, artifact.ProjectKey, artifact.Generation)
	if err != nil {
		return fmt.Errorf("persist build artifact reference: %w", err)
	}
	rows, err := result.RowsAffected()
	if err != nil || rows != 1 {
		return errors.New("deployment is missing or already has a conflicting artifact")
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO deployment_outbox (deployment_id, payload) VALUES ($1, $2)
		ON CONFLICT (deployment_id) DO NOTHING`, deploymentID, payload); err != nil {
		return fmt.Errorf("insert deployment outbox event: %w", err)
	}
	var stored []byte
	if err := tx.QueryRowContext(ctx, `SELECT payload FROM deployment_outbox WHERE deployment_id = $1`, deploymentID).Scan(&stored); err != nil {
		return fmt.Errorf("verify deployment outbox event: %w", err)
	}
	if !bytes.Equal(stored, payload) {
		return errors.New("deployment outbox retry conflicts with previously stored payload")
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit build completion transaction: %w", err)
	}
	return nil
}

func validateBuildArtifact(deploymentID string, artifact domain.BuildArtifact, payload []byte) (artifactKey, imageDigest, artifactSHA any, err error) {
	if deploymentID == "" || len(payload) == 0 || !hasBuildIdentity(artifact) {
		return nil, nil, nil, errors.New("invalid completed build or deployment payload")
	}
	request, err := deploymentqueue.DecodeV1(payload)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("invalid deployment outbox payload: %w", err)
	}
	if !matchesBuildArtifact(request, deploymentID, artifact) {
		return nil, nil, nil, errors.New("deployment outbox payload metadata does not match build artifact")
	}
	switch artifact.Type {
	case domain.BuildArtifactStatic:
		projectKey, digest, err := deploymentqueue.ParseArtifactKey(artifact.ArtifactKey)
		if err != nil || artifact.SHA256 != digest || artifact.ImageDigest != "" || request.Type != deploymentqueue.TypeStatic ||
			request.ArtifactKey != artifact.ArtifactKey {
			return nil, nil, nil, errors.New("invalid static build artifact reference")
		}
		if projectKey != artifact.ProjectKey {
			return nil, nil, nil, errors.New("static artifact project key does not match build")
		}
		artifactKey, artifactSHA = artifact.ArtifactKey, artifact.SHA256
	case domain.BuildArtifactDynamic:
		if artifact.ImageDigest == "" || artifact.ArtifactKey != "" || artifact.SHA256 != "" || request.Type != deploymentqueue.TypeDynamic ||
			request.ImageDigest != artifact.ImageDigest {
			return nil, nil, nil, errors.New("invalid dynamic build artifact reference")
		}
		imageDigest = artifact.ImageDigest
	default:
		return nil, nil, nil, errors.New("unknown build artifact type")
	}

	return artifactKey, imageDigest, artifactSHA, nil
}

func hasBuildIdentity(artifact domain.BuildArtifact) bool {
	return artifact.BuildNumber >= 1 && artifact.Generation >= 1 && artifact.ProjectKey != ""
}

func matchesBuildArtifact(request deploymentqueue.RequestV1, deploymentID string, artifact domain.BuildArtifact) bool {
	return request.DeploymentID == deploymentID && request.ProjectKey == artifact.ProjectKey &&
		request.BuildNumber == artifact.BuildNumber && request.Generation == artifact.Generation
}

func (m *pgSQLDeploymentRepository) ClaimDeploymentOutbox(ctx context.Context, limit int, lease time.Duration) ([]domain.DeploymentOutboxEntry, error) {
	if limit < 1 || limit > 100 || lease < time.Second || lease > 15*time.Minute {
		return nil, errors.New("invalid deployment outbox claim limit or lease duration")
	}
	tokenBytes := make([]byte, outboxLeaseTokenBytes)
	if _, err := rand.Read(tokenBytes); err != nil {
		return nil, fmt.Errorf("generate outbox lease token: %w", err)
	}
	token := hex.EncodeToString(tokenBytes)
	rows, err := m.Conn.QueryContext(ctx, `
		WITH ready AS (
			SELECT deployment_id FROM deployment_outbox
			WHERE published_at IS NULL AND available_at <= now()
				AND (locked_until IS NULL OR locked_until < now())
			ORDER BY created_at LIMIT $1 FOR UPDATE SKIP LOCKED
		)
		UPDATE deployment_outbox AS o SET
			lease_token = $2, locked_until = now() + make_interval(secs => $3::double precision),
			attempts = o.attempts + 1, updated_at = now()
		FROM ready WHERE o.deployment_id = ready.deployment_id
		RETURNING o.deployment_id, o.payload, o.lease_token, o.attempts`, limit, token, int64(lease.Seconds()))
	if err != nil {
		return nil, fmt.Errorf("claim deployment outbox events: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var entries []domain.DeploymentOutboxEntry
	for rows.Next() {
		var entry domain.DeploymentOutboxEntry
		if err := rows.Scan(&entry.DeploymentID, &entry.Payload, &entry.LeaseToken, &entry.Attempts); err != nil {
			return nil, fmt.Errorf("scan deployment outbox event: %w", err)
		}
		entries = append(entries, entry)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate deployment outbox events: %w", err)
	}
	return entries, nil
}

func (m *pgSQLDeploymentRepository) MarkDeploymentOutboxSent(ctx context.Context, deploymentID, leaseToken string) error {
	result, err := m.Conn.ExecContext(ctx, `
		UPDATE deployment_outbox SET published_at = now(), locked_until = NULL, lease_token = NULL,
			last_error = NULL, updated_at = now()
		WHERE deployment_id = $1 AND lease_token = $2 AND published_at IS NULL`, deploymentID, leaseToken)
	if err != nil {
		return fmt.Errorf("mark deployment outbox sent: %w", err)
	}
	return requireOutboxLease(result)
}

func (m *pgSQLDeploymentRepository) ReleaseDeploymentOutbox(ctx context.Context, deploymentID, leaseToken, message string, retryAfter time.Duration) error {
	if retryAfter < time.Second || retryAfter > time.Hour {
		return errors.New("invalid outbox retry delay")
	}
	message = strings.TrimSpace(message)
	if len(message) > maxOutboxErrorBytes {
		message = message[:maxOutboxErrorBytes]
	}
	result, err := m.Conn.ExecContext(ctx, `
		UPDATE deployment_outbox SET locked_until = NULL, lease_token = NULL,
			available_at = now() + make_interval(secs => $2::double precision), last_error = $1, updated_at = now()
		WHERE deployment_id = $3 AND lease_token = $4 AND published_at IS NULL`, message, int64(retryAfter.Seconds()), deploymentID, leaseToken)
	if err != nil {
		return fmt.Errorf("release deployment outbox lease: %w", err)
	}
	return requireOutboxLease(result)
}

func requireOutboxLease(result sql.Result) error {
	rows, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rows != 1 {
		return ErrOutboxLeaseLost
	}
	return nil
}
