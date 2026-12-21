package modules

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/tempothrone-star/Agent-Go/internal/providers"
	"github.com/tempothrone-star/Agent-Go/internal/storage"
)

// NativeFunc is a linked-in module implementation. It must be
// deterministic and side-effect free (no fs/net/exec — enforced by
// simply not offering those capabilities to native code paths; audit
// catches misuse in review).
type NativeFunc func(ctx context.Context, input []byte) ([]byte, error)

// NativeModule bundles a manifest with its Go implementations.
type NativeModule struct {
	Manifest Manifest
	Funcs    map[string]NativeFunc
}

// Options configures a registry.
type Options struct {
	// Dir is the wasm module search root (each subdir = one module).
	Dir string
	// DefaultWallMS applies when the manifest sets no WallMS.
	DefaultWallMS int64
	// Store persists enablement (optional; memory-only without it).
	Store *storage.Store
}

// Info is the registry view shown in module management UIs.
type Info struct {
	Manifest
	Enabled   bool     `json:"enabled"`
	Broken    string   `json:"broken,omitempty"` // integrity/validation error
	Functions []string `json:"functions"`
	Source    string   `json:"source"` // "native" | "wasm:<path>"
}

// Result is one execution outcome.
type Result struct {
	Output   []byte
	Duration time.Duration
	Kind     string // "native" | "wasm"
}

// Registry tracks native + wasm modules and dispatches invocations.
// It is safe for concurrent use.
type Registry struct {
	mu        sync.Mutex
	opts      Options
	native    map[string]*NativeModule
	manifest  map[string]Manifest
	dirs      map[string]string // module id -> artifact dir
	broken    map[string]string // module id -> error
	enabled   map[string]bool
	persisted map[[2]string]storage.ModuleStateRow
	// toolName -> (module, function) reverse lookup for provider calls.
	toolIndex map[string][2]string
	// stats
	activeCalls int
	invokeCount uint64
	host        *wasmHost
}

// New creates an empty registry.
func New(opts Options) *Registry {
	if opts.DefaultWallMS <= 0 {
		opts.DefaultWallMS = 5000
	}
	r := &Registry{
		opts:      opts,
		native:    map[string]*NativeModule{},
		manifest:  map[string]Manifest{},
		dirs:      map[string]string{},
		broken:    map[string]string{},
		enabled:   map[string]bool{},
		toolIndex: map[string][2]string{},
		persisted: map[[2]string]storage.ModuleStateRow{},
		host:      newWASMHost(),
	}
	r.loadPersisted()
	return r
}

