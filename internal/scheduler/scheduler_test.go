package scheduler

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestSchedulerBoundsAdmission(t *testing.T) {
	scheduler := New(1)
	defer scheduler.Stop()
	firstStarted := make(chan struct{})
	firstDone := make(chan struct{})
	if _, err := scheduler.ScheduleIn(0, func(ctx context.Context) {
		close(firstStarted)
		select {
		case <-firstDone:
		case <-ctx.Done():
		}
	}); err != nil {
		t.Fatal(err)
	}
	scheduler.Start()
	select {
	case <-firstStarted:
	case <-time.After(time.Second):
		t.Fatal("first task did not start")
	}
	nextDone := make(chan struct{}, maxQueuedTasks)
	for i := 0; i < maxQueuedTasks; i++ {
		if _, err := scheduler.ScheduleIn(0, func(context.Context) { nextDone <- struct{}{} }); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := scheduler.ScheduleIn(0, func(context.Context) {}); !errors.Is(err, ErrQueueFull) {
		t.Fatalf("expected queue full, got %v", err)
	}
	if scheduler.Len() != maxQueuedTasks {
		t.Fatalf("pending tasks were removed despite busy worker: %d", scheduler.Len())
	}
	close(firstDone)
	select {
	case <-nextDone:
	case <-time.After(time.Second):
		t.Fatal("queued work did not resume")
	}
}
