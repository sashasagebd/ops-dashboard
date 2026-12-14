package engine

import (
	"context"
	"errors"
	"fmt"
	"strings"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/moby/moby/client"
)

// Starting, stopping and restarting containers the platform didn't create,
// for internal/control: only those the owner has labelled LabelControl. The
// label is checked there, on what Inspect returns, before any of these run.

// LabelControl, set to "true" on a container the platform didn't create
// (in its compose.yaml, or docker run --label), lets the dashboard start,
// stop and restart it, e.g. a game server. Opt-in: every other unmanaged
// container stays out of the platform's reach.
const LabelControl = "ops.control"

// ErrNoSuchContainer: Docker has no container by that name or ID.
var ErrNoSuchContainer = errors.New("no such container")

// ContainerInfo is what deciding whether, and how, to act on a container
// needs.
type ContainerInfo struct {
	ID    string
	Name  string // without Docker's leading "/"
	State string // "running", "exited", "restarting", ...
	// Health is the image's HEALTHCHECK status ("starting", "healthy",
	// "unhealthy"), or "" if it has none. Only current while running:
	// Docker keeps the last value after a container stops.
	Health string
	Labels map[string]string
	// StopTimeoutSeconds is the container's own stop timeout (compose's
	// stop_grace_period, docker run --stop-timeout); 0 if it has none.
	StopTimeoutSeconds int
}

// Inspect returns a container's info, by name or ID.
func (c *Client) Inspect(ctx context.Context, nameOrID string) (ContainerInfo, error) {
	res, err := c.api.ContainerInspect(ctx, nameOrID, client.ContainerInspectOptions{})
	if cerrdefs.IsNotFound(err) {
		return ContainerInfo{}, ErrNoSuchContainer
	}
	if err != nil {
		return ContainerInfo{}, fmt.Errorf("inspecting container: %w", err)
	}
	ct := res.Container
	info := ContainerInfo{ID: ct.ID, Name: strings.TrimPrefix(ct.Name, "/")}
	if ct.State != nil {
		info.State = string(ct.State.Status)
		if ct.State.Health != nil {
			info.Health = string(ct.State.Health.Status)
		}
	}
	if ct.Config != nil {
		info.Labels = ct.Config.Labels
		if ct.Config.StopTimeout != nil {
			info.StopTimeoutSeconds = *ct.Config.StopTimeout
		}
	}
	return info, nil
}

// Stop stops a container: SIGTERM (or its own stop signal), then SIGKILL if
// it's still running after timeoutSeconds. It's left in place, so Start
// brings it back as it was.
func (c *Client) Stop(ctx context.Context, id string, timeoutSeconds int) error {
	if _, err := c.api.ContainerStop(ctx, id, client.ContainerStopOptions{Timeout: &timeoutSeconds}); err != nil {
		return fmt.Errorf("stopping container: %w", err)
	}
	return nil
}

// Restart stops a container as Stop does, then starts it again.
func (c *Client) Restart(ctx context.Context, id string, timeoutSeconds int) error {
	if _, err := c.api.ContainerRestart(ctx, id, client.ContainerRestartOptions{Timeout: &timeoutSeconds}); err != nil {
		return fmt.Errorf("restarting container: %w", err)
	}
	return nil
}
