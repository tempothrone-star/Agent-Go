// Package config loads and validates the JSON configuration schema
// (documented in docs/configuration.md). Every knob has a conservative
// default so a missing file yields a working, safe agent.
package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/tempothrone-star/Agent-Go/internal/providers"
)

// Config is the root configuration document.
type Config struct {
	// Provider is the default endpoint name; Model the default model.
	Provider string `json:"provider"`
	Model    string `json:"model"`

	// Providers maps endpoint name -> wire spec (lazy-built on use).
	Providers map[string]providers.EndpointSpec `json:"providers"`

	Context  ContextConfig  `json:"context"`
	Limits   LimitsConfig   `json:"limits"`
	Memory   MemoryConfig   `json:"memory"`
	Monitor  MonitorConfig  `json:"monitor"`
	Security SecurityConfig `json:"security"`

	// Theme is "dark" or "light" (UI preference).
	Theme string `json:"theme"`
	// ModulesDir overrides the default module search directory.
	ModulesDir string `json:"modules_dir,omitempty"`
}

// ContextConfig controls prompt assembly (§8).
type ContextConfig struct {
	// BudgetTokens is the total prompt budget per request.
	BudgetTokens int `json:"budget_tokens"`
	// SummaryTriggerRatio: when history exceeds ratio*budget, assemble a
	// summary of the oldest part (originals stay in storage).
	SummaryTriggerRatio float64 `json:"summary_trigger_ratio"`
	// EnablePromptCaching marks stable prefixes where the provider
	// supports it (Anthropic cache_control).
	EnablePromptCaching bool `json:"enable_prompt_caching"`
	// RecallLimit caps long-term memory entries injected per turn.
	RecallLimit int `json:"recall_limit"`
}

// LimitsConfig bounds one turn's resource/API consumption (§4, §10).
type LimitsConfig struct {
	MaxTurnSeconds  int `json:"max_turn_seconds"`
	MaxIterations   int `json:"max_iterations"`
	MaxOutputTokens int `json:"max_output_tokens"`
	MaxRetries      int `json:"max_retries"`
	// APITokensPerMinute is the provider-facing token bucket rate.
	APITokensPerMinute int `json:"api_tokens_per_minute"`
	// MaxModuleMs bounds one native/wasm module invocation.
	MaxModuleMs int `json:"max_module_ms"`
}

// MemoryConfig controls layered memory (§7).
type MemoryConfig struct {
	Enabled         bool `json:"enabled"`
	SemanticEnabled bool `json:"semantic_enabled"` // optional embeddings (off by default)
	// RetentionDays: 0 = keep episodes forever; else soft-delete older.
	RetentionDays int `json:"retention_days"`
	// WorkingCacheBytes bounds the in-memory working set.
	WorkingCacheBytes int `json:"working_cache_bytes"`
}

// MonitorConfig controls sampling cadence (§12).
type MonitorConfig struct {
	ActiveIntervalMs int `json:"active_interval_ms"`
	IdleIntervalMs   int `json:"idle_interval_ms"`
}

// SecurityConfig is the grant source of truth (§11). It is written only
// by the user/config — never by model output.
type SecurityConfig struct {
	// ApprovalMode: "prompt" (ask on sensitive ops), "deny" (headless
	// default: deny everything not auto-allowed), "allow" (trusted local
	// automation; audited anyway).
	ApprovalMode string `json:"approval_mode"`
	// AutoAllow lists action patterns granted without prompting
	// (e.g. "module.invoke:math"). Deny always wins.
	AutoAllow []string `json:"auto_allow,omitempty"`
	// Deny lists action patterns that are never permitted, regardless of
	// any other setting (e.g. "exec", "net.fetch").
	Deny []string `json:"deny,omitempty"`
	// AuditEnabled toggles persistent audit logging.
	AuditEnabled bool `json:"audit_enabled"`
}

// Home resolves the data directory: $AGENTGO_HOME, else ~/.agentgo.
func Home() (string, error) {
	if v := os.Getenv("AGENTGO_HOME"); v != "" {
		return filepath.Abs(v)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("config: home dir: %w", err)
	}
	return filepath.Join(home, ".agentgo"), nil
}

