package server

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/sashasagebd/ops-dashboard/backend/internal/docker"
	"github.com/sashasagebd/ops-dashboard/backend/internal/history"
	"github.com/sashasagebd/ops-dashboard/backend/internal/host"
	"github.com/sashasagebd/ops-dashboard/backend/internal/monitor"
)

// fakeSource is a SnapshotSource that returns a canned snapshot.
type fakeSource struct {
	snap monitor.Snapshot
	ok   bool
}

func (f *fakeSource) Snapshot() (monitor.Snapshot, bool) {
	return f.snap, f.ok
}

// fakeHistory is a HistorySource that returns a canned view and records the
// windows it was asked for.
type fakeHistory struct {
	view  history.View
	asked []time.Duration
}

func (f *fakeHistory) History(window time.Duration) history.View {
	f.asked = append(f.asked, window)
	return f.view
}

func TestHealthz(t *testing.T) {
	tests := []struct {
		name       string
		method     string
		wantStatus int
		wantBody   string
	}{
		{name: "GET returns ok", method: http.MethodGet, wantStatus: http.StatusOK, wantBody: `{"status":"ok"}` + "\n"},
		{name: "POST is not allowed", method: http.MethodPost, wantStatus: http.StatusMethodNotAllowed},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(tt.method, "/healthz", nil)
			rec := httptest.NewRecorder()

			New(&fakeSource{}, nil, nil, nil).ServeHTTP(rec, req)

			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d", rec.Code, tt.wantStatus)
			}
			if tt.wantBody == "" {
				return
			}
			if got := rec.Body.String(); got != tt.wantBody {
				t.Errorf("body = %q, want %q", got, tt.wantBody)
			}
			if got := rec.Header().Get("Content-Type"); got != "application/json" {
				t.Errorf("Content-Type = %q, want application/json", got)
			}
		})
	}
}

func TestControllable(t *testing.T) {
	tests := []struct {
		labels map[string]string
		want   bool
	}{
		{nil, false},
		{map[string]string{"ops.control": "true"}, true},
		{map[string]string{"ops.control": "yes"}, false},
		// A platform app's container: its app has Stop and Start of its own.
		{map[string]string{"ops.control": "true", "ops.platform.managed": "true"}, false},
	}
	for _, tt := range tests {
		if got := controllable(tt.labels); got != tt.want {
			t.Errorf("controllable(%v) = %v, want %v", tt.labels, got, tt.want)
		}
	}
}

