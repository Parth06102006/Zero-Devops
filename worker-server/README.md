# Zero DevOps Worker Server

Go build worker that consumes V1 and V2 `deploy.jobs` from RabbitMQ, checks out an exact commit SHA, builds images with Buildah, and publishes status updates. Static and explicitly selected Dockerfile builds upload an image archive to Cloudflare R2; generated dynamic builds have no image publication yet.

It does not expose an HTTP API. Jobs are produced only by the outbox dispatcher in `server/`. Shared schemas: [V1](../schemas/deploy-jobs-v1.schema.json) and [V2](../schemas/deploy-jobs-v2.schema.json). System overview: [`docs/architecture.md`](../docs/architecture.md). Target Buildah design notes: [`docs/buildah-webhook-worker-architecture.md`](../docs/buildah-webhook-worker-architecture.md).

## Architecture

| Package | Responsibility |
| --- | --- |
| `internal/worker` | RabbitMQ consumer loop (manual ack, prefetch 1), retry / DLQ policy |
| `internal/deployments` | Clone exact SHA, framework/package-manager detection, Dockerfile templating, Buildah build + archive export |
| `internal/deployments/contract` | V1/V2 `deploy.jobs` Go types and validation |
| `internal/queue` | Queue setup, job / status publishing |
| `internal/upload` | Image-tar upload to Cloudflare R2 (S3-compatible) |
| `internal/domain` | Shared entities and interfaces |
| `templates/` | Dockerfile templates for detected frameworks |
| `migrations/` | Worker-side `deployments` table (Goose) |

```mermaid
flowchart LR
    MQ[(RabbitMQ\ndeploy.jobs)] --> Worker[worker-server]
    Worker --> PG[(Worker PostgreSQL)]
    Worker --> Builder[Buildah build]
    Worker --> R2[(Cloudflare R2)]
    Worker -->|deploy.status| MQ
```

## Current job flow

1. Consume `deploy.jobs` with **manual ack** and **QoS prefetch 1**.
2. Decode and validate the versioned body and AMQP envelope (`content_type`, `message_id`/`event_id`, `correlation_id`, `x-contract-version`). Invalid messages are **nacked without requeue** → `deploy.jobs.dlq`. Legacy/shallow job shapes are never reinterpreted.
3. Insert/reset the worker’s own `deployments` row; publish `building` on `deploy.status`.
4. Shallow-fetch and check out the exact `commit_sha` (never the moving branch tip).
5. Resolve the exact app directory. By default, detect the framework and package manager and use a template, with a bare Dockerfile as a fallback. An [explicit Dockerfile selection](../docs/worker-http-loop/dockerfile-opt-in.md) instead requires a tracked regular `Dockerfile` at that app root, with no template fallback.
6. `buildah bud` → `buildah push docker-archive:...` to a local tar. Static and explicitly selected Dockerfile builds upload the tar; generated dynamic builds use the finalization stub.
7. Update worker DB; publish `success` on completed builds or `canceled` after retry exhaustion. Local attempt failures remain eligible for retry.
8. Ack on success; on failure, re-publish the same job version and configuration with incremented `retry_count`, or mark canceled and dead-letter the job when `MAX_RETRIES_COUNT` is exceeded.

> Image creation, an R2 upload, and worker `success` do not establish that the app is deployed or serving traffic.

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

- The body version is authoritative: `1` or `2`. V2 requires a `dockerfile` boolean; `true` selects the explicit Dockerfile path. The server emits V1 when opt-in is false or omitted.
- Fail closed: malformed JSON, unsupported version, schema failure, or envelope mismatch → DLQ.
- Retries preserve the version and build configuration and increment `retry_count`. Upgrade workers before enabling V2 producers.
- See the [Dockerfile opt-in guide](../docs/worker-http-loop/dockerfile-opt-in.md) for versioning and rollout policy.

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
These changes do not implement image publication, application routing, or
external health checks. A build or local HTTP smoke pass is not a deployment.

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

Copy `.env.example` → `.env` in `worker-server/`.

```env
DATABASE_HOST=localhost
DATABASE_PORT=5432
DATABASE_USER=
DATABASE_PASS=
DATABASE_NAME=
RABBITMQ_CONNECTION_STRING=amqp://guest:guest@localhost:5672/
CLOUDFLARE_BUCKET_NAME=
CLOUDFLARE_ACCOUNT_ID=
CLOUDFLARE_ACCESS_KEY_ID=
CLOUDFLARE_ACCESS_KEY_SECRET=
# Optional: public URL base for uploaded artifacts
# CLOUDFLARE_PUBLIC_BASE_URL=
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

Docker Compose services: `postgres` (worker DB) and `rabbitmq` (shared container name `zero_devops_rabbitmq` with the API server when both compose files are used carefully) — see `docker-compose.yaml`.

Binary output: `./tmp/worker-engine` (from `make build`).

Focused tests (examples):

```bash
go test ./internal/worker/... -v
go test ./internal/deployments/... -v
go test ./internal/deployments/contract/... -v
```

## Known gaps

Aligned with [`docs/architecture.md`](../docs/architecture.md) §3:

- **Publication is incomplete** — the upload paths store a container-image archive rather than publishing an app; generated dynamic finalization marks success without a registry, runner, or runtime health check.
- **`Insert` resets terminal rows** — `ON CONFLICT … status='pending'` can resurrect finished builds on redelivery.
- **Retry path** re-publishes then acks; a crash between those steps can duplicate concurrent builds.
- **V1 command propagation** — the approved executable/args are not applied. Working directory selects the app; repository-native target options are documented above.
- **Production build limits** — Buildah has a build timeout, but per-job CPU/memory/network isolation is not implemented by these fixes. The campaign applies limits through its separate test containers.
- **No OCI registry** — tar on R2 only; no digest reported on status.

Further isolation and registry publication work is sketched in [`docs/buildah-webhook-worker-architecture.md`](../docs/buildah-webhook-worker-architecture.md).
