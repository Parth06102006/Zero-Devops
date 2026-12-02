# Zero DevOps Worker Server

Go build-and-deploy worker that consumes versioned `deploy.jobs` from RabbitMQ, builds exact commits with Buildah, publishes immutable static archives to S3 or dynamic images to ECR, then deploys through a separate RabbitMQ stage. The deployment lifecycle persists in the worker database/DynamoDB and reports `deploying` plus a terminal status to the server control plane.

It does not expose an HTTP API. Jobs are produced only by the outbox dispatcher in `server/`. Shared schemas: [V1](../schemas/deploy-jobs-v1.schema.json), [V2](../schemas/deploy-jobs-v2.schema.json), and [V3](../schemas/deploy-jobs-v3.schema.json). System overview: [`docs/architecture.md`](../docs/architecture.md). Target Buildah design notes: [`docs/buildah-webhook-worker-architecture.md`](../docs/buildah-webhook-worker-architecture.md).

## Architecture

| Package | Responsibility |
| --- | --- |
| `internal/worker` | RabbitMQ consumer loop (manual ack, prefetch 1), retry / DLQ policy |
| `internal/deployments` | Clone exact SHA, framework/package-manager detection, Dockerfile templating, Buildah build + archive export |
| `internal/deployments/contract` | V1/V2/V3 build-job contracts and validation |
| `internal/artifacts` | Content-addressed S3 archives and immutable ECR image publication |
| `internal/awsdeployment` | Persisted deployment coordinator, release locking, and static/dynamic AWS deployers |
| `internal/deploymentqueue` | Versioned build-to-deployment request contract |
| `internal/queue` | Build/deploy/status queues and publisher confirms |
| `internal/domain` | Build/deployment entities and repository/publisher interfaces |
| `templates/` | Dockerfile templates for detected frameworks |
| `migrations/` | Worker-side deployment lifecycle and durable outbox (Goose) |

```mermaid
flowchart LR
    MQ[(RabbitMQ\ndeploy.jobs)] --> Worker[worker-server]
    Worker --> PG[(Worker PostgreSQL)]
    Worker --> Builder[Buildah build]
    Worker --> S3[(S3 artifact/site buckets)]
    Worker --> ECR[(ECR immutable images)]
    Worker -->|deploy.requests| Deploy[Deployment consumer]
    Deploy --> AWS[AWS static / ECS deployment]
    Deploy -->|deploy.status| MQ
    Worker -->|deploy.status| MQ
```

## Current job flow

1. Consume `deploy.jobs` with **manual ack** and **QoS prefetch 1**; V1/V2 remain accepted for draining, while the server emits V3 metadata.
2. Decode and validate the versioned body and AMQP envelope (`content_type`, `message_id`/`event_id`, `correlation_id`, `x-contract-version`). Invalid messages are **nacked without requeue** → `deploy.jobs.dlq`. Legacy/shallow job shapes are never reinterpreted.
3. Insert/reset the worker’s own `deployments` row; publish `building` on `deploy.status`.
4. Shallow-fetch and check out the exact `commit_sha` (never the moving branch tip).
5. Resolve the exact app directory. By default, detect the framework and package manager and use a template, with a bare Dockerfile as a fallback. An [explicit Dockerfile selection](../docs/worker-http-loop/dockerfile-opt-in.md) instead requires a tracked regular `Dockerfile` at that app root, with no template fallback.
6. Static recipes export validated site files and upload an immutable, content-addressed archive to S3. Server recipes and explicit Dockerfile builds publish an image to ECR under an immutable deployment tag and record its digest.
7. In one PostgreSQL transaction, persist the build artifact reference and deployment request in an outbox. A confirm-aware dispatcher publishes `deploy.requests`; the build delivery is acknowledged only after this durable handoff.
8. A separate consumer reports confirmed `deploying`, serializes per-project changes, verifies/releases static S3+CloudFront or dynamic ECS+ALB, and reports `success`, `failed`, `rolled_back`, or `canceled`. Re-deliveries are deduplicated from persisted release state.

> `success` is reported only after deployment verification. A build handoff is not deployment success; HTTP health/version checks and persisted release state determine the terminal outcome.

### Supported templates

| Template | Typical detection |
| --- | --- |
| `Dockerfile.nextjs.tmpl` | Next.js |
| `Dockerfile.vite.tmpl` | Vite |
| `Dockerfile.react.tmpl` | Create React App / React |
| `Dockerfile.astro.tmpl` | Astro |
| `Dockerfile.node.tmpl` | Generic Node |
| `Dockerfile.go.tmpl` | Go |
| `Dockerfile.python.tmpl` | Python |

