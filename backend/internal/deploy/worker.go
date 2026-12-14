package deploy

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"github.com/sashasagebd/ops-dashboard/backend/internal/engine"
	"github.com/sashasagebd/ops-dashboard/backend/internal/store"
)

// Deploying a worker: an app that isn't a website (a Discord bot, a queue
// consumer). It has no route, so there's nothing to switch and nothing to
// drain, and two copies of it running at once would both act on every event
// (a bot would answer every command twice). So the new version replaces the
// old one rather than running next to it: the image is built first, while
// the old version still runs, then the old container is stopped (kept, not
// removed), the new one started, and, if it doesn't stay up, removed again
// and the old one started back up. A deploy costs the few seconds between
// the stop and the start; a failed build costs nothing.

// workerStopSeconds is how long the old version gets to shut down after
// SIGTERM, as the engine's own stop timeout for app containers.
const workerStopSeconds = 10

// DataVolumeName is a worker's data volume, mounted at its data path:
// ops-data-<app>. Derived, so it never needs storing, and outlives the app's
// containers (and the app: the platform can't remove volumes).
func DataVolumeName(app string) string { return "ops-data-" + app }

// WorkerError means a new worker didn't stay up: it exited, or its own
// HEALTHCHECK said it was unhealthy or never said it was healthy.
type WorkerError struct {
	Reason string // e.g. "it exited with code 1 after 3s"
}

func (e *WorkerError) Error() string { return "the new version didn't stay up: " + e.Reason }

// deployWorker starts a worker's new version in place of its old one, once
// its image (tag) is ready. The caller holds the app's lock, so the
// reconciler leaves both versions alone throughout.
//
// A retry after an attempt was cut off finds the old version stopped, or,
// if the platform restarted in between, started again by the reconciler,
// and stops it again; this deployment's own container from that attempt was
// removed already (deploy's removeDeploymentContainers).
func (d *Deployer) deployWorker(ctx context.Context, log *slog.Logger, out *deployLog, app store.App, dep store.Deployment, tag string) error {
	env, networks, err := d.appEnv(ctx, app)
	if err != nil {
		return err
	}

	// The live deployment's container is what comes back if the new version
	// fails. Containers of other older deployments (left by an earlier
	// failure) are stopped too, so no two copies ever run; the reconciler or
	// retireOlder removes them.
	var previous *engine.ManagedContainer
	var older []engine.ManagedContainer
	live, err := d.store.CurrentDeployment(ctx, app.ID)
	switch {
	case err == nil:
	case errors.Is(err, store.ErrNotFound):
		live = store.Deployment{} // a first deploy: nothing to replace
	default:
		return err
	}
	containers, err := d.engine.ManagedContainers(ctx, app.Name)
	if err != nil {
		return err
	}
	for _, c := range containers {
		if !isAppContainer(c) {
			continue
		}
		id, err := strconv.ParseInt(c.Labels[engine.LabelDeployment], 10, 64)
		if err != nil || id >= dep.ID {
			continue
		}
		if live.ID != 0 && id == live.ID {
			previous = &c
		}
		older = append(older, c)
	}

	for _, c := range older {
		if c.State != "" && c.State != "running" && c.State != "restarting" {
			continue // already stopped
		}
		out.Printf("Stopping the previous version (%s)", c.Name)
		if err := d.engine.Stop(ctx, c.ID, workerStopSeconds); err != nil {
			d.restorePrevious(ctx, log, out, previous)
			return err
		}
	}

	name := ContainerName(app.Name, dep.ID)
	out.Printf("Starting container %s (%d MiB memory, %g CPU, %d env vars%s%s)",
		name, app.MemoryLimitBytes>>20, float64(app.CPULimitMillicores)/1000, len(env),
		withDatabase(networks), withData(app))
	containerID, err := d.engine.Run(ctx, d.runSpec(app, dep.ID, tag, env, networks))
	if err != nil {
		d.restorePrevious(ctx, log, out, previous)
		return err
	}

	if err := d.waitStable(ctx, out, containerID); err != nil {
		d.printLastOutput(ctx, out, containerID)
		if rmErr := d.engine.Remove(context.WithoutCancel(ctx), containerID); rmErr != nil {
			log.Error("removing the failed container", "container", name, "err", rmErr)
		}
		d.restorePrevious(ctx, log, out, previous)
		return err
	}

	out.Printf("Running")
	if err := d.store.MarkHealthy(ctx, dep.ID); err != nil {
		// Not live, so it mustn't keep running next to the old version.
		if rmErr := d.engine.Remove(context.WithoutCancel(ctx), containerID); rmErr != nil {
			log.Error("removing the new container", "container", name, "err", rmErr)
		}
		d.restorePrevious(ctx, log, out, previous)
		return err
	}
	if err := d.retireOlder(ctx, log, out, app, dep.ID); err != nil {
		return err
	}
	d.pruneImages(ctx, log, out, app)
	log.Info("deploy finished: running")
	d.printLive(out, app)
	return nil
}

