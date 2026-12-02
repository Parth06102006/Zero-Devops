# AWS deployment inside worker-server

**Status:** Proposed design; not approved for implementation yet  
**Date:** 2026-12-02  
**Scope:** Integrate the useful deployment behavior prototyped in `aws-pipeline` into the existing `worker-server` service, using a separate deployment stage/queue in the same service.

## Intent

`worker-server` should remain the build service and become the deployment service for every supported application. It should build an application, publish the correct immutable artifact to AWS, and deploy that artifact without sending image archives to Cloudflare R2 or calling a separate AWS-pipeline URL. Build and deployment work should be separate stages so a long deployment does not occupy the build consumer.

The `aws-pipeline` directory is a prototype/reference, not a required runtime boundary. Reuse its validated deployment behavior and safety checks in the `worker-server` Go module; do not run a second deployer API or introduce a second service just because the prototype has its own directory.

## Current state found in the repository

- `worker-server` consumes versioned `deploy.jobs` V1/V2 messages from RabbitMQ, builds with Buildah, stores build state in PostgreSQL, and publishes status on `deploy.status`.
- Static output and explicit Dockerfile output are currently exported as **container image tar archives** and uploaded to Cloudflare R2. Generated dynamic output currently marks success without publishing an image.
- The server's build request carries `project_id` but not the human build number or an AWS deployment namespace. The server database has per-project `build_number` and revision `generation`; those are not currently in the queue contract.
- `aws-pipeline` currently exposes an authenticated HTTP API. Its AWS deployer expects either a static artifact key in S3 or an immutable ECR image digest. Static deployment validates a retained archive containing root `index.html` and `version.json`; dynamic deployment verifies and deploys the supplied ECR digest. It uses DynamoDB for release state and non-expiring project locks.
- The AWS Terraform is unapplied. The local AWS-pipeline checkout also has uncommitted edits; this design does not modify or discard them.

## Goals

1. Support both static sites and runnable container applications.
2. Let the current build worker continue processing builds while deployments are in progress.
3. Use a RabbitMQ handoff, not a deployer HTTP URL.
4. Keep deployment code in `worker-server` as internal packages and preserve the existing service boundary.
5. Use immutable artifact references, validated inputs, per-project locking, health/version checks, rollback, and idempotent retries.
6. Report `success` only after the app is verified live; report failure/rollback distinctly to the existing application.
7. Use workload identity/role credentials, not AWS access keys committed or persisted in `.env`.

## Non-goals

- Applying Terraform, creating AWS resources, deploying to a live account, or testing with AWS credentials.
- Replacing the existing application API, RabbitMQ, or worker PostgreSQL.
- Adding a public deployment API or requiring a deployer URL.
- Custom domains, TLS/domain provisioning, production acceptance, or changing the user-facing project model beyond the metadata needed to deploy.
- Keeping Cloudflare R2 as a fallback after the AWS path is accepted.

## Proposed architecture

```text
Application API / existing PostgreSQL
        |
        | deploy.jobs (existing, versioned build request)
        v
worker-server: build consumer
  - checkout exact commit
  - build and classify output
  - publish static archive to S3 OR container image to ECR
  - persist deployment request in worker outbox
        |
        | deployment.requests (new durable RabbitMQ queue)
        v
worker-server: deployment consumer (same executable/service)
  - validate request and deduplicate by deployment_id
  - acquire per-project deployment lock
  - deploy via AWS adapters
  - verify served version; roll back on failure
  - persist terminal result
        |
        | deploy.status (existing result/status queue)
        v
Application API updates its existing PostgreSQL build record
```

This is a **two-stage worker in one service**. It is not a second deployer service or API. The queues decouple build time from deployment time; their durable messages contain references and metadata, never source credentials or artifact bytes.

### Build stage

