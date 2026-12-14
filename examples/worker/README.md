# worker

A minimal worker for trying the platform: a Go program with no website, as a
Discord bot or a queue consumer would be. It runs until it's stopped, logging
`still running` every 30 seconds.

Register it from the dashboard's Apps page with:

| Field | Value |
|---|---|
| Name | `worker` |
| Repo URL | `https://github.com/sashasagebd/ops-dashboard` |
| Source directory | `examples/worker` |
| Kind | Worker |
| Data folder | `/data` |

Then deploy a commit of this repo. Its output is on the app's Logs tab.

Each start adds one to a count in its data folder and logs `run N`. The data
folder is the platform's data volume for the app (`ops-data-worker`), so the
count carries on across deploys, restarts and rollbacks.

For trying out failure handling:

- **A crash:** set the env var `CRASH` to `1` and deploy. The new version
  exits after 3 seconds, so the deploy fails (a worker must keep running for
  15 seconds), and the previous version is started again. Delete `CRASH` to
  deploy normally again.
- **Only one copy at a time:** a deploy stops the previous version before it
  starts the new one, so `docker ps --filter label=ops.platform.app=worker`
  never shows two.