## Message contract (consumer rules)

- The body version is authoritative: legacy V1/V2 remain accepted during queue drain; V3 adds a required positive build number and permanent lowercase AWS project key. V2/V3 explicit Dockerfile builds require a runnable container and route to ECR/ECS.
- Fail closed: malformed JSON, unsupported version, schema failure, or envelope mismatch → DLQ.
- Build retries preserve the job version and configuration while incrementing `retry_count`. Before enabling V3 producers, drain all legacy jobs; do not infer missing release metadata.
- The deployment request is a separate strict versioned contract; build completion and deployment completion are separate lifecycle stages.

Example body (abbreviated):

```json
{
  "version": 1,
  "event_id": "9c5b94b3-1f1c-4f3f-9c8e-0a1b2c3d4e5f",
  "deployment_id": "dep-01J5XYZABC123",
  "project_id": "proj-01J5XYZABC123",
  "installation_id": 12345678,
  "repository_id": 987654321,
  "clone_url": "https://github.com/acme/web.git",
  "commit_sha": "0123456789abcdef0123456789abcdef01234567",
  "requested_ref": "refs/heads/main",
  "trigger": "webhook_push",
  "generation": 7,
  "retry_count": 0,
  "correlation_id": "req-9c5b94b3-1f1c",
  "configuration": {
    "executable": "npm",
    "args": ["run", "build"],
    "working_dir": ".",
    "scanner_policy_version": "v1"
  }
}
```

## Configuration

### Build dependency policy and native targets

Application builds use Buildah. Generated templates use fully qualified image
references. Go builder versions come from the greater of the `go` and released
`toolchain` versions in the application's `go.mod`; `GOTOOLCHAIN=local` prevents
an implicit toolchain download. Node templates default to Node 24 and select a compatible 20/22/24 image
family from `engines.node`, with numeric `.node-version` / `.nvmrc` overrides.
The actual pulled Node version is checked before dependency installation when
an engine range is present; narrow ranges may need an exact numeric pin.
Other language templates retain their existing version policy. Image tags are
not immutable digests.

Supported JavaScript lockfiles keep frozen installs, including npm shrinkwrap.
The queued `working_dir` is the app to build: `.` means the repository root,
not a request to search for a different app. For nested Node apps the worker
installs from the nearest workspace declaring that app; an app with its own
lockfile stays independent. A pnpm/Turbo workspace builds the selected target
and its declared prerequisites from the workspace root.

Without an applicable lockfile, the worker uses the manifest's `packageManager`
(or npm by default), logs a reproducibility warning and keeps install scripts
disabled. The npm fallback uses `npm install --ignore-scripts --package-lock=false`.
A broken or conflicting lock is an error, not permission to resolve afresh.

For native targets, put `zero-devops.build.json` in the selected app directory:

```json
{
  "build_context": ".",
  "go_package": "./cmd/server"
}
```

`build_context` is relative to the cloned repository root, while `go_package`
is relative to the app directory. Go defaults to the app context and package
`.`. One explicit local package is supported; wildcard targets are rejected.
Use a larger context for repository-local Go replacements or a Go workspace.

Rust defaults to the repository context, preserving workspace manifests and
sibling path dependencies. It builds the selected manifest's package and one
binary, using `--locked` when its workspace/app lockfile exists. For multiple
binaries or a virtual workspace, select targets explicitly:

```json
{
  "cargo_package": "web-server",
  "cargo_binary": "web-server"
}
```

`default-run` or a single discovered binary can supply the binary selection.
The template copies that exact binary rather than searching for an arbitrary
executable. Paths and symlinks must remain within the checkout; Cargo path
dependencies must fit inside the chosen context. Native options are repository
data, not shell commands. Queue command propagation remains a separate concern.
AWS deployment requires pre-provisioned account resources and per-project CloudFront bindings. Emulator mode supports adapter/unit testing and LocalStack S3/DynamoDB scaffolding; LocalStack does not emulate the complete CloudFront/ALB/ECS release path.

Framework selection checks owning frameworks before their supporting libraries:
Astro plus Svelte is Astro; plain Svelte configuration does not imply SvelteKit;
Laravel's Composer dependency selects a PHP application with a Vite asset build.
Conflicting owning frameworks require an explicit selection. SvelteKit requires
a literal supported Node/static adapter indication or an explicit recipe choice.
Configuration is inspected as data, never evaluated on the host. VitePress's
literal build-script root determines its `.vitepress/dist` output. Static recipes
validate the selected `index.html`; Node SvelteKit validates `build/index.js`.
Next's optional `public/` directory is normalized in the builder image.

