# Verified pre-opt-in compatibility baseline

This report records the already-completed, independently verified `worker-run-4`; it does not rerun cases. Worker source SHA: `4c3131ece50ca72d67ecb66370026ea1470f5f81`. Frozen cohort manifest: `docs/worker-http-loop/cohort/manifest.json`, SHA-256 `414d53cf5a1f47eb027e7ea633d9bdd01b9b4c741a0c0fef9d18debecafaa2e9` (unchanged).

- Result: **48/50 (96%)** dual local + isolated cross-container marker HTTP checks; 49 images.
- Preserved failures: `exploring-solver--influencer-marketing-website` preparation refusal (mixed `lib/` contents); `hiteshchoudhary--pm2-test` had no start/listener. Zero build or HTTP-only failures.
- Median worker/build-export duration: 10.99 / 10.78 s. Median archive/image: 62.84 / 62.81 MiB.
- Median local/cross latency: 2.13 / 4.24 ms; cross p95: 16.47 ms. Worker network RX/TX: 6098.62 / 19.35 MiB.
- No baseline pass regressed. Raw evidence remains private in `~/.cache/zero-devops/worker-http-loop/worker-run-4/`; no raw logs or credentials are copied into Git.
- Source and tests at the recorded SHA were verified with uncached Go tests and lint. This is a pre-change control only, not evidence for Dockerfile opt-in.

Opt-in paired compatibility run remains pending and must use a fresh isolated output directory, same immutable manifest, per-case expected-marker HTTP probes, and preserve all outcomes. No live queue, paused worker, deployment or real storage was used for this report.
