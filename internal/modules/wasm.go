package modules

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/imports/wasi_snapshot_preview1"
	"github.com/tetratelabs/wazero/sys"
)

// wasmHost owns wazero runtimes. Memory limits in wazero v1 are runtime-
// wide (WithMemoryLimitPages), so the host keeps one runtime per distinct
// memory-limit tier — modules with different manifest limits get true
// per-module caps; tiers share nothing but are few in practice.
//
// Sandbox: no filesystem preopens, no network, no env, stdout/stderr
// captured in-memory with a byte cap, wall time bounded by the invocation
// context (WithCloseOnContextDone).
type wasmHost struct {
	mu    sync.Mutex
	tiers map[uint32]*runtimeTier
	// reuse controls instance caching (benchmarked; default off).
	reuse     bool
	ttl       time.Duration
	instances map[string]*pooledInstance
	// stats for the resource dashboard.
	liveInstances int
}

type runtimeTier struct {
	rt       wazero.Runtime
	compiled map[string]wazero.CompiledModule // key: artifact path
}

type pooledInstance struct {
	mod      api.Module
	lastUsed time.Time
}

// defaultMemoryPages bounds modules that declare no memory limit:
// 64 MiB (1024 pages of 64 KiB).
const defaultMemoryPages uint32 = 1024

func newWASMHost(reuse bool, ttl time.Duration) *wasmHost {
	return &wasmHost{
		tiers:     map[uint32]*runtimeTier{},
		instances: map[string]*pooledInstance{},
		reuse:     reuse,
		ttl:       ttl,
	}
}

func pagesFor(limits ModuleLimits) uint32 {
	if limits.MemoryBytes <= 0 {
		return defaultMemoryPages
	}
	p := uint32((limits.MemoryBytes + 65535) / 65536)
	if p < 2 {
		p = 2
	}
	return p
}

// tier lazily creates (and initialises WASI on) the runtime for a memory
// limit tier.
func (h *wasmHost) tier(ctx context.Context, pages uint32) (*runtimeTier, error) {
	h.mu.Lock()
	if t, ok := h.tiers[pages]; ok {
		h.mu.Unlock()
		return t, nil
	}
	h.mu.Unlock()

	cfg := wazero.NewRuntimeConfig().
		WithCloseOnContextDone(true).
		WithMemoryLimitPages(pages)
	rt := wazero.NewRuntimeWithConfig(ctx, cfg)
	if _, err := wasi_snapshot_preview1.Instantiate(ctx, rt); err != nil {
		_ = rt.Close(ctx)
		return nil, fmt.Errorf("modules: wasi init: %w", err)
	}
	t := &runtimeTier{rt: rt, compiled: map[string]wazero.CompiledModule{}}

	h.mu.Lock()
	if existing, ok := h.tiers[pages]; ok {
		h.mu.Unlock()
		_ = rt.Close(ctx)
		return existing, nil
	}
	h.tiers[pages] = t
	h.mu.Unlock()
	return t, nil
}

// compile is handled inline in invokeWasm: a fast-path read of the
// per-tier cache, then CompileModule (O(file) once per tier).

// capWriter drops bytes beyond the cap instead of buffering unbounded
// output (resource-exhaustion protection, §11).
type capWriter struct {
	mu  sync.Mutex
	buf bytes.Buffer
	max int64
	n   int64
}

func (w *capWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.n += int64(len(p))
	if w.max <= 0 {
		return w.buf.Write(p)
	}
	room := w.max - int64(w.buf.Len())
	if room <= 0 {
		return len(p), nil // discard silently beyond cap
	}
	if int64(len(p)) > room {
		_, _ = w.buf.Write(p[:room])
		return len(p), nil
	}
	return w.buf.Write(p)
}

func (w *capWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.String()
}

func (w *capWriter) Total() int64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.n
}

// invokeWasm runs one JSON-in/JSON-out call. ctx must carry the
// wall-clock deadline.
func (h *wasmHost) invokeWasm(ctx context.Context, path string, limits ModuleLimits, input []byte) ([]byte, error) {
	pages := pagesFor(limits)
	tier, err := h.tier(ctx, pages)
	if err != nil {
		return nil, err
	}

	// Compile cache (per tier).
	compiled, err := func() (wazero.CompiledModule, error) {
		// fast path
		h.mu.Lock()
		if c, ok := tier.compiled[path]; ok {
			h.mu.Unlock()
			return c, nil
		}
		h.mu.Unlock()

		wasm, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("modules: read wasm %s: %w", path, err)
		}
		c, err := tier.rt.CompileModule(ctx, wasm)
		if err != nil {
			return nil, fmt.Errorf("modules: compile %s: %w", path, err)
		}
		h.mu.Lock()
		if existing, ok := tier.compiled[path]; ok {
			h.mu.Unlock()
			_ = c.Close(ctx)
			return existing, nil
		}
		tier.compiled[path] = c
		h.mu.Unlock()
		return c, nil
	}()
	if err != nil {
		return nil, err
	}

	outMax := limits.MaxOutputBytes
	if outMax <= 0 {
		outMax = 1 << 20 // 1 MiB default output cap
	}
	out := &capWriter{max: outMax}
	errOut := &capWriter{max: 64 << 10}

	mcfg := wazero.NewModuleConfig().
		WithStdout(out).
		WithStderr(errOut).
		WithStdin(bytes.NewReader(input)).
		WithSysWalltime().
		WithArgs("agentgo-module").
		WithStartFunctions("_start")

	mod, err := tier.rt.InstantiateModule(ctx, compiled, mcfg)
	if err != nil {
		// proc_exit(0) surfaces as *sys.ExitError with code 0: success.
		if ex, ok := err.(*sys.ExitError); ok && ex.ExitCode() == 0 {
			return finishInvoke(out, errOut)
		}
		return nil, fmt.Errorf("modules: instantiate: %w%s", err, stderrNote(errOut))
	}
	// For WASI command modules _start already ran to completion during
	// instantiation; Close releases the instance's resources.
	_ = mod.Close(ctx)

	h.mu.Lock()
	if h.liveInstances > 0 {
		h.liveInstances--
	}
	h.mu.Unlock()

	return finishInvoke(out, errOut)
}

func finishInvoke(out, errOut *capWriter) ([]byte, error) {
	if out.Total() == 0 {
		if errOut.Total() > 0 {
			return nil, fmt.Errorf("modules: module produced no output: %s", errOut.String())
		}
		return nil, fmt.Errorf("modules: module produced no output")
	}
	return []byte(out.String()), nil
}

func stderrNote(errOut *capWriter) string {
	if errOut.Total() == 0 {
		return ""
	}
	return " (stderr: " + errOut.String() + ")"
}

// stats returns live pooled-instance count.
func (h *wasmHost) stats() (instances int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.liveInstances
}

// close tears down all runtimes (tests, shutdown).
func (h *wasmHost) close(ctx context.Context) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	var firstErr error
	for pages, t := range h.tiers {
		if err := t.rt.Close(ctx); err != nil && firstErr == nil {
			firstErr = err
		}
		delete(h.tiers, pages)
	}
	h.instances = map[string]*pooledInstance{}
	h.liveInstances = 0
	return firstErr
}
