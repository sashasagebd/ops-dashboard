# CLAUDE.md

Self-hosted monitoring dashboard for a home server, built as a portfolio
project. Go API + React/TS frontend, deployed with Docker Compose and reached
over Tailscale.

## Read first

- `docs/roadmap.md`: milestone plan, current status, pending decisions and open questions. Start here when resuming.
- `docs/notes.local.md` (git-ignored; may be absent): the owner's working notes (workflow preferences, undecided process questions, server details kept out of the public repo). Read it when resuming if it exists; put notes of that kind there, not in tracked docs.
- `docs/spec.md`: v1 scope, out-of-scope list, constraints, server context.
- `docs/api.md`: every HTTP endpoint, its responses and error cases.
- `docs/decisions/stack.md`: reasoning behind the main design choices.
- `docs/decisions/platform.md`: the platform's design log (what, why, alternatives). Add an entry for each significant platform decision.
- `docs/platform-plan.md`: the next big goal, evolving the dashboard into a self-hosted deploy platform (phases, design principles, ground rules). Read it before any platform work; where it conflicts with the constraints below, ask before changing either.

## How to work on this repo

- Work in small, reviewable steps: one roadmap step at a time, then stop for review.
- Propose a plan and get approval before writing code for a new milestone.
- Explain non-obvious decisions, in code comments where they'd help a reader, and in the end-of-step summary.
- End each step with: files changed, decisions, what was verified, what wasn't.
- Don't commit unless asked; the owner commits. Update `docs/roadmap.md` status when a step lands.
- Re-read a file right before editing it; the owner edits docs between turns.

## Architecture

Two Go binaries from one image, plus their supporting services in `compose.yaml`:

- **Dashboard** (`cmd/dashboard`, `:8080`): read-only monitoring. Polls Docker through `docker-proxy`, keeps 24h of trends in memory, serves the frontend, and forwards `/api/platform/` to the platform.
- **Platform** (`cmd/platform`, `:8081`): a small self-hosted deploy platform. Builds apps from GitHub, runs them behind Caddy (or, for workers such as a bot, with no website), gives them Postgres databases and backups, and keeps everything running with a reconciler. State lives in its own Postgres. A second listener (`:8082`, only with `GITHUB_WEBHOOK_SECRET`) serves the GitHub webhook and nothing else.
- **Caddy** routes app traffic: a tailnet server on `:80` and a public server on `:8080` reached only through `cloudflared`. The platform configures it through its admin API.

Patterns used throughout the platform:

- **The database is the desired state; the reconciler makes it real.** Every 10s it fixes Caddy's routes, restarts or recreates app and database containers, and removes orphans. Each fix is an event.
- **Invariants live in Postgres, not Go:** partial unique indexes and conditional `UPDATE`s (one deploy in progress and one live deployment per app, forward-only statuses). Never check-then-write in Go. Per-app operations lock the app's row.
- **Work runs as durable jobs** (`deploy`, `backup`): claimed with `FOR UPDATE SKIP LOCKED`, held by a renewed lease, retried with backoff unless the error is `jobs.Permanent`. Handlers must be safe to repeat.
- **Only labelled containers are touched.** The platform sees containers with `ops.platform.managed`; the one exception is `ops.control=true` (see Constraints).

## Layout