func TestListContainers(t *testing.T) {
	updated := time.Date(2026, 10, 1, 12, 0, 5, 0, time.UTC)

	tests := []struct {
		name       string
		source     *fakeSource
		wantStatus int
		wantBody   string
	}{
		{
			// discordbot's "unhealthy" is left over from before it stopped,
			// so it isn't sent; mc's is current.
			name: "running container with stats and health, stopped one without",
			source: &fakeSource{ok: true, snap: monitor.Snapshot{
				UpdatedAt: updated,
				Containers: []monitor.ContainerStatus{
					{
						Container: docker.Container{
							ID: "a1", Name: "discordbot", Image: "discordbot", State: "exited", Status: "Exited (1) 20 minutes ago",
							Health:     "unhealthy",
							StartedAt:  time.Date(2026, 9, 29, 4, 30, 0, 0, time.UTC),
							FinishedAt: time.Date(2026, 10, 1, 11, 40, 0, 0, time.UTC),
						},
					},
					{
						Container: docker.Container{
							ID: "b2", Name: "mc", Image: "itzg/minecraft-server", State: "running", Status: "Up 3 hours",
							Health:    "healthy",
							StartedAt: time.Date(2026, 10, 1, 9, 0, 0, 0, time.UTC),
							Labels:    map[string]string{"ops.control": "true"},
						},
						HasStats: true, MemoryUsed: 2147483648, MemoryLimit: 16596942848,
						HasCPU: true, CPUPercent: 12.5,
					},
				},
			}},
			wantStatus: http.StatusOK,
			wantBody: `{"updatedAt":"2026-10-01T12:00:05Z","stale":false,"host":null,"containers":[` +
				`{"id":"a1","name":"discordbot","image":"discordbot","state":"exited","health":null,"status":"Exited (1) 20 minutes ago",` +
				`"startedAt":"2026-09-29T04:30:00Z","finishedAt":"2026-10-01T11:40:00Z",` +
				`"cpuPercent":null,"memoryBytes":null,"memoryLimitBytes":null,"controllable":false},` +
				`{"id":"b2","name":"mc","image":"itzg/minecraft-server","state":"running","health":"healthy","status":"Up 3 hours",` +
				`"startedAt":"2026-10-01T09:00:00Z","finishedAt":null,` +
				`"cpuPercent":12.5,"memoryBytes":2147483648,"memoryLimitBytes":16596942848,"controllable":true}]}`,
		},
		{
			name: "memory without CPU on the first poll",
			source: &fakeSource{ok: true, snap: monitor.Snapshot{
				UpdatedAt: updated,
				Containers: []monitor.ContainerStatus{{
					Container: docker.Container{ID: "b2", Name: "mc", State: "running"},
					HasStats:  true, MemoryUsed: 100, MemoryLimit: 1000,
				}},
			}},
			wantStatus: http.StatusOK,
			wantBody: `{"updatedAt":"2026-10-01T12:00:05Z","stale":false,"host":null,"containers":[` +
				`{"id":"b2","name":"mc","image":"","state":"running","health":null,"status":"",` +
				`"startedAt":null,"finishedAt":null,"cpuPercent":null,"memoryBytes":100,"memoryLimitBytes":1000,"controllable":false}]}`,
		},
		{
			name: "host stats, with memory used = total - available",
			source: &fakeSource{ok: true, snap: monitor.Snapshot{
				UpdatedAt: updated,
				Host: &monitor.HostStatus{
					HasCPU: true, CPUPercent: 4.5,
					Memory: host.Memory{Total: 16_000, Available: 10_000},
					Disk:   host.Disk{Total: 250_000, Used: 50_000, Available: 187_500},
				},
			}},
			wantStatus: http.StatusOK,
			wantBody: `{"updatedAt":"2026-10-01T12:00:05Z","stale":false,"host":{"cpuPercent":4.5,` +
				`"memoryBytes":6000,"memoryTotalBytes":16000,` +
				`"diskUsedBytes":50000,"diskAvailableBytes":187500,"diskTotalBytes":250000},"containers":[]}`,
		},
		{
			name: "host CPU is null on the first poll",
			source: &fakeSource{ok: true, snap: monitor.Snapshot{
				UpdatedAt: updated,
				Host:      &monitor.HostStatus{Memory: host.Memory{Total: 1, Available: 1}},
			}},
			wantStatus: http.StatusOK,
			wantBody: `{"updatedAt":"2026-10-01T12:00:05Z","stale":false,"host":{"cpuPercent":null,` +
				`"memoryBytes":0,"memoryTotalBytes":1,` +
				`"diskUsedBytes":0,"diskAvailableBytes":0,"diskTotalBytes":0},"containers":[]}`,
		},
		{
			name:       "stale snapshot is still served, marked stale",
			source:     &fakeSource{ok: true, snap: monitor.Snapshot{UpdatedAt: updated, Stale: true}},
			wantStatus: http.StatusOK,
			wantBody:   `{"updatedAt":"2026-10-01T12:00:05Z","stale":true,"host":null,"containers":[]}`,
		},
		{
			name:       "no successful poll yet returns 502 without details",
			source:     &fakeSource{},
			wantStatus: http.StatusBadGateway,
			wantBody:   `{"error":"could not list containers"}`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/containers", nil)
			rec := httptest.NewRecorder()

			New(tt.source, nil, nil, nil).ServeHTTP(rec, req)

			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d", rec.Code, tt.wantStatus)
			}
			if got := rec.Header().Get("Content-Type"); got != "application/json" {
				t.Errorf("Content-Type = %q, want application/json", got)
			}
			if got := strings.TrimSpace(rec.Body.String()); got != tt.wantBody {
				t.Errorf("body =\n  %s\nwant\n  %s", got, tt.wantBody)
			}
		})
	}
}

func TestStaticFiles(t *testing.T) {
	static := fstest.MapFS{
		"index.html":      {Data: []byte("<h1>dashboard</h1>")},
		"assets/index.js": {Data: []byte("console.log('hi')")},
	}

	tests := []struct {
		name       string
		static     fs.FS
		path       string
		wantStatus int
		wantBody   string
	}{
		{name: "root serves index.html", static: static, path: "/", wantStatus: http.StatusOK, wantBody: "<h1>dashboard</h1>"},
		{name: "assets are served", static: static, path: "/assets/index.js", wantStatus: http.StatusOK, wantBody: "console.log('hi')"},
		{name: "missing file is 404", static: static, path: "/nope.js", wantStatus: http.StatusNotFound},
		{
			name: "API still wins over static files", static: static, path: "/api/containers",
			wantStatus: http.StatusOK, wantBody: `{"updatedAt":"0001-01-01T00:00:00Z","stale":false,"host":null,"containers":[]}`,
		},
		{name: "no static files configured", static: nil, path: "/", wantStatus: http.StatusNotFound},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tt.path, nil)
			rec := httptest.NewRecorder()

			New(&fakeSource{ok: true}, nil, nil, tt.static).ServeHTTP(rec, req)

			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d", rec.Code, tt.wantStatus)
			}
			if tt.wantBody == "" {
				return
			}
			if got := strings.TrimSpace(rec.Body.String()); got != tt.wantBody {
				t.Errorf("body = %q, want %q", got, tt.wantBody)
			}
		})
	}
}

