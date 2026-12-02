# Zero-DevOps Architecture

> Zero-DevOps removes the DevOps layer so developers can focus on building products.
> This document captures the **current** implementation and the **planned** target
> architecture, followed by a project completion status snapshot.

The codebase is split into four top-level workspaces:

| Workspace | Purpose |
| --- | --- |
| `client/` | Next.js 15 web UI (landing page + authenticated app shell). |
| `server/` | Go (Echo) API server — auth, GitHub integration, projects, deployments, queueing. |
| `worker-server/` | Go build/deployment worker — consumes build and release queues, publishes static S3 archives or dynamic ECR images, and deploys verified releases. |
| `schemas/` | Shared `deploy.jobs` V1, V2, and V3 JSON Schemas. |

The two Go services use clean-architecture-style package layout (`domain`, `usecase`,
`repository`, `delivery/http`) and share a RabbitMQ build-job bus and a PostgreSQL
database. The client never talks to GitHub, RabbitMQ, or PostgreSQL directly; it only
calls authenticated `server` APIs.

---

## 1. Current Setup

### 1.1 Runtime components

```
Client (Next.js)
   |
   | HTTPS + cookies (access_token / refresh_token)
   v
Server (Go/Echo)
   |-- PostgreSQL   (users, github_installations, projects, deployments, webhook_deliveries, deployment_outbox)
   |-- Redis        (repository-list cache only)
   |-- RabbitMQ     (deploy.jobs / deploy.status command bus)
   |-- GitHub       (OAuth + GitHub App installation + repositories)
   ^
   | deploy.jobs (RabbitMQ)
   |
Worker-server (Go)
   |-- PostgreSQL   (worker-side deployment records)
   |-- RabbitMQ     (deploy.jobs consumer / deploy.status publisher)
   |-- S3 (immutable artifacts and static site files)
   |-- ECR (immutable dynamic images)
   |-- DynamoDB (release snapshots and project locks)
   `-- AWS deployment APIs (CloudFront / ECS / ALB)
```

```mermaid
flowchart LR
    Browser[Client\nNext.js] -->|HTTPS + secure cookies| API[Server\nGo / Echo]
    API --> PG[(PostgreSQL)]
    API --> Redis[(Redis\nrepository cache)]
    API --> GitHub[GitHub\nOAuth + App API]
    API -->|deploy.jobs| MQ[(RabbitMQ)]
    MQ --> Worker[Worker-server\nGo]
    Worker -->|deploy.status| MQ
    Worker --> WorkerPG[(Worker PostgreSQL\nbuild lifecycle + outbox)]
    Worker --> S3[(S3\nartifacts + sites)]
    Worker --> ECR[(ECR\nimmutable images)]
    Worker --> DDB[(DynamoDB\nrelease state + locks)]
```

**Current request flow**

```mermaid
sequenceDiagram
    participant C as Client
    participant S as Server
    participant G as GitHub
    participant P as PostgreSQL
    participant R as Redis
    participant Q as RabbitMQ
    participant W as Worker
    participant A as S3 and ECR
    participant D as Deployment consumer / AWS

    C->>S: OAuth, project, or manual-build request
    S->>G: OAuth, installation, repository, commit APIs
    S->>P: Store user, installation, project, deployment
    S->>R: Read/write repository-list cache
    S->>Q: Outbox dispatcher publishes deploy.jobs V3 (V1/V2 drain compatibility)
    Q->>W: Consume deployment job
    W->>W: Checkout exact SHA and select recipe or Dockerfile
    W->>W: Build exact commit with Buildah
    alt Static recipe
        W->>A: Publish content-addressed S3 archive
    else Server/Dockerfile recipe
        W->>A: Push immutable ECR image; record digest
    end
    W->>P: Persist artifact reference + deployment outbox atomically
    W->>Q: Confirm deploy.requests; ack build job
    Q->>D: Independent deployment consumer
    D->>A: Verify and activate S3/CloudFront or ECS/ALB release
    D->>Q: Publish deploying and terminal deploy.status
    Q-->>S: Apply identity-checked status
    S->>P: Update deployment state
