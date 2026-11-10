package billing

import (
	"testing"
	"time"

	"github.com/google/uuid"
)

type scheduled struct {
	d  time.Duration
	fn func()
}

func newTestThrottle(clock *time.Time, queue *[]scheduled) *throttle {
	th := newThrottle(10 * time.Second)
	th.now = func() time.Time { return *clock }
	th.after = func(d time.Duration, fn func()) { *queue = append(*queue, scheduled{d, fn}) }
	return th
}

func TestThrottleRunsFirstEventImmediatelyAndCollapsesTheRestIntoOneTrailingRun(t *testing.T) {
	clock := time.Unix(1000, 0)
	var queue []scheduled
	th := newTestThrottle(&clock, &queue)
	id := uuid.New()
	runs := 0

	th.Do(id, func() { runs++ })
	if runs != 1 {
		t.Fatalf("first event must run at once, runs = %d", runs)
	}
	clock = clock.Add(3 * time.Second)
	for range 5 {
		th.Do(id, func() { runs++ })
	}
	if runs != 1 || len(queue) != 1 {
		t.Fatalf("events inside the interval must collapse into one scheduled run: runs=%d scheduled=%d", runs, len(queue))
	}
	if queue[0].d != 7*time.Second {
		t.Errorf("trailing run scheduled in %v, want the 7s left of the interval", queue[0].d)
	}

	clock = clock.Add(7 * time.Second)
	queue[0].fn()
	if runs != 2 {
		t.Fatalf("trailing run did not happen: runs = %d", runs)
	}
	th.Do(id, func() { runs++ }) // just after the trailing run: throttled again
	if runs != 2 || len(queue) != 2 {
		t.Errorf("event right after a run must be deferred: runs=%d scheduled=%d", runs, len(queue))
	}
}

func TestThrottleKeysAreIndependent(t *testing.T) {
	clock := time.Unix(1000, 0)
	var queue []scheduled
	th := newTestThrottle(&clock, &queue)
	runs := 0
	th.Do(uuid.New(), func() { runs++ })
	th.Do(uuid.New(), func() { runs++ })
	if runs != 2 || len(queue) != 0 {
		t.Errorf("different tenants must not throttle each other: runs=%d scheduled=%d", runs, len(queue))
	}
}

func TestThrottleForgetsQuietKeys(t *testing.T) {
	clock := time.Unix(1000, 0)
	var queue []scheduled
	th := newTestThrottle(&clock, &queue)
	for range pruneAbove + 10 {
		th.Do(uuid.New(), func() {})
	}
	clock = clock.Add(time.Minute)
	th.Do(uuid.New(), func() {})
	if len(th.last) > 2 {
		t.Errorf("quiet keys were not pruned: %d remain", len(th.last))
	}
}