// Default returns the built-in configuration.
func Default() *Config {
	boolTrue := true
	return &Config{
		Provider: "openai",
		Model:    "gpt-4o-mini",
		Providers: map[string]providers.EndpointSpec{
			"openai":     {Kind: "openai", BaseURL: "https://api.openai.com/v1", APIKeyEnv: "OPENAI_API_KEY", StreamUsage: &boolTrue},
			"anthropic":  {Kind: "anthropic", BaseURL: "https://api.anthropic.com", APIKeyEnv: "ANTHROPIC_API_KEY", Models: []string{"claude-sonnet-4-5", "claude-haiku-4-5"}},
			"gemini":     {Kind: "gemini", BaseURL: "https://generativelanguage.googleapis.com", APIKeyEnv: "GEMINI_API_KEY", Models: []string{"gemini-2.5-flash", "gemini-2.5-pro"}},
			"openrouter": {Kind: "openai", BaseURL: "https://openrouter.ai/api/v1", APIKeyEnv: "OPENROUTER_API_KEY"},
			"ollama":     {Kind: "openai", BaseURL: "http://127.0.0.1:11434/v1", Models: []string{}},
			"lmstudio":   {Kind: "openai", BaseURL: "http://127.0.0.1:1234/v1"},
		},
		Context: ContextConfig{
			BudgetTokens:        8192,
			SummaryTriggerRatio: 0.75,
			EnablePromptCaching: true,
			RecallLimit:         8,
		},
		Limits: LimitsConfig{
			MaxTurnSeconds:     120,
			MaxIterations:      8,
			MaxOutputTokens:    4096,
			MaxRetries:         4,
			APITokensPerMinute: 60000,
			MaxModuleMs:        5000,
		},
		Memory: MemoryConfig{
			Enabled:           true,
			SemanticEnabled:   false,
			RetentionDays:     0,
			WorkingCacheBytes: 4 << 20,
		},
		Monitor: MonitorConfig{ActiveIntervalMs: 2000, IdleIntervalMs: 10000},
		Security: SecurityConfig{
			ApprovalMode: "prompt",
			AuditEnabled: true,
			Deny:         []string{"exec", "fs.write", "net.fetch"},
		},
		Theme: "dark",
	}
}

// Path returns the config file path for home.
func Path(home string) string { return filepath.Join(home, "config.json") }

// Load reads the config from home, applying defaults for missing fields.
// A missing file returns the defaults (first-run friendly).
func Load(home string) (*Config, error) {
	cfg := Default()
	b, err := os.ReadFile(Path(home))
	if err != nil {
		if os.IsNotExist(err) {
			return cfg, nil
		}
		return nil, fmt.Errorf("config: read: %w", err)
	}
	if err := json.Unmarshal(b, cfg); err != nil {
		return nil, fmt.Errorf("config: parse %s: %w", Path(home), err)
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return cfg, nil
}

// Save writes the config atomically with 0600 (it may reference secrets).
func (c *Config) Save(home string) error {
	if err := os.MkdirAll(home, 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	tmp := Path(home) + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, Path(home))
}

// Validate checks invariants; invalid configs never reach the engine.
func (c *Config) Validate() error {
	switch c.Security.ApprovalMode {
	case "prompt", "deny", "allow":
	default:
		return fmt.Errorf("config: security.approval_mode must be prompt|deny|allow, got %q", c.Security.ApprovalMode)
	}
	if c.Context.BudgetTokens < 512 || c.Context.BudgetTokens > 262144 {
		return fmt.Errorf("config: context.budget_tokens must be 512..262144")
	}
	if c.Limits.MaxIterations < 1 || c.Limits.MaxIterations > 100 {
		return fmt.Errorf("config: limits.max_iterations must be 1..100")
	}
	if c.Limits.MaxTurnSeconds < 1 || c.Limits.MaxTurnSeconds > 3600 {
		return fmt.Errorf("config: limits.max_turn_seconds must be 1..3600")
	}
	if c.Limits.MaxOutputTokens < 1 || c.Limits.MaxOutputTokens > 65536 ||
		c.Limits.MaxModuleMs < 1 || c.Limits.MaxModuleMs > 60000 ||
		c.Limits.MaxRetries < 0 || c.Limits.MaxRetries > 10 ||
		c.Limits.APITokensPerMinute < 0 {
		return fmt.Errorf("config: invalid output, module time, retry, or rate limit")
	}
	if c.Context.RecallLimit < 0 || c.Context.RecallLimit > 200 ||
		c.Context.SummaryTriggerRatio < 0 || c.Context.SummaryTriggerRatio > 1 ||
		c.Memory.RetentionDays < 0 || c.Memory.RetentionDays > 36500 ||
		c.Monitor.ActiveIntervalMs < 100 || c.Monitor.IdleIntervalMs < 100 {
		return fmt.Errorf("config: invalid recall, summary, retention, or monitoring setting")
	}

	if c.Theme != "dark" && c.Theme != "light" && c.Theme != "" {
		return fmt.Errorf("config: theme must be dark|light")
	}
	return nil
}

// TurnTimeout returns the per-turn duration bound.
func (c *Config) TurnTimeout() time.Duration {
	return time.Duration(c.Limits.MaxTurnSeconds) * time.Second
}

// ModuleTimeout returns the per-module invocation bound.
func (c *Config) ModuleTimeout() time.Duration {
	ms := c.Limits.MaxModuleMs
	if ms <= 0 {
		ms = 5000
	}
	return time.Duration(ms) * time.Millisecond
}