```

### 1.2 Server layout (`server/`)

| Package | Responsibility |
| --- | --- |
| `internal/auth` | GitHub OAuth login/refresh/logout/current-user, JWT session cookies, auth middleware. |
| `internal/integrations/scm` | GitHub App installation lifecycle, installation-token provider, repository listing, webhook parser/delivery. |
| `internal/project` | Selected-project CRUD, branch/command configuration, command scanner/policy. |
| `internal/deployments` | Deployment records, manual/webhook project builds, versioned `deploy.jobs` contract, RabbitMQ queue setup. |
| `internal/queue` | RabbitMQ exchange/queue/DLQ declaration. |
| `internal/domain` | Shared entities, interfaces, error sentinels. |
| `config`, `internal/logger`, `internal/middleware`, `internal/helper` | Config (Viper), structured logging (Zap), CORS/request-ID/request-logger, response envelope helpers. |

Current server HTTP surface:

- Auth (cookie-based, GitHub OAuth only)
  - `GET /auth/github/login` — start OAuth, set state cookie, redirect to GitHub.
  - `GET /auth/github/login/callback` — exchange code, issue `access_token`/`refresh_token` cookies.
  - `POST /auth/refresh` — rotate session tokens.
  - `POST /auth/logout` — clear session + cookies.
  - `GET /auth/user/me` — current user.
- GitHub integration
  - `POST /integration/scm/github/install` — install GitHub App from OAuth code (legacy path).
  - `GET /integration/scm/github/` — stored installation (legacy path).
  - `DELETE /integration/scm/github/delete` — disconnect installation (legacy path).
  - `GET /integrations/github/installation` — installation/status (new path).
  - `GET /integrations/github/repositories` — paginated repository picker (Redis-cached).
- Projects
  - `GET /projects`, `POST /projects`
  - `GET /projects/:id`, `PATCH /projects/:id`, `DELETE /projects/:id`
- Builds
  - `POST /projects/:id/builds` — manual build (immutable SHA + idempotency key).
  - `GET /projects/:id/builds` — build history for a project.
  - `GET /builds/:id` — build detail.
  - ~~`POST /deploy`~~ — Removed (2026-09-06): route, handler, DTO, usecase path,
    and repository stores were deleted; all builds flow through
    `POST /projects/:id/builds` or the webhook.
- Webhooks
  - `POST /webhooks/github` — public (HMAC-verified) GitHub App event ingress;
    push events create builds transactionally via the outbox.

### 1.3 Worker layout (`worker-server/`)

| Package | Responsibility |
| --- | --- |
| `internal/worker` | Independent RabbitMQ build and deployment consumers. |
| `internal/deployments` | Exact-SHA checkout, recipe and Dockerfile selection, Buildah build/export. |
| `internal/artifacts` | Content-addressed static S3 archives and immutable ECR image publishing. |
| `internal/awsdeployment` | Deployment coordinator, DynamoDB locks/releases, AWS adapters and rollback. |
| `internal/deploymentqueue` | Strict versioned build-to-deployment request contract. |
| `internal/queue` | Build, deployment-request, and confirmed status publishing. |
| `internal/deployments/contract` | V1/V2/V3 `deploy.jobs` validation and AMQP envelope checks. |
| `templates/` | Dockerfile templates for detected frameworks. |

The worker consumes `deploy.jobs` with manual ack and prefetch 1, validates the
contract, publishes `building`, and checks out the exact `commit_sha`. It publishes
static sites as content-addressed S3 archives and server/Dockerfile builds as
immutable ECR images. PostgreSQL atomically stores the artifact reference and
`deploy.requests` outbox before the build delivery is acked. An independent consumer
serializes each project, deploys via S3/CloudFront or ECS/ALB, verifies the served
version, handles rollback, and reports `success`, `failed`, `canceled`, or
`rolled_back`. See the [AWS deployment guide](../worker-server/docs/aws-deployment.md).

### 1.4 Data model (server PostgreSQL)

- `users` — OAuth user identity, refresh token.
- `github_installations` — installation ID, account, `status` (`active`/`suspended`/`uninstalled`), unique per `user_id` and per `installation_id`.
- `projects` — selected/configured repository, branch, webhook flag, build configuration, scanner result, generation counter.
- `deployments` — build runs linked to project/installation, with SHA, ref, trigger, configuration snapshot, and idempotency key.
- `webhook_deliveries` — GitHub delivery ID dedup/audit.
- `deployment_outbox` — durable outbox for build jobs (claimed/published with RabbitMQ publisher confirms by the running dispatcher; status `pending`/`sent`/`dead`).

### 1.5 Shared contract

The shared schemas are [V1](../schemas/deploy-jobs-v1.schema.json),
[V2](../schemas/deploy-jobs-v2.schema.json), and [V3](../schemas/deploy-jobs-v3.schema.json).
V3 adds the transactional build number and permanent lowercase project key. V1/V2
remain decodable only for the documented drain rollout. The separate strict
`deploy.requests` contract carries immutable S3 artifact keys or ECR image digests.

---

## 2. Remaining Target Setup

The queue-driven build and AWS deployment pipeline is implemented in worker-server.
Remaining target work is production infrastructure/IAM provisioning and stronger
per-job build isolation; neither is applied by this repository.

### 2.1 Target runtime

```
GitHub App webhook
   -> server POST /webhooks/github (HMAC-verified, unauthenticated except signature)
   -> delivery dedup + ownership/ref validation
   -> transactional outbox (PostgreSQL)
   -> RabbitMQ deploy.jobs (publisher confirms)
   -> worker claims job
   -> checkout exact commit SHA
   -> resolve explicit command or scanner fallback
   -> Buildah build + validated static export or dynamic image
   -> immutable S3 archive or ECR digest
   -> PostgreSQL artifact/deployment-request outbox
   -> separate verified AWS deployment stage
   -> durable deploy.status update