- Preserve the existing exact-SHA checkout, build recipes, validation, and build limits.
- Preserve the existing static-builder vs. container-build distinction, but stop treating an explicit Dockerfile as a static-site artifact. Static builders produce a validated site output directory; any explicit Dockerfile build is a dynamic container build.
- For static-builder output, archive only the validated site directory, add generated `version.json` using the server-assigned build number, compute SHA-256 over the final archive bytes, and upload under `artifacts/<aws-project>/sha256-<digest>.tar.gz`. Never upload a container image tar as a static-site artifact.
- For Dockerfile builds and other supported dynamic builds, push the Buildah image to the project's ECR repository using an immutable per-deployment tag, resolve the registry's content digest, and pass the digest (not the tag) to deployment. Dockerfiles must produce runnable containers; Dockerfiles used only to generate static files are outside the first version and should use a supported static builder instead.
- Persist the artifact key or image digest and a deployment-request outbox row in one PostgreSQL transaction before acknowledging the original build delivery. The existing build retry/DLQ policy remains for failures before this durable handoff.

### Deployment stage and status

- Declare a durable `deployment.requests` queue and its dead-letter queue. The message contract is strict, versioned JSON and carries `deployment_id`, stable AWS project key (the lowercase permanent project ID), build number/version, revision generation, type, and exactly one immutable artifact reference (`artifact_key` for static or `image_digest` for dynamic). It carries no credentials, clone URL, or local file path.
- An outbox publisher sends pending deployment requests with RabbitMQ publisher confirms; it marks a row sent only after confirmation. This closes the database/queue dual-write gap. Redelivery is expected and safe.
- A deployment consumer handles requests independently from the build consumer, with its own bounded prefetch/concurrency. It validates project and artifact identifiers, deduplicates by deployment ID, and uses the existing AWS pipeline lock/release logic so concurrent deploys for one project cannot mutate AWS resources simultaneously.
- Keep DynamoDB as the deployment lock/release store for the first integration; keep PostgreSQL as the user-facing build/status store. Do not mirror all deployment history between them. The deployment result event is the bridge.
- After the AWS pipeline reports `live`, `failed`, or `rolled_back`, persist the result and publish it through the existing `deploy.status` path. Only then should the application show terminal success. A confirmed rollback must not be represented as a successful new deployment.
- Make result persistence and status publication retryable/idempotent. If the AWS operation has an uncertain outcome, preserve the lock and require recovery rather than allowing another request to race it, following the prototype's existing safety behavior.

### Status model and queue contracts

- Do not modify the immutable V1/V2 `deploy.jobs` contracts in place. Add a V3 build contract with the required deployment metadata (at minimum the per-project build number and stable AWS project key), while continuing to consume V1/V2 during rollout. The main server should emit V3 only after the worker supports it.
- Add a versioned deployment-request contract with strict decoding, envelope validation, durable delivery, and a dead-letter policy.
- Extend the worker and main application status models/API validation to distinguish `deploying` and `rolled_back` from `building`, `success`, `failed`, and `canceled`. Update PostgreSQL enum constraints/migrations in both applications only where required by the current schema; keep status transitions monotonic and reject stale updates.
- Carry the existing deployment ID and revision generation end-to-end. Ignore stale terminal events that do not match the current deployment/generation.

### AWS credentials and permissions

- Use the AWS SDK default credential chain supplied by the hosting environment; do not add permanent AWS access-key variables to `.env`.
- Scope artifact-publisher permissions to S3 `PutObject` in the approved artifact prefix and ECR push in approved project repositories. Scope deploy permissions to the Terraform-defined ECS/ALB, S3 site, CloudFront, and DynamoDB resources.
- Because the build and deploy stages share one process, the preferred production setup is a base worker workload role with narrowly scoped publishing access and explicit role assumption for the deployment adapter. If hosting cannot provide role assumption, document and approve the combined role policy before enabling AWS mode.
- Keep local/test mode fake-backed. Missing AWS identity/config must fail closed when AWS deployment is enabled; it must never silently fall back to R2 or fake deployment.

## Concepts used