- `backend/`: Go module `github.com/sashasagebd/ops-dashboard/backend`
  - `cmd/dashboard/`, `cmd/platform/`: entrypoints; config from env vars (documented in `.env.example` and the README). Both have a `-healthcheck` flag for the Dockerfile's `HEALTHCHECK` (`internal/healthcheck`). The platform waits for Postgres, migrates, makes the reconciler's first pass (retried until it succeeds), then starts 2 job workers and the reconciler loop.
  - `internal/server/`: the dashboard's HTTP routes. Reads snapshots through its `SnapshotSource` interface, never Docker directly. The platform proxy flushes every write so log streams arrive live. Both binaries use the shutdown signal as `BaseContext`, so open streams end when shutdown starts.
  - `internal/monitor/`: the dashboard's poller (`Run` on a ticker, `Poll` for one round, called directly in tests). Also records a series per platform app (`app:<name>`), summing its containers by the `ops.platform.app` label.
  - `internal/history/`: in-memory trends: 1-minute buckets, 24h per series, keyed by container name. Gaps are `OK: false`, never 0. Not persisted.
  - `internal/docker/`: the dashboard's read-only Docker client (plain `net/http`, no SDK).
  - `internal/host/`: host CPU, memory and disk from `/proc` and `statfs`. Disk is Linux-only via a build tag, with a stub elsewhere.
  - `internal/store/`: the platform's Postgres access (`pgx`). Migrations in `migrations/NNNN_description.sql`, embedded, applied at startup under an advisory lock, one transaction per file. **A deployed migration is never edited**; changes go in a new file. Env var values and database passwords are encrypted and decrypted only here. Job changes are fenced on `locked_by` (`ErrLeaseLost`). A pushed commit either deploys now or waits as `next_commit_sha` (newest wins), and the commit of the latest or waiting deployment is ignored, so the webhook and the poller deploy a push once. Every deploy refuses a stopped app under the same row lock `StopApp` takes.
  - `internal/secrets/`: AES-256-GCM for values stored encrypted; key from `PLATFORM_SECRET_KEY`. Associated data binds each value to its row, so it can't be moved to another.
  - `internal/engine/`: the platform's Docker client (official SDK), through `docker-proxy-rw`, `tcp://` only. **Methods are added only as a feature needs them.** App containers get fixed hardening callers can't override (Docker's init as PID 1 included) and restart policy `no` (the reconciler restarts them, not Docker). Their only possible mount is a worker's named data volume `ops-data-<app>` (`ErrBadMount` for anything else). `Build` uses the legacy builder (`version=1`): BuildKit through the API needs a client session to resolve base images. Image removal is never forced. Database containers' only mount is a named volume, never a host path. Output lines are cleaned (`cleanLine`: redraws, ANSI, NULs, UTF-8, 4 KiB).
  - `internal/router/`: Caddy's admin API, declarative. `Apply` replaces both servers in one PATCH, so re-applying is always safe; the tailnet server's first route refuses the tunnel's subnet, the public server ends in a 404. `Routes` reads Caddy's config back (anything `Apply` wouldn't make counts as wrong, so it's re-applied). `InFlight` reads in-flight requests per upstream, for draining.
  - `internal/jobs/`: the job runner: claim, renew the lease (stop the job if it's lost), then done, retried (doubling backoff, up to `MaxAttempts`), failed (the handler's `GiveUp` first), or released at shutdown without counting the attempt.
  - `internal/deploy/`: the `deploy` job: download → build → run → probe through Caddy → mark healthy → switch route → drain and remove older containers. Each attempt holds the app's lock (`TryLockApp` is the reconciler's side) and is safe to repeat. The old version is stopped only once Caddy has no requests in flight to it (at most 15s). Rollbacks reuse the target's image, no build. A worker (`kind` `worker`: no hostname, port or route; `worker.go`) is deployed differently: built while the old version runs, then the old container is stopped, the new one started and must keep running 15s (or pass its image's `HEALTHCHECK`), else it's removed and the old one started again; never two copies at once. After a deploy, images beyond the kept 6 are removed (by what Docker lists for that app only). `poll.go` polls each auto-deployed app's branch with an ETag (needs `GITHUB_TOKEN`). Deploy logs never contain env var values or `DATABASE_URL`. An app with a database gets `DATABASE_URL` and joins `ops-db-<app>`. `DatabaseImage` is `pgvector/pgvector:0.8.7-pg18-trixie`; an existing database keeps its old image until its container is recreated.
  - `internal/reconcile/`: the reconciler (see Architecture). Skips apps being deployed. Crash loops back off (10s doubling to 5 min). Orphans are removed only once Caddy's routes are known right, so a failed route switch never takes a site down (a worker's always, as it has no route). A fix that keeps failing is recorded once. Events are pruned after 30 days.
  - `internal/backup/`: the `backup` job: a one-off container of `DatabaseImage` runs `pg_dump` into the `platform-backups` volume (a compose bind of `BACKUP_DIR`), as `BACKUP_UID:BACKUP_GID`. Partial file then rename; newest 7 kept; the container is always removed (it holds the password). A scheduler queues one per database per 24h.
  - `internal/control/`: start, stop and restart for containers labelled `ops.control=true` (game servers). Checks Docker's current state before acting, acts by ID in the background, stops with at least a minute's grace, records an event. One action at a time per container, in memory.
  - `internal/metrics/`: per-app request counts, 5xx and p95 from Caddy's Prometheus metrics, read every minute and kept 24h in memory. A lower total means Caddy restarted.
  - `internal/webhook/`: GitHub's push webhook, the platform's only public endpoint. Checks the HMAC signature (constant time) before anything else; 1 MiB cap; deliveries deduped by `X-GitHub-Delivery`.
  - `internal/source/`: fetches an app's code at a commit as GitHub's tarball and re-streams it as a build context. Size-capped, rejects paths outside the context; `sourceDir` selects a folder.
  - `internal/api/`: the platform's HTTP API (`docs/api.md`).
