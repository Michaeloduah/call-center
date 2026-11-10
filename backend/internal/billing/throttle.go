package billing

import (
	"sync"
	"time"

	"github.com/google/uuid"
)

// usageCheckInterval is the shortest time between two usage checks for one tenant. A check sums
// a tenant's call minutes and recording bytes, which costs about 150 ms for a tenant with 100,000
// calls, and it was triggered at least twice per call (call ended, recording ready). Under load
// that was the largest consumer of database CPU (see docs/OPERATIONS.md, load tests).
const usageCheckInterval = 10 * time.Second

// pruneAbove bounds the memory the throttle keeps for tenants that have gone quiet.
const pruneAbove = 4096

// throttle runs work for a key at most once per interval. Requests that arrive inside the
// interval collapse into one trailing run at its end, so the last event in a burst is never lost
// (a threshold crossed by the final call still produces its notice).
type throttle struct {
	interval time.Duration
	now      func() time.Time
	after    func(d time.Duration, fn func()) // time.AfterFunc, replaceable in tests

	mu      sync.Mutex
	last    map[uuid.UUID]time.Time
	pending map[uuid.UUID]bool
}

func newThrottle(interval time.Duration) *throttle {
	return &throttle{
		interval: interval, now: time.Now,
		after: func(d time.Duration, fn func()) { time.AfterFunc(d, fn) },
		last:  map[uuid.UUID]time.Time{}, pending: map[uuid.UUID]bool{},
	}
}

// Do runs run now, or schedules it for the end of the current interval.
func (t *throttle) Do(key uuid.UUID, run func()) {
	t.mu.Lock()
	if t.pending[key] {
		t.mu.Unlock()
		return // the trailing run already scheduled will cover this event
	}
	now := t.now()
	if wait := t.interval - now.Sub(t.last[key]); wait > 0 {
		t.pending[key] = true
		t.mu.Unlock()
		t.after(wait, func() {
			t.mu.Lock()
			delete(t.pending, key)
			t.last[key] = t.now()
			t.mu.Unlock()
			run()
		})
		return
	}
	t.last[key] = now
	t.pruneLocked(now)
	t.mu.Unlock()
	run()
}

func (t *throttle) pruneLocked(now time.Time) {
	if len(t.last) <= pruneAbove {
		return
	}
	for k, at := range t.last {
		if now.Sub(at) > t.interval && !t.pending[k] {
			delete(t.last, k)
		}
	}
}