// RegisterNative adds a linked-in module (validated).
func (r *Registry) RegisterNative(m NativeModule) error {
	if err := m.Manifest.Validate(); err != nil {
		return err
	}
	if m.Manifest.Kind != "native" {
		return fmt.Errorf("modules: RegisterNative on kind=%q for %s", m.Manifest.Kind, m.Manifest.ID)
	}
	for _, f := range m.Manifest.Functions {
		if _, ok := m.Funcs[f.Name]; !ok {
			return fmt.Errorf("modules: %s declares function %q without implementation", m.Manifest.ID, f.Name)
		}
	}
	for name := range m.Funcs {
		found := false
		for _, f := range m.Manifest.Functions {
			if f.Name == name {
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("modules: %s implements %q not declared in manifest", m.Manifest.ID, name)
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.native[m.Manifest.ID] = &m
	r.manifest[m.Manifest.ID] = m.Manifest
	state, found := r.persisted[[2]string{m.Manifest.ID, m.Manifest.Version}]
	r.enabled[m.Manifest.ID] = !found || state.Enabled
	r.reindexLocked()
	return nil
}

// ScanWasm discovers manifests without loading the artifacts. Enablement and
// compilation verify the artifact digest.
func (r *Registry) ScanWasm(dir string) error {
	if dir == "" {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("modules: scan %s: %w", dir, err)
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		sub := filepath.Join(dir, e.Name())
		m, _, err := LoadManifest(sub)
		if err != nil {
			// A broken manifest does not abort the whole scan; record it.
			r.mu.Lock()
			r.broken["dir:"+e.Name()] = err.Error()
			r.mu.Unlock()
			continue
		}
		if m.Kind != "wasm" {
			continue
		}
		r.mu.Lock()
		if _, exists := r.manifest[m.ID]; exists {
			r.broken["dir:"+e.Name()] = "duplicate module ID: " + m.ID
			r.mu.Unlock()
			continue
		}
		r.manifest[m.ID] = m
		r.dirs[m.ID] = sub
		state := r.persisted[[2]string{m.ID, m.Version}]
		r.enabled[m.ID] = state.Enabled && strings.EqualFold(state.SHA256, m.SHA256)
		r.mu.Unlock()
	}
	r.mu.Lock()
	r.reindexLocked()
	r.mu.Unlock()
	return nil
}

func (r *Registry) loadPersisted() {
	if r.opts.Store == nil {
		return
	}
	states, err := r.opts.Store.ModuleStates()
	if err != nil {
		return
	}
	for _, s := range states {
		r.persisted[[2]string{s.ID, s.Version}] = s
	}
}

// reindexLocked rebuilds the tool-name index (call with mu held).
func (r *Registry) reindexLocked() {
	r.toolIndex = map[string][2]string{}
	for id, m := range r.manifest {
		for _, f := range m.Functions {
			name := ToolNameFor(id, f.Name)
			if _, exists := r.toolIndex[name]; exists {
				r.toolIndex[name] = [2]string{}
			} else {
				r.toolIndex[name] = [2]string{id, f.Name}
			}
		}
	}
}

var nonToolChar = regexp.MustCompile(`[^a-zA-Z0-9_-]`)

// ToolNameFor maps (module, function) to a provider-safe tool name
// (OpenAI/Anthropic allow [a-zA-Z0-9_-]{1,64}).
func ToolNameFor(moduleID, fn string) string {
	raw := moduleID + "_" + fn
	name := nonToolChar.ReplaceAllString(raw, "_")
	if len(name) > 64 {
		name = name[:64]
	}
	return name
}

// ResolveToolName reverses ToolNameFor.
func (r *Registry) ResolveToolName(tool string) (moduleID, fn string, ok bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	v, ok := r.toolIndex[tool]
	if !ok || v[0] == "" || !r.enabled[v[0]] {
		return "", "", false
	}
	return v[0], v[1], true
}

// List returns all known modules sorted by id (bounded by what's
// installed — never loads artifacts).
func (r *Registry) List() []Info {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]Info, 0, len(r.manifest))
	for id, m := range r.manifest {
		info := Info{
			Manifest: m,
			Enabled:  r.enabled[id],
			Broken:   r.broken[id],
			Source:   m.Kind,
		}
		if d, ok := r.dirs[id]; ok {
			info.Source = "wasm:" + d
		}
		for _, f := range m.Functions {
			info.Functions = append(info.Functions, f.Name)
		}
		sort.Strings(info.Functions)
		out = append(out, info)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// SetEnabled toggles a module and persists the decision (user action —
// the engine audits it; model output has no path to this method without
// going through the approval gate).
func (r *Registry) SetEnabled(id string, on bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	m, ok := r.manifest[id]
	if !ok {
		return fmt.Errorf("modules: unknown module %q", id)
	}
	if on && m.Kind == "wasm" {
		if _, err := m.verifiedArtifact(r.dirs[id]); err != nil {
			return err
		}
	}
	state := storage.ModuleStateRow{ID: id, Version: m.Version, Enabled: on, SHA256: m.SHA256}
	if r.opts.Store != nil {
		if err := r.opts.Store.UpsertModuleState(state); err != nil {
			return err
		}
	}
	r.persisted[[2]string{id, m.Version}] = state
	r.enabled[id] = on
	return nil
}

// Enabled reports enablement.
func (r *Registry) Enabled(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.enabled[id]
}

// ToolSpecs returns provider tool declarations for enabled, non-broken
// modules only — installed-but-disabled modules cost zero prompt tokens.
func (r *Registry) ToolSpecs() []providers.ToolSpec {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []providers.ToolSpec
	ids := make([]string, 0, len(r.manifest))
	for id := range r.manifest {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		if !r.enabled[id] {
			continue
		}
		if _, bad := r.broken[id]; bad {
			continue
		}
		m := r.manifest[id]
		for _, f := range m.Functions {
			name := ToolNameFor(id, f.Name)
			if r.toolIndex[name][0] != id {
				continue
			}
			out = append(out, providers.ToolSpec{
				Name:        name,
				Description: fmt.Sprintf("[%s] %s", m.ID, f.Description),
				Parameters:  f.Parameters,
			})
		}
	}
	return out
}

// Stats reports live concurrency counters for the dashboard.
func (r *Registry) Stats() (loaded, active int, invocations uint64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.native) + r.host.loaded(), r.activeCalls, r.invokeCount
}

// Execute runs one module function with integrity, enablement, input
// validation and resource limits enforced here — the single execution
// choke point (§6, §11).
func (r *Registry) Execute(ctx context.Context, moduleID, fn string, input []byte) (Result, error) {
	r.mu.Lock()
	m, ok := r.manifest[moduleID]
	if !ok {
		r.mu.Unlock()
		return Result{}, fmt.Errorf("modules: unknown module %q", moduleID)
	}
	if !r.enabled[moduleID] {
		r.mu.Unlock()
		return Result{}, fmt.Errorf("modules: %s is disabled", moduleID)
	}
	if reason, bad := r.broken[moduleID]; bad {
		r.mu.Unlock()
		return Result{}, fmt.Errorf("modules: %s is broken: %s", moduleID, reason)
	}
	var impl NativeFunc
	var isNative bool
	if nm, ok := r.native[moduleID]; ok {
		impl = nm.Funcs[fn]
		isNative = true
	}
	dir := r.dirs[moduleID]
	r.activeCalls++
	r.invokeCount++
	r.mu.Unlock()

	defer func() {
		r.mu.Lock()
		r.activeCalls--
		r.mu.Unlock()
	}()

	// Function must be declared.
	var function *Function
	for i := range m.Functions {
		if m.Functions[i].Name == fn {
			function = &m.Functions[i]
			break
		}
	}
	if function == nil {
		return Result{}, fmt.Errorf("modules: %s does not declare function %q", moduleID, fn)
	}

	if len(input) > 1<<20 {
		return Result{}, fmt.Errorf("modules: input exceeds 1 MiB")
	}
	// Input validation: must be a JSON object (schemas are object-based).
	trimmed := strings.TrimSpace(string(input))
	if trimmed == "" {
		trimmed = "{}"
	}
	args := []byte(trimmed)
	if err := function.input.validate(args); err != nil {
		return Result{}, fmt.Errorf("modules: input for %s.%s: %w", moduleID, fn, err)
	}

	// Wall-clock budget: manifest overrides config default.
	wall := time.Duration(r.opts.DefaultWallMS) * time.Millisecond
	if m.Limits.WallMS > 0 {
		wall = min(wall, time.Duration(m.Limits.WallMS)*time.Millisecond)
	}
	ictx, cancel := context.WithTimeout(ctx, wall)
	defer cancel()

	start := time.Now()
	if isNative {
		out, err := impl(ictx, args)
		if err != nil {
			return Result{}, fmt.Errorf("modules: %s.%s: %w", moduleID, fn, err)
		}
		capBytes := m.Limits.MaxOutputBytes
		if capBytes == 0 {
			capBytes = 1 << 20
		}
		if ctx.Err() != nil {
			return Result{}, ctx.Err()
		}
		if int64(len(out)) > capBytes {
			return Result{}, fmt.Errorf("modules: output exceeds byte limit")
		}
		if err := function.output.validate(out); err != nil {
			return Result{}, fmt.Errorf("modules: invalid output from %s.%s: %w", moduleID, fn, err)
		}
		return Result{Output: out, Duration: time.Since(start), Kind: "native"}, nil
	}

	// wasm path
	if dir == "" {
		return Result{}, fmt.Errorf("modules: %s has no artifact directory", moduleID)
	}
	out, err := r.host.invokeWasm(ictx, dir, m, args)
	if err != nil {
		return Result{}, err
	}
	if err := function.output.validate(out); err != nil {
		return Result{}, fmt.Errorf("modules: invalid output from %s.%s: %w", moduleID, fn, err)
	}
	return Result{Output: out, Duration: time.Since(start), Kind: "wasm"}, nil
}

// Close releases the wasm runtime.
func (r *Registry) Close(ctx context.Context) error {
	return r.host.close(ctx)
}