```

```mermaid
flowchart LR
    GH[GitHub App\nwebhook] -->|POST /webhooks/github| Ingress[Webhook ingress\nraw body + HMAC validation]
    Ingress --> Dedup[Delivery deduplication\nX-GitHub-Delivery]
    Dedup --> State[PostgreSQL transaction\nlifecycle + project + deployment]
    State --> Outbox[Deployment outbox]
    Outbox -->|publisher confirms| MQ[(RabbitMQ\ndeploy.jobs)]
    MQ --> Claim[Isolated build worker\nmanual ack + bounded concurrency]
    Claim --> Checkout[Checkout exact\ncommit SHA]
    Checkout --> Config[Approved config\nor scanner fallback]
    Config --> Build[Buildah executor\nrootless + resource limits]
    Build --> Result[Image digest +\nbounded build logs]
    Result --> Status[Durable deploy.status\nstate transition]
    Status --> State
    Result --> S3[(S3 immutable static artifacts)]
    Result --> ECR[(ECR immutable dynamic images)]
    Result --> Handoff[Deployment outbox + RabbitMQ request]
    Handoff --> Release[CloudFront or ECS/ALB release\nwith health/version verification]
    Client[Client UI] -->|authenticated API| State
    Client -->|poll/reconnect| Status
    Redis[(Redis cache)] -. repository pages .-> Ingress
```

**Planned end-to-end flow**

```mermaid
sequenceDiagram
    participant G as GitHub
    participant S as Server
    participant P as PostgreSQL
    participant R as Redis
    participant O as Outbox dispatcher
    participant Q as RabbitMQ
    participant W as Build worker
    participant I as S3/ECR artifact stores
    participant D as Deployment consumer / AWS
    participant C as Client

    G->>S: Signed push/install webhook
    S->>S: Limit body, verify HMAC, validate event
    S->>P: Deduplicate delivery and validate installation/project
    S->>P: Create immutable deployment + outbox row
    S-->>G: Return 2xx after durable acceptance
    O->>P: Claim pending outbox row
    O->>Q: Publish persistent versioned build request with confirm
    Q->>W: Deliver job
    W->>W: Validate contract and checkout exact after SHA
    W->>W: Build exact SHA with Buildah
    W->>I: Publish immutable S3 archive or ECR image digest
    W->>P: Persist artifact reference and deployment outbox
    W->>Q: Confirm deploy.requests; ack build job
    Q->>D: Deliver release request
    D->>D: Lock project, deploy, verify, or rollback
    D->>Q: Publish deploying and terminal status
    C->>S: Poll authorized build endpoint
    S-->>C: Current durable build state
