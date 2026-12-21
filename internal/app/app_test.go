package app

import (
	"context"
	"testing"
	"time"
)

// Regression: App.Close deadlocked when the monitor was never started
// (StartMonitor=false) because Stop waited for a loop that never ran.
func TestCloseWithoutMonitorStart(t *testing.T) {
	dir := t.TempDir()
	a, err := Open(Options{Home: dir, StartMonitor: false})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	done := make(chan error, 1)
	go func() { done <- a.Close(context.Background()) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("close: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("App.Close deadlocked with StartMonitor=false")
	}
}

// Close must also work after a started monitor (idempotent Stop).
func TestCloseWithMonitorStart(t *testing.T) {
	dir := t.TempDir()
	a, err := Open(Options{Home: dir, StartMonitor: true})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	done := make(chan error, 1)
	go func() { done <- a.Close(context.Background()) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("close: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("App.Close deadlocked with started monitor")
	}
}
