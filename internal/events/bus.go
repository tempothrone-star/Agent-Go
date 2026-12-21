// Package events provides the agent's internal event bus: a bounded,
// allocation-conscious publish/subscribe channel that carries every
// observable state change from the core to presentation layers.
//
// Design rules (docs/architecture.md D9):
//   - Publish never blocks and never allocates per subscriber beyond the
//     pre-created channel: slow subscribers lose the oldest events instead
//     of applying backpressure to the agent core.
//   - Every event is also appended to a fixed-size history ring so late
//     subscribers (audit panes, TUI redraws) can replay recent activity.
//   - The bus carries no authoritative state; UIs render from it but the
//     core remains the single source of truth.
package events

import (
	"sync"
	"sync/atomic"
	"time"
)

// Kind identifies an event type. New kinds are appended, never renumbered.
type Kind string

const (
	// Turn lifecycle.
	KindTurnStarted   Kind = "turn.started"
	KindTurnFinished  Kind = "turn.finished"
	KindTurnFailed    Kind = "turn.failed"
	KindTurnCancelled Kind = "turn.cancelled"

	// Streaming output.
	KindTextDelta Kind = "text.delta"
	KindToolCall  Kind = "tool.call"

	// Module execution.
	KindModuleStarted  Kind = "module.started"
	KindModuleFinished Kind = "module.finished"

	// Permissions.
	KindPermissionRequest  Kind = "permission.request"
	KindPermissionDecision Kind = "permission.decision"

	// Sessions and models.
	KindSessionCreated Kind = "session.created"
	KindSessionChanged Kind = "session.changed"
	KindModelChanged   Kind = "model.changed"

	// Memory and modules registry.
	KindMemoryStored Kind = "memory.stored"
	KindModuleToggle Kind = "module.toggled"

	// Monitoring (published by the resource monitor).
	KindResourceSample Kind = "resource.sample"

	// Errors surfaced to the user.
	KindError Kind = "error"
)

// Event is a single observable state change. Data holds a kind-specific
// payload (see payload types in this package); it must be immutable once
// published.
type Event struct {
	Kind      Kind
	SessionID string
	TS        time.Time
	Data      any
}

// Payloads ---------------------------------------------------------------

// TextDelta carries an incremental chunk of model output.
type TextDelta struct {
	Text string
}

// TurnStarted announces a new agent turn.
type TurnStarted struct {
	SessionID string
	Model     string
	Input     string
}

// TurnFinished reports completed turn statistics.
type TurnFinished struct {
	SessionID      string
	CompletionID   string
	PromptTokens   int
	CompletionTokens int
	Duration       time.Duration
	Iterations     int
}

// ToolCallData reports a module invocation decision.
type ToolCallData struct {
	Module   string
	Function string
	Duration time.Duration
	Err      string
}

// PermissionRequestData asks the UI for a sensitive-operation decision.
type PermissionRequestData struct {
	RequestID string
	Action    string
	Detail    string
	Module    string
}

// PermissionDecisionData records the outcome of a permission request.
type PermissionDecisionData struct {
	RequestID string
	Allowed   bool
	By        string
}

// ResourceSampleData is a snapshot from the resource monitor.
type ResourceSampleData struct {
	RSSBytes       uint64
	PSSBytes       uint64
	HeapAlloc      uint64
	HeapSys        uint64
	Goroutines     int
	CPUPercent     float64
	GCPauseMs      float64
	DBBytes        uint64
	CacheBytes     uint64
	QueueDepth     int
	ActiveTurns    int
	LoadedModules  int
	WASMMemBytes   uint64
	ProviderP50Ms  float64
	ProviderP95Ms  float64
	TokensPerMin   float64
}

// ErrorData carries a user-visible error.
type ErrorData struct {
	Message string
	Temporary bool
}

// subscriber is one bounded queue.
type subscriber struct {
	ch     chan Event
	name   string
	drops  atomic.Uint64
	closed atomic.Bool
}

// Dropped reports how many events this subscriber lost to its bounded
// queue (backpressure is applied to the subscriber, never the publisher).
func (s *subscriber) Dropped() uint64 { return s.drops.Load() }

// Bus fans events out to subscribers with a bounded history ring.
type Bus struct {
	mu      sync.RWMutex
	subs    map[uint64]*subscriber
	nextID  uint64
	history []Event
	histCap int
	now     func() time.Time
}

// NewBus creates a bus that retains up to histCap recent events.
func NewBus(histCap int) *Bus {
	if histCap <= 0 {
		histCap = 256
	}
	return &Bus{
		subs:    make(map[uint64]*subscriber),
		history: make([]Event, 0, histCap),
		histCap: histCap,
		now:     time.Now,
	}
}

// Subscribe registers a consumer with a bounded queue of queueCap events.
// The returned cancel function must be called to release the subscriber.
func (b *Bus) Subscribe(name string, queueCap int) (<-chan Event, func()) {
	if queueCap <= 0 {
		queueCap = 64
	}
	s := &subscriber{ch: make(chan Event, queueCap), name: name}
	b.mu.Lock()
	b.nextID++
	id := b.nextID
	b.subs[id] = s
	b.mu.Unlock()

	var once sync.Once
	cancel := func() {
		once.Do(func() {
			b.mu.Lock()
			delete(b.subs, id)
			b.mu.Unlock()
			if s.closed.CompareAndSwap(false, true) {
				close(s.ch)
			}
		})
	}
	return s.ch, cancel
}

// Publish appends ev to the history ring and offers it to every subscriber.
// It never blocks. Payloads must not be mutated after publishing.
func (b *Bus) Publish(ev Event) {
	if ev.TS.IsZero() {
		ev.TS = b.now()
	}

	b.mu.Lock()
	if len(b.history) == b.histCap {
		copy(b.history, b.history[1:])
		b.history[len(b.history)-1] = ev
	} else {
		b.history = append(b.history, ev)
	}
	subs := make([]*subscriber, 0, len(b.subs))
	for _, s := range b.subs {
		subs = append(subs, s)
	}
	b.mu.Unlock()

	for _, s := range subs {
		if s.closed.Load() {
			continue
		}
		select {
		case s.ch <- ev:
		default:
			// Drop oldest to make room: the newest state matters most.
			select {
			case <-s.ch:
				s.drops.Add(1)
			default:
			}
			select {
			case s.ch <- ev:
			default:
				s.drops.Add(1)
			}
		}
	}
}

// History returns a snapshot of the retained events, oldest first.
func (b *Bus) History() []Event {
	b.mu.RLock()
	defer b.mu.RUnlock()
	out := make([]Event, len(b.history))
	copy(out, b.history)
	return out
}

// Subscribers reports the current subscriber count (for tests/metrics).
func (b *Bus) Subscribers() int {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return len(b.subs)
}
