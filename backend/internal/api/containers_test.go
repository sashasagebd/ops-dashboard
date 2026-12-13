package api

import (
	"context"
	"net/http"
	"testing"

	"github.com/sashasagebd/ops-dashboard/backend/internal/control"
)

// fakeContainers answers like a control.Controller, for a few names.
type fakeContainers struct {
	calls []string // "stop mc"
}

func (f *fakeContainers) Do(_ context.Context, name string, action control.Action) (string, error) {
	f.calls = append(f.calls, string(action)+" "+name)
	switch name {
	case "mc":
		return "mc", nil
	case "caddy":
		return "", &control.RefusedError{Reason: "caddy isn't controllable from the dashboard: give it the label ops.control=true"}
	default:
		return "", control.ErrNotFound
	}
}

func TestContainerAction(t *testing.T) {
	ctl := &fakeContainers{}
	h := New(&fakeStore{env: map[string]string{}}, &fakeDeployer{}, &fakeEngine{}, nil, nil, ctl, "apps.test", "")

	rec := do(t, h, "POST", "/api/platform/containers/mc/stop", "")
	if rec.Code != http.StatusAccepted {
		t.Fatalf("stop: status %d, body %s", rec.Code, rec.Body)
	}
	if got := decode[containerActionResponse](t, rec); got != (containerActionResponse{Name: "mc", Action: "stop"}) {
		t.Errorf("stop: response %+v", got)
	}

	// The reason it can't be done is shown as it is.
	rec = do(t, h, "POST", "/api/platform/containers/caddy/restart", "")
	if rec.Code != http.StatusConflict {
		t.Fatalf("unlabelled: status %d, want 409", rec.Code)
	}
	if got := decode[errorResponse](t, rec); got.Error != "caddy isn't controllable from the dashboard: give it the label ops.control=true" {
		t.Errorf("unlabelled: error %q", got.Error)
	}

	if rec := do(t, h, "POST", "/api/platform/containers/nope/start", ""); rec.Code != http.StatusNotFound {
		t.Errorf("missing: status %d, want 404", rec.Code)
	}
	// Unknown actions and names Docker wouldn't allow never reach the
	// controller.
	before := len(ctl.calls)
	for _, path := range []string{
		"/api/platform/containers/mc/kill",
		"/api/platform/containers/mc/remove",
		"/api/platform/containers/-mc/stop",
		"/api/platform/containers/m%20c/stop",
	} {
		if rec := do(t, h, "POST", path, ""); rec.Code != http.StatusNotFound {
			t.Errorf("POST %s: status %d, want 404", path, rec.Code)
		}
	}
	if len(ctl.calls) != before {
		t.Errorf("controller called for a bad request: %q", ctl.calls[before:])
	}
	// Only POST.
	if rec := do(t, h, "GET", "/api/platform/containers/mc/stop", ""); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET: status %d, want 405", rec.Code)
	}

	// A platform with no controller: nothing can be acted on.
	off := New(&fakeStore{}, &fakeDeployer{}, &fakeEngine{}, nil, nil, nil, "apps.test", "")
	if rec := do(t, off, "POST", "/api/platform/containers/mc/stop", ""); rec.Code != http.StatusNotFound {
		t.Errorf("no controller: status %d, want 404", rec.Code)
	}
}
