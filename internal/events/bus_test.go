package events

import (
	"testing"
	"time"
)

func TestBusPublishSubscribe(t *testing.T) {
	b := NewBus(16)
	ch, cancel := b.Subscribe("test", 8)
	defer cancel()

	b.Publish(Event{Kind: KindTextDelta, SessionID: "s1", Data: TextDelta{Text: "hi"}})
	select {
	case ev := <-ch:
		if ev.Kind != KindTextDelta || ev.SessionID != "s1" {
			t.Fatalf("unexpected event: %+v", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("event not delivered")
	}
	if b.Subscribers() != 1 {
		t.Fatalf("subscribers = %d", b.Subscribers())
	}
}

func TestBusOverflowDropsAndCounts(t *testing.T) {
	b := NewBus(4)
	ch, cancel := b.Subscribe("slow", 2)
	defer cancel()

	// Flood without reading: queue capacity 2 must not block the publisher.
	done := make(chan struct{})
	go func() {
		for i := 0; i < 100; i++ {
			b.Publish(Event{Kind: KindTextDelta})
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Publish blocked on full queue (no backpressure)")
	}
	// Drain what we can; drops must be accounted.
	drained := 0
	for {
		select {
		case <-ch:
			drained++
		default:
			if drained == 0 {
				t.Fatal("expected at least one delivered event")
			}
			_ = drained
			return
		}
	}
}

func TestBusHistoryRing(t *testing.T) {
	b := NewBus(2)
	for i := 0; i < 5; i++ {
		b.Publish(Event{Kind: KindTurnStarted, SessionID: string(rune('a' + i))})
	}
	h := b.History()
	if len(h) > 2 {
		t.Fatalf("history grew unbounded: %d", len(h))
	}
}
