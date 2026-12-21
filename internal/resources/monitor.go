package resources

import (
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tempothrone-star/Agent-Go/internal/events"
)

// Sample is a point-in-time resource snapshot. It is an alias of the event
// payload so monitoring and UI share one type.
type Sample = events.ResourceSampleData

// External gauges are supplied by the owning subsystems so this package
// never imports core/storage/modules (avoids import cycles and keeps the
// monitor dependency-free).
type External struct {
	DBBytes       func() uint64
	CacheBytes    func() uint64
	QueueDepth    func() int
	ActiveTurns   func() int
	LoadedModules func() int
	WASMMemBytes  func() uint64
}

// Config controls sampling cadence.
type Config struct {
	ActiveInterval time.Duration // during conversation activity
	IdleInterval   time.Duration // after sustained inactivity
	HistorySize    int           // retained samples for percentiles
	IdleAfterTicks int           // active ticks without activity -> idle
	CPUCount       float64       // for CPU percent; 0 = NumCPU
}

func (c *Config) withDefaults() Config {
	out := *c
	if out.ActiveInterval <= 0 {
		out.ActiveInterval = 2 * time.Second
	}
	if out.IdleInterval <= 0 {
		out.IdleInterval = 10 * time.Second
	}
	if out.HistorySize <= 0 {
		out.HistorySize = 120
	}
	if out.IdleAfterTicks <= 0 {
		out.IdleAfterTicks = 3
	}
	if out.CPUCount <= 0 {
		out.CPUCount = float64(runtime.NumCPU())
	}
	return out
}

// Monitor owns exactly one sampling goroutine (no busy-wait, no per-gauge
// goroutines). All readings are O(1) file reads or runtime counters.
type Monitor struct {
	cfg     Config
	bus     *events.Bus
	ext     External
	stop    chan struct{}
	done    chan struct{}
	started atomic.Bool
	stopped atomic.Bool

	activity atomic.Int64  // decremented implicitly by tick; bumped by RecordActivity
	lastCPU  atomic.Uint64 // combined utime+stime ticks

	latMs  *ring // provider latency ms
	tokens *ring // tokens per active minute (derived per tick)

	mu     sync.Mutex
	latest Sample
}

// New creates a monitor. Call Start to begin sampling.
func New(bus *events.Bus, cfg Config, ext External) *Monitor {
	return &Monitor{
		cfg:    cfg.withDefaults(),
		bus:    bus,
		ext:    ext,
		stop:   make(chan struct{}),
		done:   make(chan struct{}),
		latMs:  newRing(cfg.HistorySize),
		tokens: newRing(cfg.HistorySize),
	}
}

// RecordActivity resets the idle backoff (called by the engine on turns,
// module executions, user input).
func (m *Monitor) RecordActivity() { m.activity.Store(int64(m.cfg.IdleAfterTicks)) }

// RecordProviderLatency stores one completed provider round-trip in ms.
func (m *Monitor) RecordProviderLatency(ms float64) { m.latMs.push(ms) }

// RecordTokens accounts n tokens (prompt+completion) at time now.
func (m *Monitor) RecordTokens(n int) { m.tokens.push(float64(n)) }

// Start launches the sampling loop.
func (m *Monitor) Start() {
	if m.started.CompareAndSwap(false, true) {
		go m.loop()
	}
}

// Stop terminates the sampling loop and waits for it to exit.
func (m *Monitor) Stop() {
	if m.stopped.CompareAndSwap(false, true) {
		close(m.stop)
		// Only wait for the loop if it was actually started; otherwise
		// done never closes and Stop would deadlock (StartMonitor=false).
		if m.started.Load() {
			<-m.done
		}
	}
}

// Latest returns the most recent sample without touching /proc.
func (m *Monitor) Latest() Sample {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.latest
}

// ProviderP50Ms / ProviderP95Ms expose retained latency percentiles.
func (m *Monitor) ProviderP50Ms() float64 { return m.latMs.percentile(50) }
func (m *Monitor) ProviderP95Ms() float64 { return m.latMs.percentile(95) }

func (m *Monitor) loop() {
	defer close(m.done)
	interval := m.cfg.ActiveInterval
	timer := time.NewTimer(interval)
	defer timer.Stop()
	tick := 0
	for {
		select {
		case <-m.stop:
			return
		case <-timer.C:
			s := m.sample()
			m.mu.Lock()
			m.latest = s
			m.mu.Unlock()
			if m.bus != nil {
				m.bus.Publish(events.Event{Kind: events.KindResourceSample, Data: s})
			}
			// Adaptive cadence: stay fast while active, back off when idle.
			if m.activity.Load() > 0 {
				m.activity.Add(-1)
				interval = m.cfg.ActiveInterval
			} else {
				interval = m.cfg.IdleInterval
			}
			tick++
			timer.Reset(interval)
		}
	}
}

