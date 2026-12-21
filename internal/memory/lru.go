package memory

import (
	"container/list"
	"sync"
)

// LRU is a byte-budgeted least-recently-used cache. Complexity: Get/Set
// O(1) via hash map + intrusive list; eviction pops from the tail.
// It backs working memory (§7): bounded, no unbounded growth (§10).
type LRU struct {
	mu      sync.Mutex
	cap     int64
	used    int64
	items   map[string]*list.Element
	order   *list.List // front = most recently used
	sizeOf  func(k, v string) int64
	onEvict func(k, v string)
}

type lruEntry struct {
	key string
	val string
	sz  int64
}

// NewLRU creates a cache bounded by total payload bytes. sizeOf defaults
// to len(key)+len(value).
func NewLRU(capacityBytes int64, sizeOf func(k, v string) int64, onEvict func(k, v string)) *LRU {
	if sizeOf == nil {
		sizeOf = func(k, v string) int64 { return int64(len(k) + len(v)) }
	}
	return &LRU{
		cap:     capacityBytes,
		items:   make(map[string]*list.Element),
		order:   list.New(),
		sizeOf:  sizeOf,
		onEvict: onEvict,
	}
}

// Get returns the value for key and marks it recently used.
func (l *LRU) Get(key string) (string, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	el, ok := l.items[key]
	if !ok {
		return "", false
	}
	l.order.MoveToFront(el)
	return el.Value.(*lruEntry).val, true
}

// Set inserts or replaces a value, evicting oldest entries until the
// budget holds. Values larger than the budget are rejected (never evict
// everything for one oversized entry).
func (l *LRU) Set(key, val string) bool {
	sz := l.sizeOf(key, val)
	if sz > l.cap {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()

	if el, ok := l.items[key]; ok {
		e := el.Value.(*lruEntry)
		l.used += sz - e.sz
		e.val, e.sz = val, sz
		l.order.MoveToFront(el)
	} else {
		el := l.order.PushFront(&lruEntry{key: key, val: val, sz: sz})
		l.items[key] = el
		l.used += sz
	}
	for l.used > l.cap && l.order.Len() > 0 {
		back := l.order.Back()
		e := back.Value.(*lruEntry)
		l.order.Remove(back)
		delete(l.items, e.key)
		l.used -= e.sz
		if l.onEvict != nil {
			l.onEvict(e.key, e.val)
		}
	}
	return true
}

// Delete removes one entry.
func (l *LRU) Delete(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if el, ok := l.items[key]; ok {
		e := el.Value.(*lruEntry)
		l.order.Remove(el)
		delete(l.items, key)
		l.used -= e.sz
	}
}

// Used returns current byte usage.
func (l *LRU) Used() int64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.used
}

// Len returns the entry count.
func (l *LRU) Len() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.items)
}
