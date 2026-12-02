# Worker-server AWS Deployment Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Build and deploy static and dynamic applications from worker-server through separate RabbitMQ stages, with AWS emulation for integration tests.

**Architecture:** Preserve the existing build consumer and add an outbox-backed deployment-request consumer in the same service. Static builders produce immutable S3 archives; Dockerfile and other dynamic builds push immutable ECR images. Port the validated deployment operations from aws-pipeline into the worker-server module, retain PostgreSQL for build/status and DynamoDB for deployment locks/releases, and report final results over deploy.status.

**Tech Stack:** Go 1.25, PostgreSQL, RabbitMQ, Buildah, AWS SDK for Go v2, Docker Compose, LocalStack (or fake AWS clients where LocalStack does not emulate a service).

**Spec:** `docs/superpowers/specs/2026-12-02-worker-server-aws-deployment-design.md`

## Global Constraints

- Do not alter immutable deploy.jobs V1/V2; add V3 and continue V1/V2 consumption through a drain-based rollout.
- Explicit Dockerfile jobs are dynamic containers; static builders alone use the static-site publishing path.
- Use lowercase permanent project IDs as AWS project keys; carry build number and revision generation end-to-end.
- Publish deployment requests from a PostgreSQL outbox with RabbitMQ publisher confirms; expect at-least-once delivery and make effects idempotent.
- Never report success until the deployed version is verified; use per-project locks and preserve recovery data for uncertain outcomes.
- Use temporary SDK credentials in production, fake credentials only for the AWS emulator, and never commit real AWS credentials.
- Never fall back silently to R2 or fake AWS deployment when real AWS mode is enabled.
- No live AWS changes or acceptance without explicit credentials and separately approved infrastructure.

## Review Focus

- Malformed/unknown V3 fields and envelope/version mismatches are rejected to the build DLQ.
- Static archive extraction/creation rejects symlinks, traversal, oversized content, missing root index.html, and invalid version metadata.
- ECR push never uses mutable tags as deployment identity and returns only a validated digest under the trusted account/repository.
- Duplicate or stale deployment requests cannot overwrite a newer project generation; uncertain outcomes retain coordination state.
- Outbox publishing failures, process restarts, RabbitMQ redeliveries, and status-queue failures do not lose deployment work or report premature success.

---

### Task 1: Add build request V3 across server and worker

**Files:**
- Modify: `server/internal/deployments/contract/contract.go` and `contract_test.go`
- Modify: `server/internal/deployments/contract/outbox.go` and `outbox_test.go`
- Modify: `server/internal/deployments/repository/pgsql/pgsql_deployment.go` and tests
- Create: `schemas/deploy-jobs-v3.schema.json` and strict fixtures/tests
- Modify: `worker-server/internal/deployments/contract/contract.go` and `contract_test.go`
- Modify: `worker-server/internal/domain/queue.go`
- Modify: `worker-server/internal/worker/worker.go` and tests

**Interface:** V3 extends the V1/V2 build input with required `build_number` (positive int64) and `aws_project_key` (validated lowercase project ID); retains Dockerfile selection and generation. Worker decode returns a normalized build job while preserving its wire version for retries.

- [x] Add tests for valid V3, missing metadata, malformed project key, unknown properties, envelope mismatch, and V1/V2 compatibility; run them and observe the expected failures.
- [x] Implement V3 encode/decode/publish and have manual/webhook server outboxes emit V3 using the transactionally assigned build number and lowercased project ID.
- [x] Teach worker to consume V1/V2/V3; V1/V2 jobs remain build-compatible but cannot enter AWS deployment without V3 metadata.
- [x] Run `cd server && go test ./internal/deployments/...` and `cd worker-server && go test ./internal/deployments/contract ./internal/worker`.

### Task 2: Publish immutable static and dynamic artifacts

**Files:**
- Create: `worker-server/internal/artifacts/static_archive.go` and tests
- Create: `worker-server/internal/artifacts/publisher.go` and tests
- Modify: `worker-server/internal/deployments/deployments.go` and tests
- Modify: `worker-server/internal/domain/uploadClient.go` and relevant fakes
- Modify: worker AWS dependencies in `worker-server/go.mod` only as needed

**Interface:** `StaticPublisher.Publish(ctx, projectKey, buildNumber, siteDir) (artifactKey string, sha256 string, err error)`; `ImagePublisher.Publish(ctx, projectKey, deploymentID, localImageTag) (imageDigest string, err error)`. Dockerfile jobs always use the dynamic publisher. Static builds export `/usr/share/nginx/html` from the Buildah-built image into a private directory before packaging.

- [x] Write tests for deterministic static archive keys/version.json and unsafe/missing outputs; run red.
- [x] Write tests for ECR credential/push/digest behavior through injected clients/command runner; run red.
- [x] Implement archive validation/hash/S3 upload and Buildah-to-ECR publishing with immutable tags; never expose credentials in logs or command arguments.
- [x] Defer `ProcessDeployment` integration to Task 3, where the artifact reference can be persisted atomically before the build delivery is acknowledged.
- [x] Run `cd worker-server && go test ./internal/artifacts ./internal/awsservice/ecr ./internal/deployments/...`.

### Task 3: Add durable deployment-request outbox and queue