func (m *Monitor) sample() Sample {
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms) // brief stop-the-world; acceptable at >=1s cadence

	s := Sample{
		HeapAlloc:     ms.HeapAlloc,
		HeapSys:       ms.HeapSys,
		Goroutines:    runtime.NumGoroutine(),
		ActiveTurns:   gauge(m.ext.ActiveTurns),
		LoadedModules: gauge(m.ext.LoadedModules),
		WASMMemBytes:  gauge64(m.ext.WASMMemBytes),
		DBBytes:       gauge64(m.ext.DBBytes),
		CacheBytes:    gauge64(m.ext.CacheBytes),
		QueueDepth:    gauge(m.ext.QueueDepth),
		ProviderP50Ms: m.latMs.percentile(50),
		ProviderP95Ms: m.latMs.percentile(95),
	}
	if ms.NumGC > 0 {
		last := ms.PauseNs[(ms.NumGC+255)%256]
		s.GCPauseMs = float64(last) / 1e6
	}
	s.RSSBytes, s.PSSBytes = procMemory()
	s.CPUPercent = m.cpuPercent()
	s.TokensPerMin = m.tokenRate()
	return s
}

// cpuPercent computes CPU usage from /proc/self/stat deltas between
// samples: O(1). Returns 0 outside Linux.
func (m *Monitor) cpuPercent() float64 {
	total, ok := procCPUTime()
	if !ok {
		return 0
	}
	prev := m.lastCPU.Swap(total)
	if prev == 0 || total < prev {
		return 0
	}
	// Fields are USER_HZ ticks (typically 100). Divide the tick delta by
	// wall-clock elapsed time between samples, normalised by CPU count.
	now := time.Now()
	elapsed := now.Sub(m.lastSampleTime())
	m.lastSampleTimeAt(now)
	sec := elapsed.Seconds()
	if sec <= 0 {
		return 0
	}
	pct := float64(total-prev) / 100.0 / sec / m.cfg.CPUCount * 100.0
	if pct < 0 {
		pct = 0
	}
	return pct
}

func (m *Monitor) tokenRate() float64 {
	s := m.tokens.snapshot()
	if len(s) == 0 {
		return 0
	}
	var sum float64
	for _, v := range s {
		sum += v
	}
	return sum // samples are one per active tick (~1 min window at 2s*30)
}

// last sample timestamp for CPU delta (atomic micros).
var sampleTime atomic.Int64

func (m *Monitor) lastSampleTime() time.Time {
	v := sampleTime.Load()
	if v == 0 {
		return time.Now().Add(-m.cfg.ActiveInterval)
	}
	return time.UnixMicro(v)
}

func (m *Monitor) lastSampleTimeAt(t time.Time) { sampleTime.Store(t.UnixMicro()) }

// --- OS readers (Linux /proc; graceful fallback elsewhere) ---------------

// procMemory returns RSS and PSS in bytes. PSS comes from smaps_rollup when
// readable (best effort; falls back to RSS).
func procMemory() (rss, pss uint64) {
	if b, err := os.ReadFile("/proc/self/status"); err == nil {
		for _, line := range strings.Split(string(b), "\n") {
			if strings.HasPrefix(line, "VmRSS:") {
				rss = parseKB(line)
				break
			}
		}
	}
	if b, err := os.ReadFile("/proc/self/smaps_rollup"); err == nil {
		for _, line := range strings.Split(string(b), "\n") {
			if strings.HasPrefix(line, "Pss:") {
				pss = parseKB(line)
				break
			}
		}
	}
	if pss == 0 {
		pss = rss
	}
	return rss, pss
}

func parseKB(line string) uint64 {
	// "VmRSS:    12345 kB"
	f := strings.Fields(line)
	if len(f) < 2 {
		return 0
	}
	v, err := strconv.ParseUint(f[1], 10, 64)
	if err != nil {
		return 0
	}
	return v * 1024
}

// procCPUTime returns utime+stime in USER_HZ ticks (fields 14,15).
func procCPUTime() (total uint64, ok bool) {
	b, err := os.ReadFile("/proc/self/stat")
	if err != nil {
		return 0, false
	}
	// The comm field may contain spaces/parens: split after the last ')'.
	s := string(b)
	i := strings.LastIndexByte(s, ')')
	if i < 0 {
		return 0, false
	}
	fields := strings.Fields(s[i+1:])
	// After comm: state is fields[0]; utime is fields[11], stime fields[12].
	if len(fields) < 13 {
		return 0, false
	}
	u, err1 := strconv.ParseUint(fields[11], 10, 64)
	st, err2 := strconv.ParseUint(fields[12], 10, 64)
	if err1 != nil || err2 != nil {
		return 0, false
	}
	return u + st, true
}

// DBSizeFromFile returns the size of a file (e.g. the SQLite database and
// its WAL), used as an External gauge.
func DBSizeFromFile(paths ...string) func() uint64 {
	return func() uint64 {
		var total uint64
		for _, p := range paths {
			if fi, err := os.Stat(p); err == nil {
				total += uint64(fi.Size())
			}
		}
		return total
	}
}

func gauge(f func() int) int {
	if f == nil {
		return 0
	}
	return f()
}

func gauge64(f func() uint64) uint64 {
	if f == nil {
		return 0
	}
	return f()
}
