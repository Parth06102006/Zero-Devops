# Explicit Dockerfile opt-in: implementation status and rollout

This change intentionally does not modify client applications, automatic deployment/serving, or live storage. The worker's existing R2-compatible upload path stores image tar artifacts; dynamic publication remains stubbed unless using the opt-in archive path.

## Wire contract

`schemas/deploy-jobs-v1.schema.json` and the V1 Go contract are immutable. The parallel `schemas/deploy-jobs-v2.schema.json` adds required boolean `dockerfile`. V2 must be selected only by an authenticated server project configuration, snapshotted at build acceptance, validated at producer and outbox dispatch, and retained in retries. V1 remains accepted unchanged. V2 with `dockerfile: true` must fail if the selected app does not have an exact tracked regular `Dockerfile`; it must never fall back to framework recipes. Opt-out stays on the existing default pipeline.

## Worker behavior

The implemented worker V2 consumer selects the Dockerfile only when the validated V2 flag is true. It accepts only the exact `Dockerfile` at the selected app root, requires `git ls-files` to report that exact checkout-relative path, rejects symlink/non-regular files and escaping paths, and passes that checked file/context to existing rootless bounded Buildah. The resulting archive follows the existing artifact upload path. No shell command is interpolated from user input, host access, Build secrets or privileged builder flags are introduced.

## Server selection

Set `dockerfile: true` inside `build_configuration` via the existing authenticated project create/update API. Updates replace the whole build configuration; send the existing `executable`, `args`, and `working_dir` with the flag. The normal command policy and exact working directory still apply. The existing project and deployment JSONB snapshots persist the selection without a migration. Both manual and webhook acceptance write a V2 outbox payload only for explicit true. False or omitted continues emitting V1. Outbox publication checks the stored version against the body; producer retries do not re-read the project's configuration.

## Rollout gate

Roll out V1/V2-capable workers before the V2-capable server. Do not expose the option against V1-only workers. No client change is included. Tests verify wire selection, JSON Schema conformance for both triggers, envelope identity, invalid/trailing V2 JSON rejection, and exact Dockerfile versus default recipe selection.

## Isolated archive smoke test

On `ed8102e`, a queue-free test adapter used the worker's app preparation, rootless Buildah build/export and S3-compatible uploader with a synthetic tracked, nested `FROM scratch` Dockerfile. A loopback fake R2 endpoint received `PUT /fixture/images/optin-smoke.tar`; the body matched the exported Docker archive byte for byte (9,728 bytes, SHA-256 `65aaf2c27fcad9107ad5986dd2604a3997af912fee61b03c4e1a4b56fb79539b`). The container ran on a private internal network with no host ports, host directory mounts, credentials or worker daemon. The raw log and test adapter are in the private cache `dockerfile-optin-ed8102e/`.

This verifies build/export/storage, not a real deployment or an API-to-database-to-broker integration run.

## Default-path regression sample

Five previously passing cases from the frozen pre-opt-in cohort ran again on `ed8102e` with Dockerfile opt-in off. Commit, tree, app path, route and marker matched the earlier records. All five retained final 2xx plus the expected marker locally and cross-container with unchanged image commands. These are a representative sample, not another 50-case run.

| App | Build/export (s) | Inspected image (MiB) | Local / cross (ms) |
|---|---:|---:|---:|
| hiteshchoudhary/basic-server-check | 16.98 | 164.07 | 14.17 / 5.34 |
| hiteshchoudhary/golang | 36.08 | 14.10 | 1.03 / 4.25 |
| Piyush0000/Mathopia | 258.91 | 853.95 | 625.00 / 10.12 |
| praneel1/tinder4dogs | 39.91 | 174.92 | 76.56 / 5.74 |
| praneel1/websitedate | 8.45 | 58.71 | 0.80 / 3.35 |

Raw results are in the private cache `post-opt-in-default-samples/`. The fresh 50-repository campaign is a separate cohort.
