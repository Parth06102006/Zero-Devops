-- +goose Up
ALTER TYPE deployment_status ADD VALUE IF NOT EXISTS 'deploying';

ALTER TABLE deployments
    ADD COLUMN artifact_type TEXT,
    ADD COLUMN artifact_key TEXT,
    ADD COLUMN artifact_sha256 TEXT,
    ADD COLUMN image_digest TEXT,
    ADD COLUMN project_key TEXT,
    ADD COLUMN build_number BIGINT,
    ADD COLUMN revision_generation BIGINT;

ALTER TABLE deployments
    ADD CONSTRAINT deployments_artifact_type_check
        CHECK (artifact_type IS NULL OR artifact_type IN ('static', 'dynamic')),
    ADD CONSTRAINT deployments_artifact_reference_check
        CHECK (
            (artifact_type IS NULL AND artifact_key IS NULL AND image_digest IS NULL)
            OR (artifact_type = 'static' AND artifact_key IS NOT NULL AND image_digest IS NULL)
            OR (artifact_type = 'dynamic' AND artifact_key IS NULL AND image_digest IS NOT NULL)
        ),
    ADD CONSTRAINT deployments_build_metadata_check
        CHECK (
            (build_number IS NULL AND project_key IS NULL AND revision_generation IS NULL)
            OR (build_number > 0 AND project_key IS NOT NULL AND revision_generation > 0)
        );

CREATE TABLE deployment_outbox (
    deployment_id UUID PRIMARY KEY REFERENCES deployments(id) ON DELETE CASCADE,
    payload       BYTEA NOT NULL,
    attempts      INTEGER NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    available_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    locked_until  TIMESTAMPTZ,
    lease_token   TEXT,
    published_at  TIMESTAMPTZ,
    last_error    TEXT,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    CHECK ((locked_until IS NULL) = (lease_token IS NULL))
);

CREATE INDEX idx_deployment_outbox_ready
    ON deployment_outbox (available_at, created_at)
    WHERE published_at IS NULL;

-- +goose Down
DROP TABLE IF EXISTS deployment_outbox;

ALTER TABLE deployments
    DROP CONSTRAINT IF EXISTS deployments_artifact_type_check,
    DROP CONSTRAINT IF EXISTS deployments_artifact_reference_check,
    DROP CONSTRAINT IF EXISTS deployments_build_metadata_check,
    DROP COLUMN IF EXISTS artifact_type,
    DROP COLUMN IF EXISTS artifact_key,
    DROP COLUMN IF EXISTS artifact_sha256,
    DROP COLUMN IF EXISTS image_digest,
    DROP COLUMN IF EXISTS project_key,
    DROP COLUMN IF EXISTS build_number,
    DROP COLUMN IF EXISTS revision_generation;

ALTER TABLE deployments ALTER COLUMN status DROP DEFAULT;
ALTER TABLE deployments ALTER COLUMN status TYPE TEXT USING status::TEXT;
DROP TYPE deployment_status;
CREATE TYPE deployment_status AS ENUM ('pending', 'building', 'success', 'failed', 'canceled');
UPDATE deployments SET status = 'building' WHERE status = 'deploying';
ALTER TABLE deployments ALTER COLUMN status TYPE deployment_status USING status::deployment_status;
ALTER TABLE deployments ALTER COLUMN status SET DEFAULT 'pending'::deployment_status;
