# Worker-server AWS build and deployment

The worker-server remains one service with two independently acknowledged stages:

1. `deploy.jobs` builds an exact commit. Static recipes publish a validated, content-addressed `tar.gz` to the private artifact S3 bucket; server recipes and explicit Dockerfile builds publish an immutable-tagged image to ECR and resolve its SHA-256 digest.
2. After build output and the versioned `deploy.requests` payload are committed together to PostgreSQL, an outbox dispatcher publishes the request with RabbitMQ publisher confirms. The build delivery is acked only after that durable handoff.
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

`AWS_ENDPOINT_URL` is only for LocalStack/loopback emulator endpoints and forces path-style S3 access. Remote hosts, URL credentials, query/fragment, and non-root paths are rejected before any AWS request; this override is not valid in production.

## LocalStack checks

The optional Compose profile starts LocalStack and idempotently seeds `zero-devops-artifacts`, `zero-devops-sites`, and `zero-devops-releases`:

```sh
cd worker-server
cp .env.example .env
# Use dummy credentials and the LocalStack URL only for local checks.
docker compose --profile aws-emulator up -d localstack postgres
make migrate-up
AWS_EMULATOR_ENDPOINT=http://localhost:4566 go test ./internal/awsdeployment/awsservice/s3 ./internal/awsdeployment/store/dynamodb -run LocalStack -count=1
WORKER_DATABASE_DSN='host=localhost port=5432 user=worker password=change-me dbname=zero_devops sslmode=disable' go test ./internal/deployments/repository/pgsql -run Postgres -count=1
```

These gated tests exercise real SDK calls against LocalStack for bounded S3 archive resolution/site uploads and DynamoDB release state/locks. LocalStack Community does not implement ECR repository APIs, nor the complete CloudFront, ALB, and ECS behavior required for release acceptance; ECR, routing, deployment, verification, and rollback paths are covered by adapter/coordinator fakes. Live AWS acceptance remains separately approved. The LocalStack profile is not a substitute for a deployment environment.

## V3 rollout order

V3 carries the transactional build number and lowercase permanent project key required by AWS. V1/V2 remain decodable for compatibility, but do not infer the missing release metadata. Before deploying this worker and enabling the V3 server producer:

1. stop or pause new build producers;
2. let the old worker drain `deploy.jobs` and its build outbox; verify no legacy V1/V2 messages remain ready or unacknowledged;
3. apply the additive worker migration and start the new worker with validated AWS configuration;
4. deploy/enable the server V3 producer, then resume builds.

The server accepts optional identity-less legacy status messages during transition. New worker status events include project key, build number, and generation; the server verifies all three against its persisted build record before applying a status. `deploying` is an intermediate status; `success`, `failed`, `canceled`, and `rolled_back` are terminal.
