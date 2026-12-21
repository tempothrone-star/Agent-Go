package modules

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/imports/wasi_snapshot_preview1"
	"github.com/tetratelabs/wazero/sys"
)

const (
	wasmCacheSize = 4
	wasmIdleTTL   = time.Minute
)

type wasmKey struct {
	id, hash string
	pages    uint32
}

type cachedModule struct {
	rt       wazero.Runtime
	compiled wazero.CompiledModule
	inUse    int
	idle     *time.Timer
}

// wasmHost caches compiled code, with fresh guest memory and stdio per call.
type wasmHost struct {
	mu      sync.Mutex
	modules map[wasmKey]*cachedModule
	closed  bool
}

func newWASMHost() *wasmHost {
	return &wasmHost{modules: make(map[wasmKey]*cachedModule)}
}

func (h *wasmHost) acquire(ctx context.Context, dir string, m Manifest, key wasmKey) (*cachedModule, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if h.closed {
		return nil, errors.New("modules: WASM host closed")
	}
	if entry := h.modules[key]; entry != nil {
		if entry.idle != nil {
			entry.idle.Stop()
			entry.idle = nil
		}
		entry.inUse++
		return entry, nil
	}
	if len(h.modules) >= wasmCacheSize {
		for oldKey, entry := range h.modules {
			if entry.inUse == 0 {
				entry.idle.Stop()
				delete(h.modules, oldKey)
				_ = entry.rt.Close(ctx)
				break
			}
		}
		if len(h.modules) >= wasmCacheSize {
			return nil, errors.New("modules: WASM capacity reached")
		}
	}

	data, err := m.verifiedArtifact(dir)
	if err != nil {
		return nil, err
	}
	rt := wazero.NewRuntimeWithConfig(ctx, wazero.NewRuntimeConfig().
		WithMemoryLimitPages(key.pages).WithCloseOnContextDone(true))
	if _, err := wasi_snapshot_preview1.Instantiate(ctx, rt); err != nil {
		_ = rt.Close(ctx)
		return nil, fmt.Errorf("modules: WASI init: %w", err)
	}
	compiled, err := rt.CompileModule(ctx, data)
	if err != nil {
		_ = rt.Close(ctx)
		return nil, fmt.Errorf("modules: compile %s: %w", m.ID, err)
	}
	entry := &cachedModule{rt: rt, compiled: compiled, inUse: 1}
	h.modules[key] = entry
	return entry, nil
}

func (h *wasmHost) release(key wasmKey, entry *cachedModule) {
	h.mu.Lock()
	defer h.mu.Unlock()
	entry.inUse--
	if h.closed || entry.inUse != 0 {
		return
	}
	var timer *time.Timer
	timer = time.AfterFunc(wasmIdleTTL, func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.modules[key] == entry && entry.inUse == 0 && entry.idle == timer {
			delete(h.modules, key)
			_ = entry.rt.Close(context.Background())
		}
	})
	entry.idle = timer
}

// capWriter retains only the configured number of bytes.
type capWriter struct {
	buf       bytes.Buffer
	max       int
	truncated bool
}

func (w *capWriter) Write(p []byte) (int, error) {
	n := min(len(p), w.max-w.buf.Len())
	_, _ = w.buf.Write(p[:n])
	w.truncated = w.truncated || n < len(p)
	return len(p), nil
}

func (h *wasmHost) invokeWasm(ctx context.Context, dir string, m Manifest, input []byte) ([]byte, error) {
	pages := uint32(m.Limits.MemoryBytes / 65536)
	if m.Limits.MemoryBytes == 0 {
		pages = 1024
	}
	if pages == 0 {
		return nil, errors.New("modules: WASM memory budget is smaller than one page")
	}
	key := wasmKey{id: m.ID, hash: strings.ToLower(m.SHA256), pages: pages}
	entry, err := h.acquire(ctx, dir, m, key)
	if err != nil {
		return nil, err
	}
	defer h.release(key, entry)

	maxBytes := int(m.Limits.MaxOutputBytes)
	if maxBytes == 0 {
		maxBytes = 1 << 20
	}
	out, stderr := &capWriter{max: maxBytes}, &capWriter{max: 4096}
	cfg := wazero.NewModuleConfig().WithName("").
		WithStdin(bytes.NewReader(input)).WithStdout(out).WithStderr(stderr).
		WithArgs("agentgo-module")
	mod, err := entry.rt.InstantiateModule(ctx, entry.compiled, cfg)
	if err != nil {
		var exit *sys.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 0 {
			return nil, fmt.Errorf("modules: WASI invocation: %w (%s)", err, stderr.buf.String())
		}
	}
	if mod != nil {
		_ = mod.Close(ctx)
	}
	if out.truncated || !json.Valid(out.buf.Bytes()) {
		return nil, errors.New("modules: WASI output exceeds its byte limit or is invalid JSON")
	}
	return out.buf.Bytes(), nil
}

func (h *wasmHost) loaded() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.modules)
}

func (h *wasmHost) close(ctx context.Context) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.closed = true
	var firstErr error
	for key, entry := range h.modules {
		if entry.idle != nil {
			entry.idle.Stop()
		}
		if err := entry.rt.Close(ctx); err != nil && firstErr == nil {
			firstErr = err
		}
		delete(h.modules, key)
	}
	return firstErr
}