func TestHistoryWindow(t *testing.T) {
	tests := []struct {
		name       string
		query      string
		wantStatus int
		wantWindow time.Duration // 0: the source mustn't be asked
		wantBody   string        // checked only if set
	}{
		{name: "defaults to 1h", query: "", wantStatus: http.StatusOK, wantWindow: time.Hour},
		{name: "1h", query: "?window=1h", wantStatus: http.StatusOK, wantWindow: time.Hour},
		{name: "24h", query: "?window=24h", wantStatus: http.StatusOK, wantWindow: 24 * time.Hour},
		{
			name: "anything else is rejected", query: "?window=7d", wantStatus: http.StatusBadRequest,
			wantBody: `{"error":"window must be 1h or 24h"}` + "\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			hist := &fakeHistory{}
			req := httptest.NewRequest(http.MethodGet, "/api/history"+tt.query, nil)
			rec := httptest.NewRecorder()

			New(&fakeSource{}, hist, nil, nil).ServeHTTP(rec, req)

			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d", rec.Code, tt.wantStatus)
			}
			if tt.wantWindow == 0 && len(hist.asked) != 0 {
				t.Errorf("source asked for %v, want not asked", hist.asked)
			}
			if tt.wantWindow != 0 && (len(hist.asked) != 1 || hist.asked[0] != tt.wantWindow) {
				t.Errorf("source asked for %v, want [%v]", hist.asked, tt.wantWindow)
			}
			if tt.wantBody != "" && rec.Body.String() != tt.wantBody {
				t.Errorf("body = %q, want %q", rec.Body.String(), tt.wantBody)
			}
		})
	}
}

func TestHistoryBody(t *testing.T) {
	start := time.Date(2026, 10, 6, 12, 0, 0, 0, time.UTC)
	gap := history.Point{}
	pt := func(avg, max float64) history.Point { return history.Point{OK: true, Avg: avg, Max: max} }

	tests := []struct {
		name string
		view history.View
		want string
	}{
		{
			// CPU is rounded to 2 places and bytes to whole numbers; gaps
			// are null.
			name: "values, gaps and rounding",
			view: history.View{
				Start: start,
				Step:  time.Minute,
				Host: history.HostHistory{
					CPU:    []history.Point{gap, pt(12.3456, 80)},
					Memory: []history.Point{pt(1073741824.6, 0), gap},
					Disk:   []history.Point{pt(50<<30, 0), pt(50<<30, 0)},
				},
				Containers: map[string]history.ContainerHistory{
					"mc": {
						CPU:    []history.Point{pt(1.5, 3), gap},
						Memory: []history.Point{pt(100, 0), pt(200, 0)},
					},
				},
			},
			want: `{"start":"2026-10-06T12:00:00Z","stepSeconds":60,` +
				`"host":{"cpuPercent":[null,12.35],"cpuPercentMax":[null,80],"memoryBytes":[1073741825,null],"diskUsedBytes":[53687091200,53687091200]},` +
				`"containers":{"mc":{"cpuPercent":[1.5,null],"cpuPercentMax":[3,null],"memoryBytes":[100,200]}},"apps":{}}` + "\n",
		},
		{
			// A platform app's series is keyed "app:<name>" in the history;
			// the response has it under apps, by name, not as a container.
			name: "platform apps apart from containers",
			view: history.View{
				Start: start,
				Step:  time.Minute,
				Containers: map[string]history.ContainerHistory{
					"app-hello-16": {CPU: []history.Point{pt(1, 1)}, Memory: []history.Point{pt(7, 0)}},
					"app:hello":    {CPU: []history.Point{pt(2, 2)}, Memory: []history.Point{pt(14, 0)}},
				},
			},
			want: `{"start":"2026-10-06T12:00:00Z","stepSeconds":60,` +
				`"host":{"cpuPercent":[],"cpuPercentMax":[],"memoryBytes":[],"diskUsedBytes":[]},` +
				`"containers":{"app-hello-16":{"cpuPercent":[1],"cpuPercentMax":[1],"memoryBytes":[7]}},` +
				`"apps":{"hello":{"cpuPercent":[2],"cpuPercentMax":[2],"memoryBytes":[14]}}}` + "\n",
		},
		{
			name: "no data: empty lists and object, not null",
			view: history.View{Start: start, Step: time.Minute},
			want: `{"start":"2026-10-06T12:00:00Z","stepSeconds":60,` +
				`"host":{"cpuPercent":[],"cpuPercentMax":[],"memoryBytes":[],"diskUsedBytes":[]},"containers":{},"apps":{}}` + "\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/history", nil)
			rec := httptest.NewRecorder()

			New(&fakeSource{}, &fakeHistory{view: tt.view}, nil, nil).ServeHTTP(rec, req)

			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200", rec.Code)
			}
			if got := rec.Body.String(); got != tt.want {
				t.Errorf("body =\n%s\nwant\n%s", got, tt.want)
			}
		})
	}
}
