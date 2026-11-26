# Dockerfile opt-in worktree plan / status

Baseline started clean at `4c3131ece50ca72d67ecb66370026ea1470f5f81`. User's latest order starts Task 1 immediately. Verified pre-opt-in result was recorded without rerun in [`pre-opt-in-report.md`](pre-opt-in-report.md), with the same frozen manifest SHA.

## Implemented in this partial worker slice

- Parallel V2 worker contract, strict required `dockerfile` boolean and unknown-property rejection; V1 source/schema untouched.
- V2 AMQP dispatch and retries retain the V2 body and flag.
- Worker validates exact app-root `Dockerfile` is inside selected checkout, tracked by git, Lstat regular (not a symlink), then existing Buildah/export/upload route processes it. No recipe fallback when V2 true.
- Tests cover V2 contract round-trip/header and exact path cases.

## Blocking work still outstanding before feature acceptance

1. Server-side explicit project setting/API boundary for user selection; persist field through migration and project create/update/select paths.
2. Snapshot setting at manual and webhook acceptance; publish immutable V2 from server producers/outbox with strict V2 validation; preserve V2 during outbox retries and ensure false/omitted legacy paths retain intended behavior.
3. Server V2 Go contract/schema validation and tests; worker V2 shared schema conformance tests.
4. Isolated fake-R2 archive integration proving the selected synthetic Dockerfile builds/exports/uploads; V1 and false/default behavior control; missing Dockerfile no-fallback check.
5. Worker lint (golangci-lint was not installed in this environment); paired immutable 50-case post-opt-in run and metric review.

No V2 producer was enabled, no client change/live service/DB/queue/worker/storage was touched, and no compatibility cohort was rerun. **Not OPT_IN_VERIFIED.**
