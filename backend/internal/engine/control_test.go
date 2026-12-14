package engine

import (
	"errors"
	"net/http"
	"testing"
)

func TestInspect(t *testing.T) {
	f, c := newFakeDaemon(t)
	f.handle("GET /containers/mc/json", respondJSON(http.StatusOK,
		`{"Id":"abc123","Name":"/mc","State":{"Status":"running"},
		  "Config":{"Labels":{"ops.control":"true"},"StopTimeout":120}}`))
	f.handle("GET /containers/bare/json", respondJSON(http.StatusOK,
		`{"Id":"def456","Name":"/bare","State":{"Status":"exited"},"Config":{}}`))
	f.handle("GET /containers/checked/json", respondJSON(http.StatusOK,
		`{"Id":"aaa111","Name":"/checked","State":{"Status":"running","Health":{"Status":"starting"}},"Config":{}}`))

	got, err := c.Inspect(t.Context(), "mc")
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != "abc123" || got.Name != "mc" || got.State != "running" ||
		got.Labels[LabelControl] != "true" || got.StopTimeoutSeconds != 120 {
		t.Errorf("Inspect = %+v", got)
	}

	// No stop timeout of its own: 0, not a guess.
	got, err = c.Inspect(t.Context(), "bare")
	if err != nil {
		t.Fatal(err)
	}
	if got.StopTimeoutSeconds != 0 || got.Labels != nil || got.State != "exited" || got.Health != "" {
		t.Errorf("Inspect(bare) = %+v", got)
	}
	// An image with a HEALTHCHECK reports its status.
	if got, err := c.Inspect(t.Context(), "checked"); err != nil || got.Health != "starting" {
		t.Errorf("Inspect(checked) = %+v, %v; want health starting", got, err)
	}

	if _, err := c.Inspect(t.Context(), "missing"); !errors.Is(err, ErrNoSuchContainer) {
		t.Errorf("Inspect(missing) error = %v, want ErrNoSuchContainer", err)
	}
}

func TestStopAndRestart(t *testing.T) {
	f, c := newFakeDaemon(t)
	f.handle("POST /containers/abc/stop", respondJSON(http.StatusNoContent, ""))
	f.handle("POST /containers/abc/restart", respondJSON(http.StatusNoContent, ""))

	if err := c.Stop(t.Context(), "abc", 60); err != nil {
		t.Fatal(err)
	}
	if err := c.Restart(t.Context(), "abc", 90); err != nil {
		t.Fatal(err)
	}
	// The timeout is always sent: Docker's default (10s) is too short for a
	// game server to save.
	if r, _ := f.request("POST /containers/abc/stop"); r.query != "t=60" {
		t.Errorf("stop query = %q, want t=60", r.query)
	}
	if r, _ := f.request("POST /containers/abc/restart"); r.query != "t=90" {
		t.Errorf("restart query = %q, want t=90", r.query)
	}

	if err := c.Stop(t.Context(), "missing", 60); err == nil {
		t.Error("Stop of a missing container succeeded")
	}
}
