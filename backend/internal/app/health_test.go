package app

import (
	"context"
	"errors"
	"testing"
	"time"
)

type fakePinger struct {
	err   error
	block bool
}

func (f fakePinger) Ping(ctx context.Context) error {
	if f.block {
		<-ctx.Done()
		return ctx.Err()
	}
	return f.err
}

func TestProbeAllReportsFailuresSortedAndIgnoresDependenciesWithoutPing(t *testing.T) {
	got := probeAll(map[string]any{
		"storage": fakePinger{err: errors.New("down")},
		"media":   fakePinger{err: errors.New("down")},
		"healthy": fakePinger{},
		"other":   struct{}{},
	})
	if len(got) != 2 || got[0] != "media" || got[1] != "storage" {
		t.Fatalf("degraded = %v, want [media storage]", got)
	}
}

func TestProbeAllRunsInParallelAndBoundsHungDependencies(t *testing.T) {
	start := time.Now()
	got := probeAll(map[string]any{"media": fakePinger{block: true}, "storage": fakePinger{block: true}})
	elapsed := time.Since(start)
	if len(got) != 2 {
		t.Fatalf("hung dependencies must be reported down, got %v", got)
	}
	// Sequential probing would take two timeouts.
	if elapsed > probeTimeout+probeTimeout/2 {
		t.Errorf("probing took %v; dependencies must be probed in parallel (timeout %v)", elapsed, probeTimeout)
	}
}
