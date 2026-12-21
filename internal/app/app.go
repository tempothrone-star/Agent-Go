// Package app is the composition root: it wires config, storage, bus,
// providers, modules, memory, security, monitoring and the engine into
// one object used by every front-end (headless, TUI, GUI). All internal
// communication is direct function calls (D1) — this package contains no
// HTTP server and no IPC.
package app

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/tempothrone-star/Agent-Go/internal/config"
	"github.com/tempothrone-star/Agent-Go/internal/core"
	"github.com/tempothrone-star/Agent-Go/internal/events"
	"github.com/tempothrone-star/Agent-Go/internal/memory"
	"github.com/tempothrone-star/Agent-Go/internal/modules"
	"github.com/tempothrone-star/Agent-Go/internal/providers"
	"github.com/tempothrone-star/Agent-Go/internal/resources"
	"github.com/tempothrone-star/Agent-Go/internal/scheduler"
	"github.com/tempothrone-star/Agent-Go/internal/security"
	"github.com/tempothrone-star/Agent-Go/internal/storage"

	nathmod "github.com/tempothrone-star/Agent-Go/modules/native/data"
	natmath "github.com/tempothrone-star/Agent-Go/modules/native/math"
	nattext "github.com/tempothrone-star/Agent-Go/modules/native/text"
)

// Options parameterises Open.
type Options struct {
	// Home overrides the data directory ("" = config.Home()).
	Home string
	// ApprovalMode overrides config security.approval_mode
	// ("prompt" | "deny" | "allow").
	ApprovalMode string
	// StartMonitor=false skips the sampling goroutine (tests).
	StartMonitor bool
}

// App is the assembled application.
type App struct {
	Home      string
	Cfg       *config.Config
	Store     *storage.Store
	Bus       *events.Bus
	Providers *providers.Registry
	Modules   *modules.Registry
	Memory    *memory.Manager
	Gate      *security.Gate
	Auditor   *security.Auditor
	Creds     security.CredentialStore
	Monitor   *resources.Monitor
	Bucket    *scheduler.Bucket
	Engine    *core.Engine

	dbPath string
}

// Open builds the application: config load, storage migration, registry
// population (lazy — nothing talks to a provider yet), monitor start.
func Open(opts Options) (*App, error) {
	home := opts.Home
	if home == "" {
		var err error
		home, err = config.Home()
		if err != nil {
			return nil, err
		}
	}
	if err := os.MkdirAll(home, 0o700); err != nil {
		return nil, fmt.Errorf("app: home: %w", err)
	}

	cfg, err := config.Load(home)
	if err != nil {
		return nil, err
	}
	if opts.ApprovalMode != "" {
		cfg.Security.ApprovalMode = opts.ApprovalMode
		if err := cfg.Validate(); err != nil {
			return nil, err
		}
	}

	dbPath := filepath.Join(home, "agentgo.db")
	store, err := storage.Open(dbPath)
	if err != nil {
		return nil, err
	}

	bus := events.NewBus(512)

	// Credentials: OS keyring with protected-file fallback.
	creds := security.NewCredentialStore(home)
	provReg := providers.NewRegistry(func(ref string) (string, error) {
		return creds.Get(ref)
	})
	provReg.SetDefault(cfg.Provider)
	for name, spec := range cfg.Providers {
		if err := provReg.Register(name, spec); err != nil {
			_ = store.Close()
			return nil, err
		}
	}

	// Modules: builtins (native, on by default) + scanned wasm dir.
	modDir := cfg.ModulesDir
	if modDir == "" {
		modDir = filepath.Join(home, "modules")
	}
	mods := modules.New(modules.Options{
		Dir:           modDir,
		DefaultWallMS: int64(cfg.Limits.MaxModuleMs),
		Store:         store,
	})
	for _, m := range []modules.NativeModule{natmath.Module(), nattext.Module(), nathmod.Module()} {
		if err := mods.RegisterNative(m); err != nil {
			_ = store.Close()
			return nil, fmt.Errorf("app: builtin module: %w", err)
		}
	}
	if err := mods.ScanWasm(modDir); err != nil {
		// Non-fatal: scan errors are recorded per module.
		fmt.Fprintf(os.Stderr, "app: wasm scan: %v\n", err)
	}
	// Also scan repo-local modules/wasm during development.
	if devDir := os.Getenv("AGENTGO_WASM_DIR"); devDir != "" {
		_ = mods.ScanWasm(devDir)
	}

	mem := memory.NewManager(store, cfg.Memory)
	if _, err := mem.ApplyRetention(); err != nil {
		slog.Warn("episode retention failed", "error", err)
	}
	auditor := security.NewAuditor(store)
	if !cfg.Security.AuditEnabled {
		auditor = nil
	}
	policy := security.NewPolicy(cfg.Security)
	gate := security.NewGate(policy, nil, auditor)

	// Monitor gauges reference the engine; declared first and wired below
	// (var, not :=) to keep construction order acyclic.
	var engine *core.Engine
	monitor := resources.New(bus, resources.Config{
		ActiveInterval: time.Duration(cfg.Monitor.ActiveIntervalMs) * time.Millisecond,
		IdleInterval:   time.Duration(cfg.Monitor.IdleIntervalMs) * time.Millisecond,
	}, resources.External{
		DBBytes:    func() uint64 { return uint64(store.FileSize()) },
		CacheBytes: func() uint64 { return uint64(mem.WorkingUsed()) },
		ActiveTurns: func() int {
			if engine != nil {
				return engine.ActiveTurns()
			}
			return 0
		},
		LoadedModules: func() int { n, _, _ := mods.Stats(); return n },
	})

	bucket := scheduler.NewBucket(cfg.Limits.APITokensPerMinute)

	engine = core.New(core.Deps{
		Cfg: cfg, Store: store, Providers: provReg, Modules: mods,
		Memory: mem, Bus: bus, Gate: gate, Monitor: monitor,
		Bucket: bucket, Auditor: auditor,
	})

	if opts.StartMonitor {
		monitor.Start()
	}

	return &App{
		Home: home, Cfg: cfg, Store: store, Bus: bus, Providers: provReg,
		Modules: mods, Memory: mem, Gate: gate, Auditor: auditor, Creds: creds,
		Monitor: monitor, Bucket: bucket, Engine: engine, dbPath: dbPath,
	}, nil
}

// SetApprover attaches the front-end's approval UI (TUI prompt, CLI
// policy). Call before running turns.
func (a *App) SetApprover(ap security.Approver) { a.Gate.SetApprover(ap) }

// Close releases resources in reverse order.
func (a *App) Close(ctx context.Context) error {
	if a.Monitor != nil {
		a.Monitor.Stop()
	}
	var firstErr error
	if a.Modules != nil {
		if err := a.Modules.Close(ctx); err != nil {
			firstErr = err
		}
	}
	if a.Store != nil {
		if err := a.Store.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}
