package deploy

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sashasagebd/ops-dashboard/backend/internal/engine"
	"github.com/sashasagebd/ops-dashboard/backend/internal/store"
)

// workerFakes is newFakes with the app a worker that keeps files: no
// hostname, no port, a data path. Its previous version (6) is running.
func workerFakes() *fakes {
	f := newFakes()
	f.app.Kind = store.KindWorker
	f.app.Hostname, f.app.Port, f.app.HealthCheckPath = "", 0, ""
	f.app.DataPath = "/app/data"
	for i := range f.containers {
		f.containers[i].State = "running"
	}
	return f
}

// running is the new container still up, as Inspect reports it.
func running(health string) engine.ContainerInfo {
	return engine.ContainerInfo{ID: "new", State: "running", Health: health}
}

func hasLog(t *testing.T, f *fakes, want string) {
	t.Helper()
	for _, l := range f.logLines {
		if strings.Contains(l, want) {
			return
		}
	}
	t.Errorf("log %q has no line containing %q", f.logLines, want)
}

func TestWorkerDeployStopsTheOldVersionFirst(t *testing.T) {
	f := workerFakes()
	dep, err := deploy(t, f, t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if f.statuses[dep.ID] != store.StatusHealthy || f.statuses[6] != store.StatusSuperseded {
		t.Errorf("statuses = %v, want 7 healthy, 6 superseded", f.statuses)
	}
	want := []string{
		"building",
		"download " + sha + " /web",
		"build ops-platform/hello:" + sha,
		"starting ops-platform/hello:" + sha,
		// Built while the old version still ran; then the old ones stop
		// before the new one starts, so two never run at once.
		"stop old6",
		"stop stale3",
		"run app-hello-7",
		"healthy",
		"remove old6",
		"remove stale3",
	}
	if !slices.Equal(f.events, want) {
		t.Errorf("events:\n  got  %q\n  want %q", f.events, want)
	}
	// No route, no probe, no drain.
	if len(f.applies) != 0 || f.probes != 0 || f.drainChecks != 0 {
		t.Errorf("applies %d, probes %d, drain checks %d; want none for a worker", len(f.applies), f.probes, f.drainChecks)
	}
	if f.runSpec.DataVolume != "ops-data-hello" || f.runSpec.DataPath != "/app/data" {
		t.Errorf("data volume = %q at %q, want ops-data-hello at /app/data", f.runSpec.DataVolume, f.runSpec.DataPath)
	}
	hasLog(t, f, "Checking it stays running for 5ms")
	hasLog(t, f, "data volume ops-data-hello at /app/data")
	if n := len(f.logLines); n == 0 || f.logLines[n-1] != "platform: Live: the new version is running" {
		t.Errorf("log ends %q, want the live line", f.logLines)
	}
}

func TestWorkerThatCrashesBringsTheOldVersionBack(t *testing.T) {
	f := workerFakes()
	f.inspect = func(n int) engine.ContainerInfo {
		if n < 2 {
			return running("")
		}
		return engine.ContainerInfo{ID: "new", State: "exited"}
	}
	f.exit = engine.ExitInfo{ExitCode: 1}
	f.tail = []engine.LogLine{{Line: "Error: Missing required environment variable DISCORD_TOKEN"}}
	f.stable = time.Hour // the crash ends it, not the window

	dep, err := deploy(t, f, t.Context())
	if err == nil {
		t.Fatal("deploy succeeded although the new version crashed")
	}
	if f.statuses[dep.ID] != store.StatusFailed || f.statuses[6] != store.StatusHealthy {
		t.Errorf("statuses = %v, want 7 failed, 6 still live", f.statuses)
	}
	i := slices.Index(f.events, "run app-hello-7")
	want := []string{"run app-hello-7", "remove new", "start old6", "failed"}
	if i < 0 || !slices.Equal(f.events[i:], want) {
		t.Errorf("events:\n  got  %q\n  want them to end %q", f.events, want)
	}
	// Only the live version comes back, not the leftover from an old failure.
	if slices.Contains(f.events, "start stale3") {
		t.Errorf("a non-live container was started: %q", f.events)
	}
	if !strings.Contains(f.failReason, "exited with code 1") {
		t.Errorf("reason = %q, want the exit code", f.failReason)
	}
	hasLog(t, f, "Missing required environment variable DISCORD_TOKEN")
	hasLog(t, f, "Started the previous version again (app-hello-6)")
}

func TestWorkerHealthcheck(t *testing.T) {
	tests := []struct {
		name    string
		health  func(n int) string
		wantErr string // "" for success
	}{
		{"healthy", func(n int) string { return []string{"starting", "starting", "healthy"}[min(n, 2)] }, ""},
		{"unhealthy", func(n int) string { return []string{"starting", "unhealthy"}[min(n, 1)] }, "its health check failed"},
		{"never healthy", func(int) string { return "starting" }, "didn't pass within 200ms"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := workerFakes()
			f.inspect = func(n int) engine.ContainerInfo { return running(tt.health(n)) }
			// Waits for the image's own check, not the stable window: an
			// hour here would time the test out.
			f.stable = time.Hour
			d := f.deployer()
			dep, err := d.Start(t.Context(), 1, sha)
			if err != nil {
				t.Fatal(err)
			}
			job := store.Job{ID: 1, Kind: "deploy", DeploymentID: dep.ID, Attempts: 1}
			err = d.Run(t.Context(), job)
			if tt.wantErr == "" {
				if err != nil || f.statuses[dep.ID] != store.StatusHealthy {
					t.Fatalf("err %v, status %s; want healthy", err, f.statuses[dep.ID])
				}
				hasLog(t, f, "Its health check passed")
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) || !permanent(err) {
				t.Errorf("err = %v, want a permanent error containing %q", err, tt.wantErr)
			}
			if !slices.Contains(f.events, "start old6") {
				t.Errorf("the previous version wasn't started again: %q", f.events)
			}
		})
	}
}

