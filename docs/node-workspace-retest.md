# Worker Node workspace retest — 2026-11-25

Four pinned apps on `fix-builds` previously stopped in preparation at an npm lockfile refusal on `a966281`. Retested from clean Git archives, using the changed worker's app selection, framework detection, install policy, Dockerfile renderer, and context/ignore rules. Images were built serially with isolated rootless Buildah storage, outside RabbitMQ. Runtime checks used the image CMD unless noted and required both a final HTTP 2xx and the expected body marker, locally and from a second container. No publication, upload, production deploy, or full browser test was attempted.

| Pinned source (app directory) | Manager / image result | Runtime result |
|---|---|---|
| `tiangolo/full-stack-fastapi-template@77e550a73bb49dd2967622c5ed11bf7a49603c93` (`frontend`) | Root Bun lock; built the selected Vite frontend. Initial retry exposed output directed to `../backend/app/frontend`; final recipe forwards `--outDir dist` to the known Vite command instead of publishing a sibling directory. | `/`: 200 + `FastAPI Project`, both probes. Frontend only. |
| `fuma-nama/fumadocs@d273bbf450b14f71d129f4ce0fadfec60b348555` (`examples/next-min`) | Root frozen pnpm install, filtered Turbo build, production workspace dependencies in runtime image. | `/docs`: 200 + `Hello World`, both probes. |
| Same Fumadocs pin (`examples/react-router-min`) | Root frozen pnpm install and filtered Turbo build. The declared `react-router-serve` start selects a server recipe instead of static Vite. | `/`: 200 + `Fumadocs on React Router.`, both probes. |
| `expressjs/express@43fca52d28a422c8be48fd489cbd4f2d6152bab6` (`.`) | Genuine unlocked npm install, lifecycle install scripts disabled, no build step. Image built. | **Default CMD failed:** no upstream `start` script. Same image with `node examples/hello-world/index.js`: 200 + `Hello World`, both probes. Separate configured copy also rebuilt and passed both probes with its generated image CMD. |

To reproduce the **configured** Express case, add this to `zero-devops.build.json` in the selected root (this changes the configuration; it is not a pass of the unmodified default):

```json
{"runtime_command": ["node", "examples/hello-world/index.js"]}
```

Outcome: **4/4** original preparation errors removed and images built; **3/4** unmodified apps passed both HTTP checks using their image defaults. These are four app paths, not four independent repositories. No claim about Blazor, Chatwoot, Lithium, NextChat, or the unstarted candidates. Dynamic templates that require separate workspace production-dependency packaging currently implement that packaging for pnpm only; do not generalize these results to every manager/framework combination.
