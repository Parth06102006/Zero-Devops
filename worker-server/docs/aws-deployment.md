# Worker-server AWS build and deployment

The worker-server remains one service with two independently acknowledged stages:

1. `deploy.jobs` builds an exact commit. Static recipes publish a validated, content-addressed `tar.gz` to the private artifact S3 bucket; server recipes and explicit Dockerfile builds publish an immutable-tagged image to ECR and resolve its SHA-256 digest.
2. After build output and the versioned `deployment.requests` payload are committed together to PostgreSQL, an outbox dispatcher publishes the request with RabbitMQ publisher confirms. The build delivery is acked only after that durable handoff.
3. The separate deployment consumer reports `deploying`, serializes deployments per project with non-expiring DynamoDB locks, and dispatches static S3/CloudFront or dynamic ECS/ALB deployment. It verifies the version/health response, persists each attempt, and reports a terminal status. Uncertain AWS mutations retain their lock and the request is dead-lettered for operator recovery; they are not automatically unlocked by lease expiry.

PostgreSQL remains authoritative for application build records and build generations. DynamoDB is only the deployer's release snapshots and locks. AWS account resources are provisioned separately; the worker verifies identity, ownership, and project bindings and does not create the shared platform.

## Required AWS configuration

See `.env.example` for the complete environment-variable list. Production mode needs:

- the artifact and site S3 buckets, fixed `artifacts/` key prefix plus site prefix, account and region;
- the ECR repository prefix and a trusted deployment role ARN;
- the release-state DynamoDB table and deployment namespace;
- ALB listener/VPC/domain/priority settings, ECS cluster/task roles/network settings;
- a JSON `AWS_CLOUDFRONT_BINDINGS` object for every static project, mapping the permanent lowercase project key to `distribution_id`, `hostname`, `origin_domain`, and `origin_path`.

Build upload uses the worker's temporary workload identity. Deployment adapters use `AWS_DEPLOY_ROLE_ARN` via STS AssumeRole (separate credentials); no static AWS keys belong in this repository. Restrict the runtime and assumed-role IAM policies to the configured buckets/prefixes, ECR repositories, release table, ECS/ALB resources, CloudFront distributions, and required identity calls. S3 artifact/site buckets must be distinct; the site prefix must be exclusively controlled by the deployer.

`AWS_ENDPOINT_URL` is reserved for loopback adapter testing and forces path-style S3 access. Remote hosts, URL credentials, query/fragment, and non-root paths are rejected before any AWS request; this override is not valid in production. AWS Emulator is a candidate for future local testing. Full worker compatibility has not been verified.

## Integration tests against AWS

Run regular Go CI in both modules first. On a disposable PostgreSQL instance with the server and worker migrations applied to separate databases, run the project repository, worker outbox, and migration round-trip tests. Use a dedicated RabbitMQ vhost for the broker case.

```sh
cd server
DATABASE_TEST_URL="$SERVER_TEST_DSN" go test -count=1 ./internal/project/repository/pgsql
cd ../worker-server
WORKER_DATABASE_DSN="$WORKER_TEST_DSN" go test -count=1 ./migrations ./internal/deployments/repository/pgsql -run TestPostgres
RABBITMQ_TEST_URL="$BROKER_TEST_URL" go test -count=1 ./internal/queue -run 'TestRabbitMQConfirmedDeploymentPublisher|TestLateConfirmationCannotSettleNextPublish'
```

Use the real AWS SDK endpoint and a named, authorized sandbox profile or workload identity. The worker can use `AWS_PROFILE` for artifact publication and `AWS_DEPLOY_PROFILE` for deployment. An explicit deployment profile must authenticate as `AWS_DEPLOY_ROLE_ARN`. Export the sandbox values for `AWS_ACCOUNT_ID`, `AWS_REGION`, `AWS_ARTIFACT_BUCKET`, `AWS_SITE_BUCKET`, `AWS_SITE_PREFIX`, `AWS_DYNAMODB_TABLE`, `AWS_DEPLOY_NAMESPACE`, `AWS_ECS_CLUSTER_ARN`, and `AWS_ALB_LISTENER_ARN`. Set `AWS_TEST_ECR_REPOSITORY` and `AWS_TEST_CLOUDFRONT_DISTRIBUTION` to existing sandbox fixtures.

```sh
cd worker-server
RUN_AWS_STAGING_PREFLIGHT=true go test -count=1 -v ./internal/awsdeployment -run '^TestAWSStagingPreflight$'
RUN_AWS_STAGING_WRITES=true go test -count=1 -v ./internal/awsdeployment -run '^TestAWSStagingArtifactAndLock$'
```

Preflight reads service metadata. The write test publishes an immutable fixture to a generated project key, then resolves and validates the archive. The test deletes its object version and uses two DynamoDB store instances to verify the project lock. The test caller needs permission to delete its object version and release its lock as well as create them.

For the full pipeline, run the server and worker on the isolated staging databases and vhost, with Buildah and the normal AWS deployment configuration. Enroll one disposable static project with a matching CloudFront distribution and one dynamic project with ALB routing. Configure these test inputs.

| Variables | Purpose |
| --- | --- |
| `AWS_TEST_SERVER_URL`, `AWS_TEST_FRONTEND_ORIGIN`, `AWS_TEST_ACCESS_TOKEN` | Staging API, permitted frontend origin, and short-lived access cookie value for the test account. |
| `AWS_TEST_STATIC_PROJECT`, `AWS_TEST_DYNAMIC_PROJECT` | Project IDs as returned by the staging API. These also identify the bindings used by the worker. |
| `AWS_TEST_STATIC_SHA`, `AWS_TEST_DYNAMIC_SHA` | Known-good commit SHAs for the fixtures. The dynamic app serves `/healthz` and the injected `APP_VERSION` at `/version` on the configured port. |
| `AWS_TEST_DYNAMIC_BAD_SHA` and optional `AWS_TEST_STATIC_BAD_SHA` | Commits that build successfully and fail release verification. The static artifact must pass archive validation, so pair the static bad commit with a staging delivery fault that makes the new version fail verification. A dynamic fixture can return the wrong version. |
| `AWS_TEST_STATIC_URL`, `AWS_TEST_DYNAMIC_URL` | Expected public endpoints for the enrolled projects. |
| `AWS_ECR_REPOSITORY_PREFIX` | ECR prefix configured on the staging worker. |

```sh
RUN_AWS_STAGING_PIPELINE=true go test -timeout 75m -count=1 -v ./internal/awsdeployment -run '^TestAWSStagingDeploymentPipeline$'
```

The pipeline test triggers manual builds through the authenticated server API, checks persisted worker release state and AWS artifacts, then verifies the known-good dynamic version after rollback. Static rollback runs when the optional fault fixture is configured. It leaves the restored fixture revisions and their test build history in staging.

## V3 rollout order

V3 carries the transactional build number and lowercase permanent project key required by AWS. V1/V2 remain decodable for compatibility, but do not infer the missing release metadata. Before deploying this worker and enabling the V3 server producer:

1. stop or pause new build producers;
2. let the old worker drain `deploy.jobs` and its build outbox; verify no legacy V1/V2 messages remain ready or unacknowledged;
3. apply the additive worker migration and start the new worker with validated AWS configuration;
4. deploy/enable the server V3 producer, then resume builds.

The server accepts optional identity-less legacy status messages during transition. New worker status events include project key, build number, and generation; the server verifies all three against its persisted build record before applying a status. `deploying` is an intermediate status; `success`, `failed`, `canceled`, and `rolled_back` are terminal.
