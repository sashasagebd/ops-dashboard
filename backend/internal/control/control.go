// Package control starts, stops and restarts containers the platform didn't
// create, from the dashboard: only those the owner labelled
// engine.LabelControl ("ops.control=true"), such as a game server.
//
// Everywhere else the platform never touches an unmanaged container (the
// reconciler only ever sees its own labels). This is the one deliberate
// exception, and it's opt-in per container, so the dashboard can't stop the
// services it runs on (the platform, its proxy, Postgres, Caddy) unless the
// owner labels them. Containers of platform apps are refused even if
// labelled: the reconciler would undo a stop within seconds; apps have their
// own Stop and Start.
//
// The check is done here, on what Docker reports at the time, never on what
// the browser says. See docs/decisions/platform.md ("Controlling containers
// the platform didn't create").
package control

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/sashasagebd/ops-dashboard/backend/internal/engine"
	"github.com/sashasagebd/ops-dashboard/backend/internal/store"
)

// Action is what to do to a container.
type Action string

const (
	Start   Action = "start"
	Stop    Action = "stop"
	Restart Action = "restart"
)

// Engine is what the controller needs from Docker; in production it's an
// *engine.Client.
type Engine interface {
	Inspect(ctx context.Context, nameOrID string) (engine.ContainerInfo, error)
	Start(ctx context.Context, id string) error
	Stop(ctx context.Context, id string, timeoutSeconds int) error
	Restart(ctx context.Context, id string, timeoutSeconds int) error
}

// Events records what was done; in production it's a *store.Store.
type Events interface {
	AddEvent(ctx context.Context, e store.NewEvent) error
}

// ErrNotFound: no container by that name.
var ErrNotFound = errors.New("no such container")

// RefusedError is an action that can't be done to that container now, with
// a reason that's safe to show in the dashboard.
type RefusedError struct{ Reason string }

func (e *RefusedError) Error() string { return e.Reason }

func refused(format string, args ...any) error {
	return &RefusedError{Reason: fmt.Sprintf(format, args...)}
}

// Config is the controller's timing.
type Config struct {
	// StopTimeout is the least a container gets to shut down after SIGTERM
	// before it's killed: long enough for a game server to save its world.
	// A container with a longer stop timeout of its own gets that instead.
	StopTimeout time.Duration
	// Slack is added to the stop timeout for the whole action's deadline
	// (Docker's own work: starting again after a restart, for one).
	Slack time.Duration
}

// Controller acts on labelled containers. Actions run in the background:
// a graceful stop can take a minute, longer than a request through the
// dashboard should wait. One action at a time per container.
type Controller struct {
	cfg    Config
	engine Engine
	events Events

	mu   sync.Mutex
	busy map[string]bool // by container ID: an action is running
	wg   sync.WaitGroup
}

// New returns a Controller.
func New(cfg Config, eng Engine, events Events) *Controller {
	return &Controller{cfg: cfg, engine: eng, events: events, busy: map[string]bool{}}
}

// Do checks that action can be done to the container named name and starts
// it in the background, returning the container's name as Docker has it.
// ErrNotFound if there's no such container; a *RefusedError if it isn't
// labelled, belongs to a platform app, already is as asked, or has an action
// in progress. The outcome is recorded as an event.
func (c *Controller) Do(ctx context.Context, name string, action Action) (string, error) {
	if action != Start && action != Stop && action != Restart {
		return "", refused("unknown action %q", action)
	}
	info, err := c.engine.Inspect(ctx, name)
	if errors.Is(err, engine.ErrNoSuchContainer) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", err
	}
	// By the name Docker reports: an ID (or a prefix of one) is accepted by
	// Docker too, and the events should say which container it was.
	name = info.Name
	switch {
	case info.Labels[engine.LabelManaged] == "true":
		return "", refused("%s belongs to a platform app: use the app's own Stop and Start", name)
	case info.Labels[engine.LabelControl] != "true":
		return "", refused("%s isn't controllable from the dashboard: give it the label %s=true", name, engine.LabelControl)
	case action == Start && info.State == "running":
		return "", refused("%s is already running", name)
	case action == Stop && info.State != "running" && info.State != "restarting":
		return "", refused("%s isn't running", name)
	}

	c.mu.Lock()
	if c.busy[info.ID] {
		c.mu.Unlock()
		return "", refused("an action on %s is already in progress", name)
	}
	c.busy[info.ID] = true
	c.mu.Unlock()

	c.wg.Go(func() {
		defer func() {
			c.mu.Lock()
			delete(c.busy, info.ID)
			c.mu.Unlock()
		}()
		c.run(info, action)
	})
	return name, nil
}

// Wait waits for the actions in progress to finish.
func (c *Controller) Wait() { c.wg.Wait() }

// run does the action and records how it went. Not tied to the request
// (which has already been answered) or to the platform's shutdown: a stop
// cut off halfway would leave the owner guessing. If the platform exits
// meanwhile, Docker still finishes the stop; only the event is lost.
func (c *Controller) run(info engine.ContainerInfo, action Action) {
	timeout := max(int(c.cfg.StopTimeout/time.Second), info.StopTimeoutSeconds)
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(timeout)*time.Second+c.cfg.Slack)
	defer cancel()

	var err error
	var kind store.EventKind
	var did string
	switch action {
	case Start:
		err, kind, did = c.engine.Start(ctx, info.ID), store.EventContainerStarted, "started"
	case Stop:
		err, kind, did = c.engine.Stop(ctx, info.ID, timeout), store.EventContainerStopped, "stopped"
	case Restart:
		err, kind, did = c.engine.Restart(ctx, info.ID, timeout), store.EventContainerRestarted, "restarted"
	}
	event := store.NewEvent{Kind: kind, Message: fmt.Sprintf("%s %s from the dashboard", info.Name, did)}
	if err != nil {
		// Docker's error goes to the log only, like the API's: the event
		// says what failed, not why in Docker's words.
		slog.Error("container action failed", "container", info.Name, "action", action, "err", err)
		event = store.NewEvent{Kind: store.EventContainerActionFailed,
			Message: fmt.Sprintf("couldn't %s %s (see the platform's log)", action, info.Name)}
	} else {
		slog.Info("container "+did+" from the dashboard", "container", info.Name)
	}
	// Recorded even if the action used up the deadline.
	ctx, cancel = context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := c.events.AddEvent(ctx, event); err != nil {
		slog.Error("recording a container action", "container", info.Name, "err", err)
	}
}
