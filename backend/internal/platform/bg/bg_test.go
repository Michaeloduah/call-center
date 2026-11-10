package bg

import (
	"context"
	"testing"
	"time"
)

func TestWaitReturnsOnceTasksFinish(t *testing.T) {
	var g Group
	release := make(chan struct{})
	g.Go(func() { <-release })

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := g.Wait(ctx); err == nil {
		t.Fatal("Wait returned nil while a task was still running")
	}
	close(release)
	ctx2, cancel2 := context.WithTimeout(context.Background(), time.Second)
	defer cancel2()
	if err := g.Wait(ctx2); err != nil {
		t.Fatalf("Wait after the task finished: %v", err)
	}
}
