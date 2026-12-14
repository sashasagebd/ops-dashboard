# HTTP API

Two services serve HTTP. The **dashboard** (`cmd/dashboard`) serves the
monitoring API and the frontend, and forwards everything under
`/api/platform/` to the **platform** (`cmd/platform`), which owns deploys,
databases and the reconciler. Clients only ever talk to the dashboard.

Common rules:

- Request bodies, where there are any, must be `application/json` (415
  otherwise). Every request is checked by `http.CrossOriginProtection`; the
  platform API has no login, so this is its CSRF defence.
- Errors are `{"error": "..."}` with 400, 404, 409, 415 or 500. Messages to
  clients are generic; details go to the server log. A 409 carries the
  reason when the user can act on it.
- Values that don't apply are `null`, never `0`. Empty lists are `[]`,
  never `null`.
- Response types: `backend/internal/server/server.go` (dashboard) and
  `backend/internal/api/api.go` (platform), mirrored in
  `frontend/src/api.ts`. Keep them in sync.

## Dashboard

### `GET /healthz`

`{"status":"ok"}` whenever the process is serving. Deliberately doesn't
check Docker. The platform serves the same endpoint.

### `GET /api/containers`

`{updatedAt, stale, host, containers}` from the monitor's latest snapshot.
502 only if no poll has ever succeeded.

- `host`: host CPU, memory and disk; `null` if it couldn't be read.
- Each container: `id, name, image, state, health, status, startedAt,
  finishedAt, cpuPercent, memoryBytes, memoryLimitBytes, controllable`.
- CPU is a percentage of the whole host (0–100), for containers and host
  alike.
- `controllable`: labelled `ops.control=true` and not a platform app's, so
  the page shows Start, Stop and Restart. The platform checks again before
  acting.

### `GET /api/history?window=1h|24h`

Default `1h`; any other value is a 400. `{start, stepSeconds, host,
containers, apps}` from the in-memory history.

- Each series is an array with one value per step (60s) from `start`,
  oldest first, `null` for gaps. Every series in a response has the same
  length.
- `containers` is keyed by container name; `apps` by platform app name,
  each summing that app's own containers.

## Platform

All paths below are under `/api/platform/`.

### Apps

An app includes `kind` (`web`, a website, or `worker`, a program with no
website such as a bot), `sourceDir` (`""` for the repo's root), `autoDeploy`,
`nextCommitSha` (`null` unless a push is waiting), `stopped`,
`publicName` / `publicHostname` (`null` if tailnet-only) and
`requestsLastHour` (tailnet and public together; `null` without readings).
A worker's `hostname`, `port` and `healthCheckPath` are `null`; its
`dataPath` and `dataVolume` are where its data volume is mounted and the
volume's name (`ops-data-<name>`), `null` without one (always for a website).

Registering takes `name`, `repoUrl` and, optionally, `branch`, `sourceDir`,
`memoryLimitBytes`, `cpuLimitMillicores` and `kind` (default `web`). A website
also takes `port` (required) and `healthCheckPath`; a worker takes neither
(400 if sent), and may take `dataPath` (an absolute folder, not `/`). The
kind and data path can't be changed later.

| Method and path | What it does |
|---|---|
| `GET /apps` | List apps. |
| `POST /apps` | Register an app. |
| `GET /apps/{id}` | One app, plus `envKeys`, `deployments`, `currentDeployment`, `events` (the reconciler's last 20 for the app), `database` (`null` if none), `backups` (the last 7) and `publicDomain` (`null` if public hostnames are off). |
| `PATCH /apps/{id}` | `{"autoDeploy"}` and/or `{"publicName"}`. `""` makes the app tailnet-only; 409 for `hooks` or without `PUBLIC_DOMAIN`; 400 for a worker. Routes change at once. |
| `POST /apps/{id}/stop` | No body. Returns the app. 409 mid-deploy. |
| `POST /apps/{id}/start` | No body. Returns the app. |
| `DELETE /apps/{id}` | `{name, databaseVolume, dataVolume}`: the volumes left behind for removal by hand, `null` without a database or a data volume. 409 mid-deploy or mid-backup. |

### Environment variables

| Method and path | What it does |
|---|---|
| `PUT /apps/{id}/env/{key}` | `{"value"}`. Values are write-only: never returned. |
| `DELETE /apps/{id}/env/{key}` | Remove it. |

### Deployments

A deployment includes `rollbackOf` (`null` unless it's a rollback) and, in
an app's deployment lists, `rollbackable`. Deploys and rollbacks of a
stopped app are 409.

| Method and path | What it does |
|---|---|
| `GET /apps/{id}/deployments` | List the app's deployments. |
| `POST /apps/{id}/deployments` | `{"commitSha"}` → 202; the deploy runs in the background. |
| `POST /apps/{id}/deployments/latest` | No body. Deploys the branch's newest commit; 400 if the branch isn't found. |
| `POST /apps/{id}/deployments/{deploymentId}/rollback` | No body → 202. 409 with the reason if it can't be rolled back to, or a deploy is in progress. Turns auto-deploy off. |

### Databases and backups

| Method and path | What it does |
|---|---|
| `POST /apps/{id}/database` | No body → 201 `{name, createdAt, state}`. 409 if the app has one. The password is never returned. |
| `POST /apps/{id}/backups` | No body → 202. 409 if there's no database yet, a backup is in progress, or backups are off. |

A backup in the app detail is `{id, status, file, sizeBytes, error,
createdAt, finishedAt}`.

### Metrics and events

| Method and path | What it does |
|---|---|
| `GET /apps/{id}/metrics?window=1h\|24h` | `{start, stepSeconds, requests, errors, p95Ms}`: one value a minute, `null` for gaps. |
| `GET /events` | The reconciler's last 50 events across all apps: `{id, at, appId, kind, message, output}`. `appId` is `null` for events about no app; `output` is a crash's last lines. The `container_*` kinds are dashboard actions on labelled containers. |

### Containers the platform didn't create

`POST /containers/{name}/{start|stop|restart}`: no body; `{name}` is a
container's name or ID. 202 `{name, action}`; the action runs in the
background and its outcome is recorded as an event. 409 with the reason if
the container isn't labelled `ops.control=true`, is a platform app's, is
already as asked, or has an action in progress; 404 if there's no such
container.

### Log streams

Server-Sent Events. Each message's data is `{at, stream, line}`; an `end`
event means there's nothing more.

| Path | What it streams |
|---|---|
| `GET /apps/{id}/deployments/{deploymentId}/logs` | The stored deploy log, then new lines. Event IDs are line IDs, so `Last-Event-ID` resumes. Ends once the deploy has finished for good. |
| `GET /apps/{id}/logs` | The live container's last 200 lines, then new ones; not stored. Event IDs are timestamps. 404 if nothing is live; ends if the container stops. |

### Webhook

`POST /webhooks/github` is served on the platform's separate webhook-only
listener (`:8082`), reached from the internet at `hooks.<PUBLIC_DOMAIN>`.
It isn't under `/api/platform/` and isn't forwarded by the dashboard. See
`internal/webhook`.
