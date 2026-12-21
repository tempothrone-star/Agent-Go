package scheduler

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestRequestBucketPacesFortyRequestsPerMinute(t *testing.T) {
	b := NewRequestBucket(40)
	now := time.Now()
	b.last = now
	b.now = func() time.Time { return now }

	if !b.Allow(1) || b.Allow(1) {
		t.Fatal("the bucket must allow only one immediate request")
	}
	now = now.Add(1499 * time.Millisecond)
	if b.Allow(1) {
		t.Fatal("the next permit arrived before 1.5 seconds")
	}
	now = now.Add(2 * time.Millisecond)
	if !b.Allow(1) {
		t.Fatal("a permit should be available after 1.5 seconds")
	}
	now = now.Add(time.Minute)
	if !b.Allow(1) || b.Allow(1) {
		t.Fatal("idle time must not accumulate permits")
	}
}

func TestBucketConsumesAndRefills(t *testing.T) {
	// 6000 tokens/min = 100/s, burst = 30s worth = 3000.
	b := NewBucket(6000)
	ctx := context.Background()

	start := time.Now()
	if err := b.Wait(ctx, 50); err != nil {
		t.Fatalf("first wait: %v", err)
	}
	if d := time.Since(start); d > 100*time.Millisecond {
		t.Fatalf("first wait should be immediate, took %s", d)
	}
	// Drain the burst exactly.
	if err := b.Wait(ctx, 2950); err != nil {
		t.Fatalf("drain: %v", err)
	}
	// Next small wait must block for refill (100 tokens/s → 10 ≈ 100ms).
	start = time.Now()
	if err := b.Wait(ctx, 10); err != nil {
		t.Fatalf("refill wait: %v", err)
	}
	if d := time.Since(start); d < 50*time.Millisecond {
		t.Fatalf("expected refill delay, got %s", d)
	}
}

func TestBucketCancel(t *testing.T) {
	b := NewBucket(60) // 1/s, burst 100
	ctx, cancel := context.WithCancel(context.Background())
	if err := b.Wait(ctx, 100); err != nil {
		t.Fatal(err)
	}
	go func() {
		time.Sleep(50 * time.Millisecond)
		cancel()
	}()
	start := time.Now()
	err := b.Wait(ctx, 100)
	if err == nil {
		t.Fatal("expected cancellation error")
	}
	if time.Since(start) > time.Second {
		t.Fatal("cancel not observed promptly")
	}
}

func TestSchedulerBoundsConcurrency(t *testing.T) {
	s := New(2)
	s.Start()
	defer s.Stop()

	var running, max int64
	var mu sync.Mutex
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		if _, err := s.ScheduleIn(10*time.Millisecond, func(context.Context) {
			defer wg.Done()
			mu.Lock()
			running++
			if running > max {
				max = running
			}
			mu.Unlock()
			time.Sleep(15 * time.Millisecond)
			mu.Lock()
			running--
			mu.Unlock()
		}); err != nil {
			t.Fatal(err)
		}
	}
	wg.Wait()
	if got := atomic.LoadInt64(&max); got > 2 {
		t.Fatalf("concurrency peaked at %d, want <= 2", got)
	}
}
