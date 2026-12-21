// Package resources implements lightweight resource monitoring: a single
// adaptive sampler goroutine that publishes bounded metrics without
// perturbing the workload it measures (objective §12).
package resources

import "sync"

// ring is a fixed-capacity float64 ring used for percentiles and
// sparklines. O(1) append, O(n) read with n = capacity.
type ring struct {
	mu   sync.Mutex
	buf  []float64
	pos  int
	size int // number of valid samples (<= cap)
}

func newRing(capacity int) *ring {
	if capacity <= 0 {
		capacity = 60
	}
	return &ring{buf: make([]float64, capacity)}
}

func (r *ring) push(v float64) {
	r.mu.Lock()
	r.buf[r.pos] = v
	r.pos = (r.pos + 1) % len(r.buf)
	if r.size < len(r.buf) {
		r.size++
	}
	r.mu.Unlock()
}

// snapshot returns samples oldest-first.
func (r *ring) snapshot() []float64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]float64, r.size)
	if r.size < len(r.buf) {
		copy(out, r.buf[:r.size])
		return out
	}
	n := len(r.buf)
	copy(out, r.buf[r.pos:])
	copy(out[n-r.pos:], r.buf[:r.pos])
	return out
}

// percentile returns the p-th percentile (0..100) of retained samples.
// Returns 0 when empty. Complexity O(n log n) on at most capacity items,
// executed on the sampling cadence only.
func (r *ring) percentile(p float64) float64 {
	s := r.snapshot()
	if len(s) == 0 {
		return 0
	}
	// insertion sort: capacity is small (<= a few hundred), avoids qsrt alloc.
	for i := 1; i < len(s); i++ {
		v := s[i]
		j := i - 1
		for j >= 0 && s[j] > v {
			s[j+1] = s[j]
			j--
		}
		s[j+1] = v
	}
	if p < 0 {
		p = 0
	}
	if p > 100 {
		p = 100
	}
	idx := int(p / 100 * float64(len(s)-1))
	return s[idx]
}

// latest returns the most recent sample (0 if empty).
func (r *ring) latest() float64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.size == 0 {
		return 0
	}
	i := (r.pos - 1 + len(r.buf)) % len(r.buf)
	return r.buf[i]
}
