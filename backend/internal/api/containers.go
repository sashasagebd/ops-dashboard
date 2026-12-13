package api

import (
	"context"
	"errors"
	"net/http"
	"regexp"

	"github.com/sashasagebd/ops-dashboard/backend/internal/control"
)

// Containers starts, stops and restarts containers the platform didn't
// create, if they're labelled for it; in production it's a
// *control.Controller.
type Containers interface {
	Do(ctx context.Context, name string, action control.Action) (string, error)
}

// containerName is what Docker allows in a container's name.
var containerName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$`)

// containerActionResponse says what was started: the action runs in the
// background, and its outcome becomes an event.
type containerActionResponse struct {
	Name   string `json:"name"`
	Action string `json:"action"`
}

// containerAction starts, stops or restarts a container (no body). 202: it
// runs in the background (a graceful stop can take a minute). 404 if there's
// no such container; 409 with the reason if it isn't labelled ops.control,
// belongs to a platform app, is already as asked, or is busy.
func (a *api) containerAction(w http.ResponseWriter, r *http.Request) {
	name, action := r.PathValue("name"), control.Action(r.PathValue("action"))
	if a.containers == nil || !containerName.MatchString(name) {
		writeJSON(w, http.StatusNotFound, errorResponse{"not found"})
		return
	}
	if action != control.Start && action != control.Stop && action != control.Restart {
		writeJSON(w, http.StatusNotFound, errorResponse{"not found"})
		return
	}
	name, err := a.containers.Do(r.Context(), name, action)
	var refused *control.RefusedError
	switch {
	case errors.Is(err, control.ErrNotFound):
		writeJSON(w, http.StatusNotFound, errorResponse{"not found"})
	case errors.As(err, &refused):
		writeJSON(w, http.StatusConflict, errorResponse{refused.Reason})
	case err != nil:
		writeError(w, r, err)
	default:
		writeJSON(w, http.StatusAccepted, containerActionResponse{Name: name, Action: string(action)})
	}
}
