# Post-opt-in worker compatibility loop

Target: at least 40/50 unchanged image commands returning final 2xx and the expected body marker both locally and from a separate container. Stop after reaching the target or completing five repair → measurement rounds. Run without a live queue, deployment, or Dockerfile opt-in.

Task 2 uses the same pins for before/after attribution. Only change `worker-server` when an independent reference can serve the unchanged selected app and evidence identifies a worker defect. Keep measurement harness issues and intentional safety rejections separate. Task 3 freezes a different set of 50 independently qualified repositories before worker measurement. A paired retest is not a fresh cohort.

| Measurement | Worker revision | Dual HTTP | Built images | Prep / build failures | Median prepare/build/export | Median image | Median cross-probe latency |
|---|---|---:|---:|---:|---:|---:|---:|
| Post-opt-in baseline, 50 pins | `5f5a742` | 33/50 (66%) | 33 | 13 / 4 | 9.05 s (50) | 58.97 MiB (33) | 5.18 ms (33) |

Baseline manifest SHA-256: `1f562aeecc6162d806dab5b1f5dc8b750c15093a971ad13057a90edd7b16683c`. Raw result and rendered report paths: `post-opt-in-fresh50/worker-run-1/` and `post-opt-in-fresh50/validated-report/` in the private cache. This baseline is distinct from the earlier 48/50 cohort.

## Round 1 — Task 2

The independent audit confirmed exact reference pin, tree, app, route and marker matches for all 17 nonpasses. Reference static serving can expose more files than the worker is willing to publish; a successful reference does not justify copying the entire tree.

`ead113b` admits conventional audio/help assets and root crawler metadata through the existing recursive file allowlist. It excludes PSD source art and the root Netlify configuration from generated COPY steps. This replaces narrowly justified refusals without publishing arbitrary configuration, source archives, directories, or mixed server trees. It also applies the existing app-local Vite output override to standalone builds that declare external output, rather than copying sibling paths or widening the build context. Red controls reproduced both classes of refusal; the uncached worker tests and lint (0 issues) passed afterward.

No worker patch for the measurement-only invalid image tag, the Vite nested Electron output, the undeclared cross-directory build input, or other unresolved cases was made in this change. Paired worker results are pending in `post-opt-in-fresh50/worker-run-2/`. Task 3 fresh discovery has started separately; no new cohort has been frozen.