- **Queue-based handoff:** the build stage writes a small deployment request to RabbitMQ; it does not wait for the deployment to finish.
- **Outbox pattern:** save the artifact reference and pending queue event in the same PostgreSQL transaction, then publish separately. This prevents losing deployment work if the process crashes between a DB write and RabbitMQ publish.
- **At-least-once delivery and idempotency:** queues may redeliver after a crash. Consumers use stable IDs and persisted results so repeating a message does not repeat unsafe side effects.
- **Immutable artifact identity:** S3 archive keys include the archive's SHA-256; dynamic deployment uses the registry's image digest. A tag or mutable filename is not the deployment identity.
- **Least privilege/workload identity:** the host supplies temporary role credentials; builder and deployer actions receive only the permissions they need.
- **Per-project lock:** only one deployment mutates a project's AWS resources at a time. Uncertain failures retain the lock for operator recovery rather than risking concurrent mutation.
- **Health/version verification and rollback:** deployment is not marked live just because upload or resource update returned success. The deployed app must serve the requested version; otherwise restore the previously live release where possible.
- **Generation fencing:** build requests and results carry the server-assigned revision generation so an older build finishing late cannot overwrite a newer requested release.

## Decisions for the first implementation

- **AWS project namespace:** use the lowercase permanent project ID as the stable AWS key. This avoids adding a slug field and collisions from renamed or similarly named projects. The initial generated hostname may be less readable; custom domains and user-managed slugs are out of scope.
- **Dockerfile builds:** treat every explicit Dockerfile build as a dynamic container deployment. This follows the artifact the build already produces and avoids an extra project setting or unreliable content sniffing. Dockerfiles must run as services; static-only Dockerfiles are not supported in the first version.
- **V1/V2 rollout:** keep V1/V2 consumers during rollout, but do not activate AWS deployment until pending legacy outbox events and queued jobs are drained. Upgrade the worker first, then have the server emit V3 with build number and AWS project ID, and resume build admission. Do not silently deploy legacy messages with guessed metadata.
- **Hosting identity:** use temporary workload credentials from the AWS SDK default chain and an assumed deploy role. No permanent AWS keys are added to source or `.env`; a non-AWS host will need an approved federation setup before production.

## Acceptance criteria

- Static-builder tests produce an archive with root `index.html` and correct `version.json`, hash the exact uploaded bytes, and never upload the image-tar format as a static artifact.
- Dockerfile/dynamic build tests push through a fakeable ECR adapter and submit only the resolved immutable digest.
- V1/V2 build jobs remain accepted; V3 is strict and rejected if required metadata is missing or malformed.
- Build and deployment consumers have independent prefetch/concurrency; a blocked deployment does not prevent a build delivery from being processed.
- A crash after saving an outbox row but before publish is recovered; a publisher confirm followed by crash/redelivery does not create a duplicate deployment.
- Duplicate deployment requests are idempotent; conflicting concurrent requests for the same project are serialized; stale generations cannot become live after newer generations.
- Status is not `success` before verification. Failure and rollback states reach the application through `deploy.status`, and stale status events cannot replace a newer result.
- AWS adapters have fake-based tests. No test requires AWS credentials or applies Terraform.
- Existing R2 behavior is removed only after AWS outputs pass the local/fake acceptance suite; no silent R2 fallback remains.

## Implementation sequence after design approval

1. Add additive contract V3 and status migration/API support with compatibility tests; continue accepting V1/V2 during rollout.
2. Add static artifact packaging and dynamic ECR publishing adapters with fake-based tests. Explicit Dockerfile jobs follow the dynamic path.
3. Add the worker outbox and deployment-request queue consumer, including deduplication and generation checks.
4. Port only the required AWS deployer core/adapters into `worker-server` internal packages; omit the prototype HTTP server and unused runtime/config paths.
5. Wire temporary credentials and scoped role assumptions, then update docs/Compose examples without secrets.
6. Roll out worker compatibility first, drain legacy V1/V2 work before enabling AWS deployment, then have the server emit V3.
7. Run Go tests, schema/contract checks, race tests, and Terraform formatting/mock tests as applicable. Live acceptance remains a separately approved step.