- `frontend/`: Vite + React + TypeScript, Oxlint, Vitest + Testing Library. Plain CSS in `src/index.css` (tokens, shell, components, pages; no framework); self-hosted fonts (Inter, JetBrains Mono). Hash routing (`src/route.ts`): `#/` overview, `#/containers`, `#/apps`, `#/apps/{id}[/{tab}]`. Shared pieces in `ui.tsx` (PageHeader, Card, Loaded, accessible Tabs), `appParts.tsx`, `useAction.ts`, `usePolling.ts`. Per-browser settings in localStorage: the theme (`theme.ts`, applied before first paint by an inline script in `index.html`) and hidden containers (`hiddenContainers.ts`: left out of the table and the busiest list, never out of totals). Logs stream over `EventSource` (`useLogStream`, `LogViewer`); tests use `src/test/fakeEventSource.ts`, since jsdom has none.
- `examples/hello/`: a minimal app CI deploys from this repo (`sourceDir`). `/visits` counts in its database if it has one; `BROKEN=1` fails its health check; `/slow?seconds=N` answers late (the drain check).
- `examples/worker/`: a minimal worker CI deploys: no website; counts its starts in its data volume (`run N`); `CRASH=1` exits after 3s.
- `Dockerfile`, `compose.yaml`: one image with both binaries (Go serves the built frontend from `STATIC_DIR`). Compose runs the dashboard, both socket proxies, the platform and its Postgres, Caddy, and `cloudflared` (profile `tunnel`).

## Commands

Requires Go 1.27 and Node 24. Docker is needed only for the image and the compose stack.

```sh
# Backend (from backend/)
gofmt -l . && go vet ./... && go test -race ./... && go build ./...
GOOS=linux go vet ./...           # on macOS or Windows: type-checks the Linux-only code
go run ./cmd/dashboard            # :8080; /api/containers is 502 without a proxy
# Database tests (internal/store) skip unless DATABASE_URL points at a Postgres; CI sets it.

# Frontend (from frontend/)
npm ci                            # once
npm run lint && npm test && npm run build
npm run dev                       # :5173, forwards /api to :8080 (or $API_TARGET, e.g. the server's ts.net URL for real data)
```

CI (`.github/workflows/ci.yml`) runs exactly these checks, with a `postgres:18.6` service container so the database tests run (they fail rather than skip when `CI` is set without `DATABASE_URL`). A separate job builds the Docker image and checks both binaries' healthchecks, then runs the real `compose.yaml` with `docker compose up --wait` and tests the platform end to end. Keep all of them green. CI runs on pushes to `main` and on pull requests, so a draft PR is the way to run it before merging.

Deploying is done by the owner on the server (`homelab`), which only pulls: `cd ~/apps/dashboard && git pull && docker compose up -d --build`. The server's only local file is its git-ignored `.env`. After a change that needs checking on the real server, end the step with exact commands for the owner to run and what output to expect.

## Constraints (do not break)

- Never mount `/var/run/docker.sock` into the dashboard or platform containers. The dashboard reaches Docker only through `docker-proxy` (`POST=0`, `CONTAINERS` only) on the internal `docker-api` network. The platform reaches it only through `docker-proxy-rw` (`POST=1` with only `CONTAINERS`, `IMAGES`, `BUILD`, `NETWORKS`) on the internal `docker-rw` network, which nothing else joins. Enable another proxy group only with a decision entry. Both Go clients accept only `tcp://` hosts.
- The platform never touches a container it didn't create, with one exception: a container the owner labelled `ops.control=true` can be started, stopped and restarted (`internal/control`; never removed, recreated or anything else), and never a platform app's container that way. The dashboard itself stays read-only.
- Publish the dashboard only on `127.0.0.1` (Docker bypasses UFW); remote access is via `tailscale serve`.
- The platform and Postgres publish no ports. GitHub's webhook reaches the platform's webhook-only listener through Cloudflare Tunnel and Caddy's public server (`hooks.<PUBLIC_DOMAIN>`), never its API. Postgres is only on the internal `platform-db` network; nothing but the platform can reach it.
- The internet reaches only Caddy's public server, through `cloudflared`, which shares the `tunnel` network with Caddy alone and nothing else. The public server holds only routes for apps given a public name (and the webhook's); never put the dashboard, the platform's API or a tailnet-only app there, nor another service on `tunnel`. Caddy's tailnet server refuses the tunnel's subnet.
- Caddy's admin API (unauthenticated) listens only on `10.203.0.2:2019`, on the internal `caddy-admin` network shared with the platform alone. App containers are only on `platform-apps` (with Caddy's proxy side), plus, for an app with a database, its own internal `ops-db-<app>` network, which only that app's containers and its database join: never put the platform, Postgres or a proxy on `platform-apps`, nor another app's containers on an `ops-db-` network. App databases are never on `platform-apps`. Caddy's port 80 is published only on `APPS_LISTEN_IP` (the server's Tailscale IP), never `0.0.0.0`.
- Keep Docker access behind Go interfaces so logic is tested against fakes; tests use `httptest`, never a real Docker daemon.
- Secrets come from env vars; document every variable in `.env.example` and the README's configuration table.
- API errors to clients are generic; details go to the server log.

## Conventions

- Go: standard library first; table-driven tests; interfaces declared where they're used.
- API JSON uses dedicated response types (`internal/server`, `internal/api`), separate from internal types, mirrored in `frontend/src/api.ts`; keep them in sync. Empty lists encode as `[]`, never `null`.
- Frontend: single quotes, no semicolons (template style); one discriminated-union state per async view; abort fetches on unmount.
- Pin image versions in `Dockerfile` and `compose.yaml`.