func TestWorkerFirstDeploy(t *testing.T) {
	f := workerFakes()
	f.statuses = map[int64]store.DeploymentStatus{}
	f.containers = nil
	if _, err := deploy(t, f, t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, e := range f.events {
		if strings.HasPrefix(e, "stop ") || strings.HasPrefix(e, "start ") {
			t.Errorf("event %q with nothing to replace", e)
		}
	}
	if f.statuses[7] != store.StatusHealthy {
		t.Errorf("status = %s, want healthy", f.statuses[7])
	}
}

func TestWorkerRetryAfterCutOff(t *testing.T) {
	// An earlier attempt stopped the old version and started its own
	// container, then the platform died.
	f := workerFakes()
	f.statuses[7] = store.StatusStarting
	f.containers[0].State = "exited"
	f.containers[1].State = "exited"
	f.containers = append(f.containers, engine.ManagedContainer{
		ID: "earlier", Name: "app-hello-7", State: "running", Labels: map[string]string{engine.LabelDeployment: "7"},
	})
	if err := retry(t, f); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"remove earlier", // its own container from the attempt that was cut off
		"building",
		"download " + sha + " /web",
		"build ops-platform/hello:" + sha,
		"starting ops-platform/hello:" + sha,
		// The old version is stopped already: nothing to stop.
		"run app-hello-7",
		"healthy",
		"remove old6",
		"remove stale3",
	}
	if !slices.Equal(f.events, want) {
		t.Errorf("events:\n  got  %q\n  want %q", f.events, want)
	}
}

func TestWorkerAlreadyHealthyOnRetry(t *testing.T) {
	// Cut off after going live, before removing the old version: a retry
	// finishes that, with no route to apply.
	f := workerFakes()
	f.statuses[6] = store.StatusSuperseded
	f.statuses[7] = store.StatusHealthy
	f.containers = append(f.containers, newContainer)
	if err := retry(t, f); err != nil {
		t.Fatal(err)
	}
	if len(f.applies) != 0 {
		t.Errorf("routes applied for a worker: %v", f.applies)
	}
	if !slices.Equal(f.removed, []string{"old6", "stale3"}) {
		t.Errorf("removed %q, want old6 and stale3", f.removed)
	}
}

func TestWorkerRollbackReusesTheImage(t *testing.T) {
	f := workerFakes()
	f.imageTags = map[int64]string{5: "ops-platform/hello:old"}
	f.statuses[5] = store.StatusSuperseded
	d := f.deployer()
	dep, err := d.Rollback(t.Context(), 1, 5)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Run(t.Context(), store.Job{ID: 1, Kind: "deploy", DeploymentID: dep.ID, Attempts: 1}); err != nil {
		t.Fatal(err)
	}
	if slices.ContainsFunc(f.events, func(e string) bool { return strings.HasPrefix(e, "build ") }) {
		t.Errorf("a rollback built: %q", f.events)
	}
	stop, run := slices.Index(f.events, "stop old6"), slices.Index(f.events, "run app-hello-7")
	if stop < 0 || run < stop {
		t.Errorf("events %q: want the old version stopped before the rollback starts", f.events)
	}
	if f.runSpec.Image != "ops-platform/hello:old" {
		t.Errorf("image = %q, want the target's", f.runSpec.Image)
	}
}
