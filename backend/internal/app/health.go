package app

import (
	"context"
	"net/http"
	"sort"
	"sync"
	"time"

	"callcenter/internal/platform/httpx"
	"callcenter/migrations"
)

const (
	// probeTimeout bounds each dependency check so a hung dependency cannot hang the probe.
	probeTimeout = 2 * time.Second
	// degradedCacheTTL avoids hammering LiveKit and storage when a load balancer polls often.
	degradedCacheTTL = 5 * time.Second
)

// Live answers GET /healthz: the process is up. It touches no dependency, so a database
// outage does not make an orchestrator restart a healthy process.
func (a *App) Live(w http.ResponseWriter, _ *http.Request) {
	httpx.JSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

type readiness struct {
	Status   string   `json:"status"`
	Database string   `json:"database"`
	Schema   string   `json:"schema"`
	Degraded []string `json:"degraded"`
}

// Ready answers GET /readyz. It is ready only when the database answers and its schema is at
// least the one this binary expects. A schema that is ahead is accepted: during a rolling upgrade
// the migration runs first, and the instances still on the previous release must keep serving
// (migrations are written to stay compatible with it for one release). LiveKit and storage being
// down only marks the service degraded: calls without recording (or without playback) are better
// than no service.
func (a *App) Ready(w http.ResponseWriter, r *http.Request) {
	// Optional dependencies first: they have their own deadlines, so the database check below
	// always gets its full probeTimeout.
	out := readiness{Status: "ok", Database: "ok", Schema: "ok", Degraded: a.degraded()}
	ctx, cancel := context.WithTimeout(r.Context(), probeTimeout)
	defer cancel()

	if err := a.DB.Ping(ctx); err != nil {
		out.Status, out.Database, out.Schema = "unavailable", "down", "unknown"
	} else if v, err := a.DB.SchemaVersion(ctx); err != nil || v < migrations.LatestVersion() {
		out.Status, out.Schema = "unavailable", "behind"
	}
	status := http.StatusOK
	if out.Status != "ok" {
		status = http.StatusServiceUnavailable
	}
	httpx.JSON(w, status, out)
}

type pinger interface {
	Ping(ctx context.Context) error
}

// degraded probes the optional dependencies, caching the answer briefly. Each dependency is
// probed in parallel with its own deadline, independent of the request: a dependency that hangs
// must neither delay the answer by more than probeTimeout nor use up the time the database check
// needs (this was a bug found by the chaos tests: with storage down, every refresh made the
// database check report "down").
func (a *App) degraded() []string {
	a.probeMu.Lock()
	defer a.probeMu.Unlock()
	if time.Since(a.probeAt) < degradedCacheTTL {
		return a.probeDown
	}
	down := probeAll(map[string]any{"media": a.Media, "storage": a.Storage})
	a.probeAt, a.probeDown = time.Now(), down
	return down
}

// probeAll pings every dependency that supports it and returns the sorted names of those that fail.
func probeAll(deps map[string]any) []string {
	var (
		mu   sync.Mutex
		wg   sync.WaitGroup
		down = []string{}
	)
	for name, dep := range deps {
		p, ok := dep.(pinger)
		if !ok {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), probeTimeout)
			defer cancel()
			if p.Ping(ctx) != nil {
				mu.Lock()
				down = append(down, name)
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	sort.Strings(down)
	return down
}

// probeState caches the last optional-dependency probe.
type probeState struct {
	probeMu   sync.Mutex
	probeAt   time.Time
	probeDown []string
}
