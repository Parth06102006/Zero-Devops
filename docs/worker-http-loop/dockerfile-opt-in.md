# Explicit Dockerfile opt-in: implementation status and rollout

This change intentionally does not modify client applications, automatic deployment/serving, or live storage. The worker's existing R2-compatible upload path stores image tar artifacts; dynamic publication remains stubbed unless using the opt-in archive path.

## Wire contract

`schemas/deploy-jobs-v1.schema.json` and the V1 Go contract are immutable. The parallel `schemas/deploy-jobs-v2.schema.json` adds required boolean `dockerfile`. V2 must be selected only by an authenticated server project configuration, snapshotted at build acceptance, validated at producer and outbox dispatch, and retained in retries. V1 remains accepted unchanged. V2 with `dockerfile: true` must fail if the selected app does not have an exact tracked regular `Dockerfile`; it must never fall back to framework recipes. Opt-out stays on the existing default pipeline.

## Worker behavior

The implemented worker V2 consumer selects the Dockerfile only when the validated V2 flag is true. It accepts only the exact `Dockerfile` at the selected app root, requires `git ls-files` to report that exact checkout-relative path, rejects symlink/non-regular files and escaping paths, and passes that checked file/context to existing rootless bounded Buildah. The resulting archive follows the existing artifact upload path. No shell command is interpolated from user input, host access, Build secrets or privileged builder flags are introduced.

## Server selection

Set `dockerfile: true` inside `build_configuration` via the existing authenticated project create/update API. Updates replace the whole build configuration; send the existing `executable`, `args`, and `working_dir` with the flag. The normal command policy and exact working directory still apply. The existing project and deployment JSONB snapshots persist the selection without a migration. Both manual and webhook acceptance write a V2 outbox payload only for explicit true. False or omitted continues emitting V1. Outbox publication checks the stored version against the body; producer retries do not re-read the project's configuration.

## Rollout gate

Roll out V1/V2-capable workers before the V2-capable server. Do not expose the option against V1-only workers. No client change is included. Unit coverage verifies wire selection, envelope identity, invalid/trailing V2 JSON rejection, and exact Dockerfile versus default recipe selection. A real Buildah/export/fake-R2 run and compatibility measurements against the new repository cohort remain required before feature acceptance.
