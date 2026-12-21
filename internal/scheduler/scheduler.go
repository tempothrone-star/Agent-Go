// Package scheduler provides a min-heap deadline scheduler and a token
// bucket rate limiter (§9, D10). One timer drives all deadlines — no
// polling, no busy-wait; tasks reconstruct from persisted deadlines at
// startup (no duplicate timer state in the database).
package scheduler

import (
	"container/heap"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	mrand "math/rand"
	"sync"
	"time"
)

// Task is a scheduled callback.
type Task struct {
	ID string
	At time.Time
	Fn func(ctx context.Context)
	// Period, when > 0, reschedules the task at At+Period after run.
	Period time.Duration
}

type taskHeap []*Task

func (h taskHeap) Len() int           { return len(h) }
func (h taskHeap) Less(i, j int) bool { return h[i].At.Before(h[j].At) }
func (h taskHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *taskHeap) Push(x any)        { *h = append(*h, x.(*Task)) }
func (h *taskHeap) Pop() any {
	old := *h
	n := len(old)
	t := old[n-1]
	old[n-1] = nil
	*h = old[:n-1]
	return t
}

const maxQueuedTasks = 256

var (
	ErrStopped   = errors.New("scheduler: stopped")
	ErrQueueFull = errors.New("scheduler: queue full")
)

// Scheduler runs due tasks on a single goroutine.
type Scheduler struct {
	mu      sync.Mutex
	tasks   taskHeap
	byID    map[string]*Task
	wake    chan struct{}
	stop    chan struct{}
	done    chan struct{}
	ctx     context.Context
	cancel  context.CancelFunc
	nextID  int
	stopped bool
	started bool
	// maxConcurrent bounds task goroutines (bounded worker pool, §10).
	sem chan struct{}
	wg  sync.WaitGroup
	now func() time.Time
}

// New creates a scheduler allowing up to maxConcurrent concurrent tasks.
func New(maxConcurrent int) *Scheduler {
	if maxConcurrent <= 0 {
		maxConcurrent = 8
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Scheduler{
		byID:   map[string]*Task{},
		wake:   make(chan struct{}, 1),
		stop:   make(chan struct{}),
		done:   make(chan struct{}),
		ctx:    ctx,
		cancel: cancel,
		sem:    make(chan struct{}, maxConcurrent),
		now:    time.Now,
	}
}

// Start launches the scheduling loop.
func (s *Scheduler) Start() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.started && !s.stopped {
		s.started = true
		go s.loop()
	}
}

// Schedule registers fn to run at time t. Returns a task id.
func (s *Scheduler) Schedule(t time.Time, fn func(context.Context)) (string, error) {
	return s.schedule(Task{At: t, Fn: fn})
}

// ScheduleIn registers fn after delay d.
func (s *Scheduler) ScheduleIn(d time.Duration, fn func(context.Context)) (string, error) {
	return s.schedule(Task{At: s.now().Add(d), Fn: fn})
}

// SchedulePeriodic registers fn at first run time t, then every period.
func (s *Scheduler) SchedulePeriodic(t time.Time, period time.Duration, fn func(context.Context)) (string, error) {
	return s.schedule(Task{At: t, Period: period, Fn: fn})
}

func (s *Scheduler) schedule(t Task) (string, error) {
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return "", ErrStopped
	}
	if len(s.tasks) >= maxQueuedTasks {
		s.mu.Unlock()
		return "", ErrQueueFull
	}
	if t.Fn == nil {
		s.mu.Unlock()
		return "", errors.New("scheduler: nil task callback")
	}
	s.nextID++
	t.ID = fmt.Sprintf("task-%d", s.nextID)
	task := &t
	heap.Push(&s.tasks, task)
	s.byID[t.ID] = task
	s.mu.Unlock()
	s.signal()
	return t.ID, nil
}

// Cancel removes a pending task; reports whether it was pending.
func (s *Scheduler) Cancel(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.byID[id]
	if !ok {
		return false
	}
	for i, x := range s.tasks {
		if x == t {
			heap.Remove(&s.tasks, i)
			break
		}
	}
	delete(s.byID, id)
	s.signal()
	return true
}

// Len reports pending task count (dashboard).
func (s *Scheduler) Len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.tasks)
}

// Stop terminates the loop and waits for in-flight tasks (bounded by
// their own contexts).
func (s *Scheduler) Stop() {
	s.mu.Lock()
	if !s.stopped {
		s.stopped = true
		close(s.stop)
		s.cancel()
		if !s.started {
			close(s.done)
		}
	}
	s.mu.Unlock()
	<-s.done
	s.wg.Wait()
}

