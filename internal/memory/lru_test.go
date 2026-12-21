package memory

import "testing"

func TestLRUEviction(t *testing.T) {
	var evicted []string
	l := NewLRU(10, func(k, v string) int64 { return int64(len(v)) },
		func(k, v string) { evicted = append(evicted, k) })

	if !l.Set("a", "12345") {
		t.Fatal("first set failed")
	}
	if !l.Set("b", "12345") {
		t.Fatal("second set failed")
	}
	// Capacity 10; adding a third forces eviction of the oldest (a).
	if !l.Set("c", "12345") {
		t.Fatal("third set failed")
	}
	if _, ok := l.Get("a"); ok {
		t.Fatal("a should have been evicted")
	}
	if len(evicted) != 1 || evicted[0] != "a" {
		t.Fatalf("evicted = %v", evicted)
	}
	if l.Used() != 10 {
		t.Fatalf("used = %d, want 10", l.Used())
	}
}

func TestLRUGetRefreshesRecency(t *testing.T) {
	l := NewLRU(10, func(k, v string) int64 { return int64(len(v)) }, nil)
	l.Set("a", "12345")
	l.Set("b", "12345")
	// Touch a so b becomes the LRU victim.
	if _, ok := l.Get("a"); !ok {
		t.Fatal("a missing")
	}
	l.Set("c", "12345")
	if _, ok := l.Get("b"); ok {
		t.Fatal("b should be evicted (least recently used)")
	}
	if _, ok := l.Get("a"); !ok {
		t.Fatal("a must survive")
	}
}

func TestLRUOversizedValueRejected(t *testing.T) {
	l := NewLRU(5, func(k, v string) int64 { return int64(len(v)) }, nil)
	if l.Set("big", "1234567890") {
		t.Fatal("value larger than capacity must be rejected")
	}
	if l.Len() != 0 {
		t.Fatalf("len = %d", l.Len())
	}
}