Additional fields in the same app-local `zero-devops.build.json` provide explicit
recipe and runtime choices (use only fields applicable to the selected recipe):

```json
{
  "framework": "vite",
  "output_dir": "website/dist"
}
```

```json
{
  "runtime_assets": ["static", "resources/banner.txt"],
  "runtime_workdir": ".",
  "runtime_command": ["node", "dist/main.js"]
}
```

Output directories apply to static recipes. Runtime commands are exec argument
arrays; no implicit shell is added. Runtime assets are existing app-relative
source paths copied to the same paths under `/app`; workdir is relative to `/app`.
Paths must remain inside the selected app, including symlink targets. Asset
packaging requires a generated multistage recipe; explicit Dockerfiles own their
packaging. Rust includes an existing conventional `static/` directory by default;
`runtime_assets: []` disables that convention. Compiled Nest applications start
with Node directly, using validated literal compiler/entry settings and a build
artifact check. Dynamic or unsupported configuration needs an explicit command.
The Laravel recipe retains the existing PHP CLI server policy for local runtime
verification; production PHP serving infrastructure is not provisioned here.

Git fetch and checkout have separate deadlines: fetch defaults to 180 seconds
per attempt (at most two attempts), checkout to 120 seconds. Operators may set
`GIT_FETCH_TIMEOUT_SECONDS` and `GIT_CHECKOUT_TIMEOUT_SECONDS` to 1–300. Only
recognized transient fetch errors retry, with bounded backoff. Permanent
authentication/ref errors fail immediately. Fetches remain shallow and pinned
to the requested SHA; checkout verifies `HEAD` exactly and never substitutes a
moving branch. Logs include phase timings without credentials.

Copy `.env.example` → `.env` in `worker-server/`. The complete AWS configuration is in that file; its LocalStack values use dummy credentials and do not run the full CloudFront/ALB/ECS release path. Production setup: [AWS deployment guide](docs/aws-deployment.md).

```env
DATABASE_HOST=localhost
DATABASE_PORT=5432
DATABASE_USER=
DATABASE_PASS=
DATABASE_NAME=
RABBITMQ_CONNECTION_STRING=amqp://guest:guest@localhost:5672/
AWS_REGION=us-east-1
AWS_ENDPOINT_URL=http://localstack:4566
AWS_ACCESS_KEY_ID=test
AWS_SECRET_ACCESS_KEY=test
AWS_ACCOUNT_ID=000000000000
AWS_ARTIFACT_BUCKET=zero-devops-artifacts
AWS_SITE_BUCKET=zero-devops-sites
AWS_DYNAMODB_TABLE=zero-devops-releases
# Production deployments additionally need ECR, ALB/ECS values and CloudFront bindings.
APP_ENV=development
# Optional; defaults to 3 when unset / 0
# MAX_RETRIES_COUNT=3
```

The worker needs Buildah with usable container storage and the isolation privileges required by its runtime environment.

## Local development

Run commands from `worker-server/`.

```bash
# Tooling + Postgres / RabbitMQ
make install-deps
make dev-env

# Apply worker migrations
make migrate-up

# Hot reload (Air) or direct binary
make up
# or
make build && make dev-run

# Tests / lint
make tests
make lint
```

Docker Compose services: `postgres` (worker DB) and `rabbitmq` (shared container name `zero_devops_rabbitmq` with the API server when both compose files are used carefully). An optional `localstack` profile seeds S3 buckets and a DynamoDB table for adapter tests: `docker compose --profile aws-emulator up localstack`.

Binary output: `./tmp/worker-engine` (from `make build`).

Focused tests (examples):

```bash
go test ./internal/worker/... -v
go test ./internal/deployments/... -v
go test ./internal/deployments/contract/... -v
```

## Known gaps

Current implementation limits:

- **CloudFront, ALB, and ECS resources are not provisioned by this worker**; operations fail closed unless explicit trusted account resources and project bindings are configured.
- **LocalStack is partial**: this Compose profile seeds S3 and DynamoDB for adapter/integration checks, but does not establish real CloudFront/ALB/ECS acceptance.
- **Build isolation limits remain**: Buildah has a build timeout, but per-job CPU/memory/network isolation is not implemented here.
- **Legacy V1/V2 compatibility is temporary**: stop legacy producers and drain their queues before rolling out V3 project metadata.
