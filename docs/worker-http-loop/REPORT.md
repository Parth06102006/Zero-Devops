# Worker HTTP compatibility loop

Base: local `fix-builds` at `d0bb8bc`. This report separates repairs on old cases from the new 50-repository campaign. An exported archive is not a pass: the unmodified app must run its generated image command and return a final 2xx with the pinned expected content on both loopback and a separate container. No production deployment or upload is implied.

## Task 2: pip Flask entrypoint

All three cases previously produced an image with `CMD ["python", "main.py"]`, but no such file or HTTP listener. Independent ordinary builds served the same pins. The failing worker recipe was `worker-server/templates/dynamic/Dockerfile.python.tmpl`. For the conventional root `app.py` exporting `app = Flask(...)`, the pip recipe now serves `app:app` with Gunicorn on port 8000. Existing `main.py`, an explicit runtime command and non-pip/locked environments keep their previous behavior. We did not switch all Python projects to a Flask development server or guess entrypoints from arbitrary filenames.

Fresh queue-free tests (unchanged pins and `/` markers from `docs/compat-50-2026-11-25/manifest.json`):

| Previously failed app | Expected content | Local / separate HTTP | Build + export s | Archive MiB | Local / separate latency ms | Build RX / TX bytes |
|---|---|---|---:|---:|---:|---:|
| Azure-Samples/python-docs-hello-world | `Hello, World!` | 200 / 200 | 20.97 | 124.77 | 18.09 / 4.06 | 44811400 / 151182 |
| kodekloudhub/webapp-color | `Hello` | 200 / 200 | 20.66 | 124.77 | 29.91 / 3.56 | 44781015 / 136488 |
| dockersamples/example-voting-app (`vote`) | `Cats` | 200 / 200 | 23.19 | 131.38 | 24.64 / 6.22 | 45663128 / 192636 |

**3/3 repaired in this targeted group**, not 3/50 new cases. Build sizes are exported Docker archive sizes, not registry transfer sizes. Latencies are one local-first smoke request per scope, not a load test. Voting app only tested rendering `/`, not voting or persistence. Raw build/runtime evidence is outside Git in the operator's private cache, `~/.cache/zero-devops/worker-http-loop/flask-iteration-1/`.

The other Python failures are not covered by this rule. Both Django references served the page locally but returned 400 to the ordinary cross-container hostname. Whoogle used a project-specific startup script. This change does not relax host validation, provision runtime services, or mark any of those three resolved. Prisma generation and Gatsby/Sharp from `docs/FINAL_REPORT.md` remain separate, historically failed cases.

## Task 2: Go command selection

`mccutchen/go-httpbin` previously failed `go build .` with “no Go files in /app” in `dynamic/Dockerfile.go.tmpl`. The root still takes priority if it is a Linux main package; in its absence the worker accepts a single `cmd/<name>` main package in the same module. Several commands require explicit `go_package`; this does **not** resolve Podinfo's selection between its service and CLI. Explicit choices still win. No source code was moved.

The pinned go-httpbin image now returns 200 and the expected `headers` marker on `/get` locally and across containers. Build/export 99.42 s, archive 19.85 MiB, RX/TX 75,398,073 / 124,603 bytes; local/cross request times 8.28 / 4.23 ms. Evidence: private cache `targets-iteration-1/mccutchen-go-httpbin/`.

## Task 2: standalone HTML site, no build manifest

Three otherwise unrecognized sites contained a committed root `index.html`. Their unchanged assets are now packaged under `static/Dockerfile.html.tmpl`. It copies named web assets from the selected directory only; it does not publish dotfiles, repository metadata, arbitrary backend directories or a whole repository via `COPY .`. Existing framework manifests and Dockerfile fallback take priority. An unexpected file type, directory or symlink refuses automatic publication. This is static delivery, not JavaScript compilation or a browser interaction test.

| App | Build/export s | Archive MiB | Local / separate latency ms | RX / TX bytes | Additional asset matched to pinned source |
|---|---:|---:|---:|---:|---|
| gabrielecirulli/2048 | 11.41 | 59.32 | 1.58 / 3.77 | 25,815,271 / 110,823 | `/js/game_manager.js` |
| Hextris/hextris | 15.59 | 60.21 | 0.81 / 2.54 | 25,814,240 / 112,605 | `/vendor/keypress.min.js` |
| jakesgordon/javascript-tetris | 8.78 | 58.81 | 0.69 / 2.85 | 25,820,947 / 109,539 | `/stats.js` |

All three originally failed discovery. All three **actual Docker runtimes** now return 200 plus the frozen marker both locally and cross-container using the worker-built image's default command; `/.git/config` returns 404. The original Buildah-chroot launch still fails opening NGINX's logging file descriptor. That harness failure is preserved, not reported as a chroot pass. The Docker control checked the exported root filesystem layers and default command and shared only the isolated, egress-restricted case network namespace. Evidence: private cache `static-runtime-2/<case>/{result.json,docker-runtime.json}`. Static HTTP does not verify gameplay.

## Historical Prisma/Nx retest

