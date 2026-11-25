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
