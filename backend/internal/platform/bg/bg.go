// Package bg tracks short background tasks so a shutting-down process can wait for them.
package bg

import (
	"context"
	"sync"
)

// Group runs functions in goroutines and lets the owner wait for all of them.
type Group struct{ wg sync.WaitGroup }

// Go runs fn in the background.
func (g *Group) Go(fn func()) {
	g.wg.Add(1)
	go func() {
		defer g.wg.Done()
		fn()
	}()
}

// Wait blocks until every task has finished or ctx ends. It reports ctx's error if tasks were still running.
func (g *Group) Wait(ctx context.Context) error {
	done := make(chan struct{})
	go func() {
		g.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