func (s *Scheduler) signal() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// loop: one goroutine, one timer — reset only when the earliest deadline
// changes (event-driven, §10).
func (s *Scheduler) loop() {
	defer close(s.done)
	timer := time.NewTimer(time.Hour)
	timer.Stop()
	defer timer.Stop()
	for {
		var deadline <-chan time.Time
		s.mu.Lock()
		if len(s.tasks) > 0 && len(s.sem) < cap(s.sem) {
			timer.Reset(max(0, s.tasks[0].At.Sub(s.now())))
			deadline = timer.C
		}
		s.mu.Unlock()
		select {
		case <-s.stop:
			return
		case <-s.wake:
			timer.Stop()
		case <-deadline:
			s.runDue()
		}
	}
}

func (s *Scheduler) runDue() {
	now := s.now()
	for len(s.sem) < cap(s.sem) {
		s.mu.Lock()
		if s.stopped || len(s.tasks) == 0 || s.tasks[0].At.After(now) {
			s.mu.Unlock()
			return
		}
		t := heap.Pop(&s.tasks).(*Task)
		if t.Period <= 0 {
			delete(s.byID, t.ID)
		} else {
			t.At = now.Add(t.Period)
			heap.Push(&s.tasks, t)
		}
		s.sem <- struct{}{}
		fn := t.Fn
		s.mu.Unlock()

		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			defer func() {
				_ = recover()
				<-s.sem
				s.signal()
			}()
			fn(s.ctx)
		}()
	}
}

// --- Token bucket --------------------------------------------------------

// ErrRateLimited is returned when the wait exceeds ctx.
var ErrRateLimited = errors.New("scheduler: rate limit wait cancelled")

// Bucket is a classic token bucket (§9): O(1) per reservation, timer-based
// waiting (no polling loop).
type Bucket struct {
	mu     sync.Mutex
	rate   float64 // tokens per second
	burst  float64
	tokens float64
	last   time.Time
	now    func() time.Time
}

// NewBucket creates a bucket for tokensPerMinute with burst equal to
// half a minute of tokens (minimum 100).
func NewBucket(tokensPerMinute int) *Bucket {
	rate := float64(tokensPerMinute) / 60.0
	burst := rate * 30
	if tokensPerMinute > 0 && burst < 100 {
		burst = 100
	}
	return newBucket(rate, burst)
}

// NewRequestBucket paces requests without accumulating a burst while idle.
func NewRequestBucket(requestsPerMinute int) *Bucket {
	return newBucket(float64(requestsPerMinute)/60, 1)
}

func newBucket(rate, burst float64) *Bucket {
	return &Bucket{rate: rate, burst: burst, tokens: burst, now: time.Now, last: time.Now()}
}

// Allow consumes n tokens immediately if available.
func (b *Bucket) Allow(n int) bool {
	if b == nil || b.rate <= 0 {
		return true
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.refill()
	if b.tokens >= float64(n) {
		b.tokens -= float64(n)
		return true
	}
	return false
}

// Wait blocks until n tokens are available or ctx is done. Sleep duration
// is computed exactly — no busy-wait (§10).
func (b *Bucket) Wait(ctx context.Context, n int) error {
	if b == nil || b.rate <= 0 {
		return nil
	}
	if float64(n) > b.burst {
		return fmt.Errorf("scheduler: request estimate %d exceeds token burst %.0f", n, b.burst)
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		b.mu.Lock()
		b.refill()
		if b.tokens >= float64(n) {
			b.tokens -= float64(n)
			b.mu.Unlock()
			return nil
		}
		need := float64(n) - b.tokens
		wait := time.Duration(need / b.rate * float64(time.Second))
		b.mu.Unlock()
		if wait < time.Millisecond {
			wait = time.Millisecond
		}
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return fmt.Errorf("%w: %v", ErrRateLimited, ctx.Err())
		case <-t.C:
		}
	}
}

func (b *Bucket) refill() {
	now := b.now()
	elapsed := now.Sub(b.last).Seconds()
	if elapsed <= 0 {
		return
	}
	b.last = now
	b.tokens += elapsed * b.rate
	if b.tokens > b.burst {
		b.tokens = b.burst
	}
}

// --- Backoff --------------------------------------------------------------

// Backoff computes exponential delay with full jitter for retry n
// (0-based): min(cap, base*2^n) then randomised in [d/2, d].
func Backoff(n int, base, cap time.Duration) time.Duration {
	if base <= 0 {
		base = 250 * time.Millisecond
	}
	if cap <= 0 {
		cap = 8 * time.Second
	}
	d := base << uint(n)
	if d <= 0 || d > cap {
		d = cap
	}
	// full-ish jitter: [d/2, d]
	var rb [8]byte
	_, _ = rand.Read(rb[:])
	frac := mrand.New(mrand.NewSource(int64(rb[0])<<56 | 1)).Float64()
	half := d / 2
	return half + time.Duration(frac*float64(half))
}
