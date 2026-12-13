package control

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/sashasagebd/ops-dashboard/backend/internal/engine"
	"github.com/sashasagebd/ops-dashboard/backend/internal/store"
)

// fakeEngine has a few containers and records what was done to them.
type fakeEngine struct {
	containers map[string]engine.ContainerInfo // by name
	fail       error                           // if set, every action fails with it
	block      chan struct{}                   // if set, actions wait for it to close

	mu      sync.Mutex
	actions []string // "stop abc 60"
}

func (f *fakeEngine) Inspect(_ context.Context, name string) (engine.ContainerInfo, error) {
	c, ok := f.containers[name]
	if !ok {
		return engine.ContainerInfo{}, engine.ErrNoSuchContainer
	}
	return c, nil
}

func (f *fakeEngine) act(s string) error {
	if f.block != nil {
		<-f.block
	}
	f.mu.Lock()
	f.actions = append(f.actions, s)
	f.mu.Unlock()
	return f.fail
}

func (f *fakeEngine) Start(_ context.Context, id string) error { return f.act("start " + id) }
func (f *fakeEngine) Stop(_ context.Context, id string, t int) error {
	return f.act("stop " + id + " " + itoa(t))
}
func (f *fakeEngine) Restart(_ context.Context, id string, t int) error {
	return f.act("restart " + id + " " + itoa(t))
}

func itoa(n int) string { return time.Duration(n * int(time.Second)).String() }

type fakeEvents struct {
	mu     sync.Mutex
	events []store.NewEvent
}

func (f *fakeEvents) AddEvent(_ context.Context, e store.NewEvent) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.events = append(f.events, e)
	return nil
}

func newFixture() (*Controller, *fakeEngine, *fakeEvents) {
	eng := &fakeEngine{containers: map[string]engine.ContainerInfo{
		"mc": {ID: "mc-id", Name: "mc", State: "running",
			Labels: map[string]string{engine.LabelControl: "true"}},
		"slow": {ID: "slow-id", Name: "slow", State: "running", StopTimeoutSeconds: 120,
			Labels: map[string]string{engine.LabelControl: "true"}},
		"stopped": {ID: "stopped-id", Name: "stopped", State: "exited",
			Labels: map[string]string{engine.LabelControl: "true"}},
		"caddy": {ID: "caddy-id", Name: "caddy", State: "running"},
		"app": {ID: "app-id", Name: "ops-hello-3", State: "running",
			Labels: map[string]string{engine.LabelControl: "true", engine.LabelManaged: "true"}},
	}}
	ev := &fakeEvents{}
	return New(Config{StopTimeout: time.Minute, Slack: 30 * time.Second}, eng, ev), eng, ev
}

func TestDo(t *testing.T) {
	tests := []struct {
		name, container string
		action          Action
		wantAction      string // what Docker is asked to do
		wantEvent       store.EventKind
	}{
		// At least a minute to shut down, so a game server can save.
		{"stop", "mc", Stop, "stop mc-id 1m0s", store.EventContainerStopped},
		{"restart", "mc", Restart, "restart mc-id 1m0s", store.EventContainerRestarted},
		{"start", "stopped", Start, "start stopped-id", store.EventContainerStarted},
		// Restarting a stopped container starts it.
		{"restart stopped", "stopped", Restart, "restart stopped-id 1m0s", store.EventContainerRestarted},
		// The container's own, longer stop timeout wins.
		{"own timeout", "slow", Stop, "stop slow-id 2m0s", store.EventContainerStopped},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, eng, ev := newFixture()
			name, err := c.Do(t.Context(), tt.container, tt.action)
			if err != nil {
				t.Fatal(err)
			}
			c.Wait()
			if name != tt.container {
				t.Errorf("name = %q, want %q", name, tt.container)
			}
			if !slices.Equal(eng.actions, []string{tt.wantAction}) {
				t.Errorf("actions = %q, want %q", eng.actions, tt.wantAction)
			}
			if len(ev.events) != 1 || ev.events[0].Kind != tt.wantEvent || ev.events[0].AppID != 0 {
				t.Errorf("events = %+v, want one %s about no app", ev.events, tt.wantEvent)
			}
		})
	}
}

func TestDoRefuses(t *testing.T) {
	tests := []struct {
		name, container string
		action          Action
	}{
		{"not labelled", "caddy", Stop},
		{"a platform app's", "app", Stop},
		{"already running", "mc", Start},
		{"already stopped", "stopped", Stop},
		{"unknown action", "mc", "kill"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, eng, ev := newFixture()
			_, err := c.Do(t.Context(), tt.container, tt.action)
			var r *RefusedError
			if !errors.As(err, &r) || r.Reason == "" {
				t.Fatalf("error = %v, want a RefusedError", err)
			}
			c.Wait()
			if len(eng.actions) != 0 || len(ev.events) != 0 {
				t.Errorf("refused, yet actions = %q, events = %+v", eng.actions, ev.events)
			}
		})
	}

	c, _, _ := newFixture()
	if _, err := c.Do(t.Context(), "nope", Stop); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing container: error = %v, want ErrNotFound", err)
	}
}

func TestOneActionAtATime(t *testing.T) {
	c, eng, ev := newFixture()
	eng.block = make(chan struct{})
	if _, err := c.Do(t.Context(), "mc", Restart); err != nil {
		t.Fatal(err)
	}
	// While the restart runs, another action on it is refused...
	var r *RefusedError
	if _, err := c.Do(t.Context(), "mc", Restart); !errors.As(err, &r) {
		t.Errorf("second action: error = %v, want a RefusedError", err)
	}
	// ...but other containers aren't held up.
	if _, err := c.Do(t.Context(), "stopped", Start); err != nil {
		t.Errorf("another container: %v", err)
	}
	close(eng.block)
	c.Wait()
	// Once it's done, it can be acted on again.
	eng.block = nil
	if _, err := c.Do(t.Context(), "mc", Restart); err != nil {
		t.Errorf("after the first finished: %v", err)
	}
	c.Wait()
	if len(ev.events) != 3 {
		t.Errorf("%d events, want 3", len(ev.events))
	}
}

func TestFailureIsAnEvent(t *testing.T) {
	c, eng, ev := newFixture()
	eng.fail = errors.New("daemon said no: internal detail")
	if _, err := c.Do(t.Context(), "mc", Stop); err != nil {
		t.Fatal(err)
	}
	c.Wait()
	if len(ev.events) != 1 || ev.events[0].Kind != store.EventContainerActionFailed {
		t.Fatalf("events = %+v, want one container_action_failed", ev.events)
	}
	// Docker's words stay in the log.
	if msg := ev.events[0].Message; msg != "couldn't stop mc (see the platform's log)" {
		t.Errorf("message = %q", msg)
	}
}