**Files:**
- Modify: `worker-server/internal/domain/deployment.go` and `queue.go`
- Modify: `worker-server/internal/deployments/repository/pgsql/pgsql_deployment.go`
- Create: worker migration adding artifact fields and `deployment_outbox`
- Modify: `worker-server/internal/queue/queue.go` and tests
- Create: `worker-server/internal/deploymentqueue/contract.go` and tests
- Modify: `worker-server/internal/worker/worker.go` and tests

**Interface:** Versioned deployment request fields: deployment ID, lower-case project key, build number, generation, `static|dynamic`, and exactly one artifact key or image digest. Repository `CompleteBuildAndQueueDeployment` persists artifact metadata and outbox row atomically; `ClaimDeploymentOutbox`, `MarkDeploymentOutboxSent`, and retry update provide dispatch operations.

- [x] Add contract tests for valid static/dynamic requests, contradictory/missing artifact references, unknown fields, and invalid identifiers; run red.
- [x] Add repository/outbox tests for atomic completion and restart/retry states; run red.
- [x] Add durable request and DLQ queue declarations plus publisher-confirm dispatch; write tests for confirm, nack, unroutable return, and publish failure behavior.
- [x] Persist the outbox row before acking deploy.jobs; acknowledge only once artifact metadata and outbox are committed.
- [x] Run `cd worker-server && go test ./internal/deploymentqueue ./internal/queue ./internal/deployments/repository/pgsql ./internal/worker`.

### Task 4: Add deployment consumer and AWS deployment core

**Files:**
- Create: `worker-server/internal/awsdeployment/` ports, service wiring, and tests
- Port required packages from `/home/parthgarg_6106_gmail_com/aws-pipeline/internal/{artifact,deployservice,deployment,digest,domain,httpcheck,routing,store}` into worker-server internal packages, adjusting imports and Go SDK versions without changing the separate aws-pipeline checkout.
- Port only the AWS adapters needed from aws-pipeline `internal/awsservice/{alb,cf,ecr,ecs,s3}` and the DynamoDB store; retain fakeable client interfaces.
- Modify: `worker-server/cmd/worker-server/main.go` and config
- Modify: `worker-server/internal/worker/worker.go` to run independent build and deploy consumers

**Interface:** Deployment service accepts a validated request plus AWS deployment adapters, performs per-project locking, executes static or digest-pinned dynamic deploy, verifies the served build number, rolls back on failure, and returns a terminal status/output URL. Consumer uses bounded independent prefetch and persists/deduplicates outcomes by deployment ID.

- [ ] Add unit tests first for duplicate suppression, project lock scope, stale generation rejection, static/dynamic dispatch, verification failure, rollback, and uncertain recovery.
- [ ] Port and adapt only the existing AWS-pipeline core/adapters required for static S3/CloudFront, dynamic ECR/ECS/ALB, and DynamoDB locks/releases; add tests for every new adapter operation.
- [ ] Add configurable AWS endpoint overrides for emulator mode; production mode uses default temporary credentials and requires explicit non-secret platform configuration.
- [ ] Wire independent deployment consumer and outbox dispatcher; publish `deploying` before work and terminal result only after verified completion.
- [ ] Run `cd worker-server && go test ./internal/awsdeployment ./internal/awsservice/... ./internal/worker ./cmd/worker-server`.

### Task 5: Extend application status lifecycle

**Files:**
- Modify: `server/internal/domain/deployment.go`
- Modify: `server/internal/deployments/usecase/deployment_ucase.go` and status tests
- Modify: `server/internal/deployments/repository/pgsql/pgsql_deployment.go` and tests
- Create: server migration to allow `deploying` and `rolled_back`
- Modify: worker migration/domain/repository for deployment states and artifact metadata

- [ ] Add failing tests for accepted `deploying`/`rolled_back`, legal transitions, immutable terminal states, and stale generations.
- [ ] Implement monotonic transitions in both PostgreSQL status stores and expose `rolled_back` distinctly from success/failure.
- [ ] Run `cd server && go test ./internal/deployments/... ./internal/domain` and `cd worker-server && go test ./internal/deployments/... ./internal/domain`.

### Task 6: Configure emulator, docs, rollout, and full verification

**Files:**
- Modify: `worker-server/docker-compose.yaml`, `.env.example`, README, and `cloudbuild.yaml` as needed
- Modify: root schemas and contract compatibility tests
- Add/modify LocalStack integration tests for S3, ECR, and DynamoDB where available; use fakes for ECS/ALB/CloudFront operations that LocalStack cannot provide.

- [ ] Add isolated LocalStack service/endpoints and dummy test credentials; no real AWS keys or account configuration.
- [ ] Add tests for object round-trip/digest, ECR tag-to-digest, and DynamoDB lock/release when emulator support is available; tests requiring unavailable services must use existing fake ports.
- [ ] Document worker-first rollout, V1/V2 drain, V3 server activation, AWS role policy, service configuration, no-R2-fallback behavior, and that live AWS acceptance is pending.
- [ ] Run `cd worker-server && go test ./...`, `cd server && go test ./...`, `go vet ./...` in each module, and relevant LocalStack integration tests. Record exact skips/failures and inspect `git diff`/`git status` before final report.
