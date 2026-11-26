# Explicit Dockerfile opt-in: implementation status and rollout

This change intentionally does not modify client applications, automatic deployment/serving, or live storage. The worker's existing R2-compatible upload path stores image tar artifacts; dynamic publication remains stubbed unless using the opt-in archive path.

## Wire contract

`schemas/deploy-jobs-v1.schema.json` and the V1 Go contract are immutable. The parallel `schemas/deploy-jobs-v2.schema.json` adds required boolean `dockerfile`. V2 must be selected only by an authenticated server project configuration, snapshotted at build acceptance, validated at producer and outbox dispatch, and retained in retries. V1 remains accepted unchanged. V2 with `dockerfile: true` must fail if the selected app does not have an exact tracked regular `Dockerfile`; it must never fall back to framework recipes. Opt-out stays on the existing default pipeline.

## Worker behavior

The implemented worker V2 consumer selects the Dockerfile only when the validated V2 flag is true. It accepts only the exact `Dockerfile` at the selected app root, requires `git ls-files` to report that exact checkout-relative path, rejects symlink/non-regular files and escaping paths, and passes that checked file/context to existing rootless bounded Buildah. The resulting archive follows the existing artifact upload path. No shell command is interpolated from user input, host access, Build secrets or privileged builder flags are introduced.

## Rollout gate

This is not ready for rollout until the server project settings API and database snapshot, manual and webhook build producers, outbox V2 validation/publishing, retry handling, and their tests are wired. Do not send V2 from a producer until both producer and worker versions support it. First roll out a worker that accepts V1 and V2, then the server/outbox V2 producer; only explicitly selected projects emit V2. No client change is included. Validate both manual and webhook acceptance, outbox redelivery, retries preserving `version` and `dockerfile`, V1 wire identity/default behavior, archive upload through isolated fake storage, missing-file failure, and fresh same-manifest compatibility results before marking opt-in verified.