```

### 2.2 Planned boundaries

1. **Webhook ingress** — public `POST /webhooks/github`, HMAC `X-Hub-Signature-256`,
   `X-GitHub-Delivery` dedup, event allowlist (`push`, `installation`,
   `installation_repositories`), strict body size limit, no synchronous build.
2. **Lifecycle sync** — `installation.suspend` → `suspended`, `unsuspend` → `active`,
   `deleted` → `uninstalled`; preserve history and block new builds while inactive.
3. **Repository inventory** — GitHub API is the source of inventory; Redis caches
   picker pages (5–15 min TTL, invalidated by webhooks); PostgreSQL persists only
   *selected* projects.
4. **Reliable delivery** — outbox dispatcher with publisher confirms, idempotent
   status transitions, retry/backoff, DLQ.
5. **Immutable builds** — every build keyed by `(repository, ref, commit_sha,
   configuration_version, trigger)`; worker never builds the moving branch tip.
6. **Build executor** — Buildah behind a `BuildExecutor` interface, rootless, with
   per-job timeouts, CPU/memory/PID/disk limits, workspace isolation, and cleanup.
7. **Artifact and deployment adapters** — immutable S3 static archives, ECR image digests, and a separate verified deployment stage are implemented; production resources and IAM remain operator-provisioned.
8. **Client UI** — authenticated app shell, connection screen, cached repository
   picker, project form, manual-build form, build-detail/status views (polling first,
   SSE/WebSocket later).

### 2.3 Planned migrations / contracts

- Forward-only Goose migrations:
  - `20260518150322` / `20260518150656` — `users`, `github_providers`.
  - `20260703000001` — legacy `deployments` table.
  - `20260812000001` — unique installation constraints + `projects`.
  - `20260812000002` — deployment history/outbox + `webhook_deliveries`.
  - `20260812000003` — dead-letter outbox state.
  - `20260906000001` — per-project build numbers (`deployments.build_number`,
    `projects.next_build_number`, backfill, partial unique index). Written; runtime
    validation against live PostgreSQL still pending.
- V2 already ships alongside immutable V1 for [explicit Dockerfile selection](worker-http-loop/dockerfile-opt-in.md).

---

## 3. Implementation and remaining gaps

### Done — server

- **Auth**: GitHub OAuth login/callback/refresh/logout/current-user, JWT session cookies, auth middleware with public-path skipping (`/auth/github/login`, `/auth/github/login/callback`, `/auth/refresh`, `/webhooks/github`).
- **GitHub installation**: install/get/delete + status tracking (`active`/`suspended`/`uninstalled`) + `GET /integrations/github/installation` global gate.
- **Repository picker**: paginated, Redis-cached (fail-open), single-flight, installation-scoped.
- **Projects**: full CRUD with branch config, webhook flag, command scanning/policy, `configuration_version` bump on update.
- **Manual builds**: `POST /projects/:id/builds` resolves ref → immutable SHA, snapshots config, writes deployment + outbox event in one transaction (`StoreProjectBuildWithOutbox`); idempotency-key dedup.
- **Webhook builds**: `POST /webhooks/github` fully wired — HMAC verification, delivery dedup via `webhook_deliveries` unique index, installation/project eligibility gates, exact `ref == configured_branch` match, `after`-SHA builds including force pushes. `StoreWebhookBuildWithOutbox` advances `desired_revision_generation`, consumes a build number, inserts the deployment, and writes the outbox event in one transaction; redelivery rolls the whole transaction back (generation over-increment bug fixed 2026-09-06).
- **Outbox dispatcher**: the only `deploy.jobs` producer. Poll/claim batches, RabbitMQ publisher confirms, periodic reconciliation of stuck rows, dead-letter outbox state, graceful shutdown on signal; server keeps accepting builds if the broker is down (rows accumulate durably). Tunable via `OUTBOX_POLL_INTERVAL_MS` / `OUTBOX_BATCH_SIZE`.
- **Durable status consumer**: `deploy.status` consumer with manual ack, `ApplyStatusUpdate` atomic state transitions (legal-transition validation, `ErrNotFound`/illegal-transition → DLQ), generation-aware currentness (`IsCurrentGeneration`), duplicate delivery converges.
- **Per-project build numbers** (2026-09-06): `deployments.build_number` + `projects.next_build_number`, assigned in-transaction (race-free, rolled back on failure), shared sequence for manual + webhook builds, partial unique index safety net; exposed in all build responses (`build_number`).
- **V1/V2/V3 contracts**: shared JSON schemas and conformance tests; V3 is emitted by the server after legacy queue drain.
- **Dead code removal** (2026-09-06): legacy `POST /deploy` path, `CreateDeployment`, `Store`/`StoreProjectBuild` (non-outbox variants), `githubRepoResponse` — the two outbox-backed store functions are the only write paths.
- **CI**: path-filtered `server`/`worker`/`client` jobs (lint, vet, schema conformance, test, build).

### Done — worker

- Validates V1/V2/V3 job bodies and envelopes, preserves the version on retries, and dead-letters invalid jobs.
- Checks out the exact `commit_sha`, builds with Buildah, and routes static sites to S3 or server/Dockerfile images to ECR.
- Atomically persists deployment requests before acknowledging builds; deploys and verifies static CloudFront or dynamic ECS/ALB releases with durable state, locks, rollback, and lifecycle statuses.

### In progress / known gaps

- **Worker `Insert` resets terminal deployments**: `ON CONFLICT (id) DO UPDATE SET status='pending'` — a redelivered job resurrects a finished build and rebuilds it.
- **Worker retry policy**: failure path re-publishes a new job copy and acks the original — a crash between the two yields duplicate concurrent builds. Needs single requeue/DLQ semantics.
- **Build command propagation**: `working_dir` selects the app, but the worker does not run the job's approved executable/args as custom build commands.
- **Builder isolation**: Buildah is not a sandbox for hostile inputs. See the [planned isolation boundary](buildah-webhook-worker-architecture.md#buildah-in-worker-server).
- **Production AWS acceptance pending**: this branch configures AWS adapters but does not provision account resources or IAM. LocalStack integration covers S3/DynamoDB only; ECR, CloudFront, ALB, and ECS use fakes because LocalStack Community does not implement them.
- **Worker migrations/outbox**: the additive worker migration and byte-exact durable outbox were exercised against PostgreSQL 16; server build/status suites use the repository's existing tests.
- **Real RabbitMQ failure-recovery tests pending**: commit-then-publish-failure, crash-before-ack, confirm/return/NACK, duplicate status delivery, and poison-to-DLQ still need a live broker integration suite.
- **Client UI (Task 3)**: landing page, app shell, auth guard/session exist; repository picker, project form, manual-build form, and build views are not yet built. API surface above is complete and contract-stable enough to build against.
- **Legacy remnants**: legacy `/integration/scm/github/...` routes coexist with `/integrations/...`; refresh tokens stored raw (hash before production); `StoreInstallation` is a plain insert (reinstall should upsert); webhook delivery-row insert is a separate statement from the build transaction (acceptable; unique index guarantees at-most-one build).

### Rollout checklist (Task 7, not started)

- Migration-before-code ordering for every release (new binary requires `20260906000001` applied first — all deployment queries now reference `build_number`/`next_build_number`).
- Client origin/CORS/CSRF policy, DTO-compatible release order, GitHub App webhook configuration after staging tests.
- Full user-flow exercise and production observation (queue depth, outbox lag, DLQ counts).