// restorePrevious starts the live version's container again after a failed
// deploy stopped it, if there was one. Not cancelled with the attempt: the
// app is down until it runs. If it fails, the reconciler starts it (or
// recreates it) on its next pass, since its deployment is still the live one.
func (d *Deployer) restorePrevious(ctx context.Context, log *slog.Logger, out *deployLog, previous *engine.ManagedContainer) {
	if previous == nil {
		return
	}
	if err := d.engine.Start(context.WithoutCancel(ctx), previous.ID); err != nil {
		log.Error("starting the previous version again", "container", previous.Name, "err", err)
		out.Printf("Couldn't start the previous version again yet; the platform retries within seconds")
		return
	}
	out.Printf("Started the previous version again (%s)", previous.Name)
}

// waitStable waits for a new worker to show it's up. With no HEALTHCHECK in
// its image, that's still running after StableWindow: most crashes (a bad
// token, a missing env var, a syntax error) happen at startup. With one, it's
// Docker reporting it healthy, within HealthTimeout. Either way it fails at
// once if the container stops.
func (d *Deployer) waitStable(ctx context.Context, out *deployLog, id string) error {
	start := time.Now()
	announced := false
	for {
		info, err := d.engine.Inspect(ctx, id)
		if err != nil {
			return err
		}
		elapsed := time.Since(start)
		switch {
		case info.State != "running":
			return &WorkerError{Reason: d.describeStop(ctx, id, info.State, elapsed)}
		case info.Health == "healthy":
			out.Printf("Its health check passed")
			return nil
		case info.Health == "unhealthy":
			return &WorkerError{Reason: "its health check failed"}
		case info.Health == "" && elapsed >= d.cfg.StableWindow:
			return nil
		case info.Health != "" && elapsed >= d.cfg.HealthTimeout:
			return &WorkerError{Reason: fmt.Sprintf("its health check didn't pass within %s", d.cfg.HealthTimeout)}
		}
		if !announced {
			if info.Health == "" {
				out.Printf("Checking it stays running for %s", d.cfg.StableWindow)
			} else {
				out.Printf("Waiting up to %s for its health check to pass", d.cfg.HealthTimeout)
			}
			announced = true
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(d.cfg.HealthInterval):
		}
	}
}

// describeStop says how a new worker stopped, for its deploy's failure.
func (d *Deployer) describeStop(ctx context.Context, id, state string, after time.Duration) string {
	after = after.Round(time.Second)
	exit, err := d.engine.Exit(ctx, id)
	switch {
	case err != nil:
		return fmt.Sprintf("it stopped (%s) within %s", state, after)
	case exit.OOMKilled:
		return fmt.Sprintf("it ran out of memory within %s", after)
	default:
		return fmt.Sprintf("it exited with code %d within %s", exit.ExitCode, after)
	}
}

// failedOutputLines is how much of a failed worker's output goes in its deploy
// log, so the reason it crashed is there without opening its logs.
const failedOutputLines = 20

// printLastOutput copies a failed worker's last lines of output into its
// deploy log, before its container is removed with them. Best effort.
func (d *Deployer) printLastOutput(ctx context.Context, out *deployLog, id string) {
	lines, err := d.engine.TailLogs(context.WithoutCancel(ctx), id, failedOutputLines)
	if err != nil || len(lines) == 0 {
		return
	}
	out.Printf("Its last %d lines of output:", len(lines))
	for _, l := range lines {
		out.Printf("  %s", l.Line)
	}
}

func withDatabase(networks []string) string {
	if len(networks) > 0 {
		return ", and its database as DATABASE_URL"
	}
	return ""
}

func withData(app store.App) string {
	if app.DataPath != "" {
		return ", data volume " + DataVolumeName(app.Name) + " at " + app.DataPath
	}
	return ""
}