Same baseline pin `gothinkster/node-express-realworld-example-app@30b68e1` and `dynamic/Dockerfile.node.tmpl`. The old control reproduced TS2305 (no `PrismaClient`) and produced no image. A local, locked Prisma CLI now generates only the stock `prisma-client-js` client, with automatic npm package installation disabled. The runtime stage retains that generated client. This alone built an image, **but it did not listen**: `npm start` called the dev-only `nx serve` and `nx` was absent. The second change recognizes the root Nx Node/esbuild CJS application target and runs its compiled output instead. Builds still execute Nx; no application sources, lockfiles, or database URLs are patched into the image. Explicit runtime overrides win. The worker never runs migrations.

Fresh worker build/export **157.00 s**, archive **236.28 MiB**, builder RX/TX **193,481,411 / 1,289,119 bytes**. The unchanged image command `node dist/api/main.js` served `/api/tags` with HTTP **200** and the `"tags"` marker both locally (**368.77 ms**) and cross-container (**25.34 ms**). The test supplied ephemeral runtime configuration and an empty campaign-owned, migrated Postgres database on loopback. App reads used a non-superuser with SELECT permission only. This verifies the tags route, not authentication, writes or migration automation. Private cache: `history-before-1/node-prisma-realworld`, `prisma-iteration-1`, `prisma-iteration-2`.

`prior-failures.json` joins all 36 failures of the prior 50 to their independent same-pin ordinary build records. Thirty of those 36 passed both independent probes. Null template means the earlier runner did not record one; null HTTP means no recorded response, not HTTP zero. Independent passes are not worker recoveries. `verified-repairs.json` contains the measured worker metrics for the nine targeted recoveries, including Gatsby below.

## Historical Gatsby/Sharp retest

For the original `gatsbyjs/gatsby-starter-default@e75499f` pin, the current baseline again failed at `static/Dockerfile.gatsby.tmpl`: Gatsby could not load `sharp-linuxmusl-x64.node`. A builder-only compilation against Alpine's system libvips made `require('sharp')` succeed without enabling npm lifecycle hooks, but the first retry failed when writing AVIF (`heifsave_buffer` unavailable). Adding the distribution's AVIF codec passed image conversion on retry; Gatsby then failed validating its generated **query engine**, which tried to load a glibc binary on musl. Neither attempt produced a final image or HTTP result. This is distinct from the Prisma application.

Trial 3 switched only the builder to Debian/glibc with distribution libvips and its AVIF encoder; the Alpine static runtime stayed unchanged. The same pin now built and served `/` on port 9000 using its generated `serve public -l 9000` command. Both probes returned **200** with `Example pages:` and identical 18,956-byte responses. Build/export: **475.52 s**; exported archive: **189,963,264 bytes**; builder RX/TX: **550,763,253 / 2,479,482 bytes**. Local/cross latency: **95.323 / 10.551 ms**. This is a targeted worker recovery, not a fresh-cohort result. Evidence: private cache `gatsby-iteration-3/gatsby-starter/`.

The lock pins Sharp 0.32.6. OSV returned [GHSA-f88m-g3jw-g9cj](https://github.com/advisories/GHSA-f88m-g3jw-g9cj), [GHSA-rgj7-g3m4-5g8c](https://github.com/advisories/GHSA-rgj7-g3m4-5g8c) and [GHSA-wq5f-xc86-pv6w](https://github.com/advisories/GHSA-wq5f-xc86-pv6w) for its bundled native dependencies. The experiment uses distribution libraries, not the old bundled binary. This is not a vulnerability-free certification or evidence that Gatsby as a stack is discontinued.

## New public repository cohort

`screened-pool.json` is the pre-worker **prospect pool**, not a final manifest or pass claim. The initial GitHub metadata query checked all 19 requested owners. After pinning and path screening, 56 prospects from 16 owners entered independent qualification. All are original public repositories (all forks excluded), distinct by GitHub repository ID, and not in the previous campaigns' inventories. Five additional candidates matched credential-like content and were excluded without saving or reporting values. A custom install/build hook was also withheld pending review. Of the initial 56, 49 passed the independent reference gate: 39 via the default container hostname and 10 via container IP after Vite returned 403 for the alias. Seven failed their reference builds before HTTP. One separately screened reserve, `mdn/beginner-html-site-styled@6c7a360`, served `Mozilla is cool` from its committed HTML locally and via the alias (200/200). This gave 50 qualified repositories out of 57, frozen before worker measurement in `cohort/manifest.json` (SHA-256 `414d53cf5a1f47eb027e7ea633d9bdd01b9b4c741a0c0fef9d18debecafaa2e9`). No failures were removed based on worker results. No standard platform production deployment is implied; these are local Linux HTTP smoke checks. See `scripts/worker-http-loop/README.md` for the separate reference, freeze and worker gates.

**Interrupted measurement (`worker-run-1`, excluded):** Mathopia built and returned 200 with its marker locally, but the cross probe timed out. On the same network, resolving the worker hostname timed out before and succeeded after allowing established DNS reply traffic in the probe namespace. The runner was stopped during the second case; its partial logs are retained. This is a harness failure, not a measured app incompatibility. The corrected runner checks that the alias resolves to the specific worker IP before each build. Repeat on the unchanged manifest in a fresh output directory.
