package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDefaultsValid(t *testing.T) {
	cfg := Default()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("defaults must validate: %v", err)
	}
	if cfg.Provider == "" || cfg.Model == "" {
		t.Fatal("defaults need provider and model")
	}
	if len(cfg.Providers) < 5 {
		t.Fatalf("expected built-in provider specs, got %d", len(cfg.Providers))
	}
}

func TestLoadMergeAndValidate(t *testing.T) {
	home := t.TempDir()
	// No file: defaults.
	cfg, err := Load(home)
	if err != nil {
		t.Fatalf("load empty home: %v", err)
	}
	if cfg.Context.BudgetTokens != 8192 {
		t.Fatalf("default budget = %d", cfg.Context.BudgetTokens)
	}
	// Write overrides; defaults for other keys must survive the merge.
	raw := `{
		"provider": "ollama",
		"security": {"approval_mode": "deny", "deny": ["exec"]},
		"providers": {"ollama": {"kind": "openai", "base_url": "http://127.0.0.1:11434/v1"}}
	}`
	if err := os.WriteFile(Path(home), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err = Load(home)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.Provider != "ollama" || cfg.Security.ApprovalMode != "deny" {
		t.Fatalf("overrides not applied: %+v", cfg)
	}
	if cfg.Context.BudgetTokens != 8192 {
		t.Fatal("unrelated defaults lost during merge")
	}
	if _, ok := cfg.Providers["openai"]; !ok {
		t.Fatal("built-in provider spec lost during merge")
	}
}

func TestValidationRejectsBadValues(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*Config)
	}{
		{"approval mode", func(c *Config) { c.Security.ApprovalMode = "auto" }},
		{"budget too small", func(c *Config) { c.Context.BudgetTokens = 128 }},
		{"iterations zero", func(c *Config) { c.Limits.MaxIterations = 0 }},
		{"iterations huge", func(c *Config) { c.Limits.MaxIterations = 1000 }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := Default()
			tc.mutate(cfg)
			if err := cfg.Validate(); err == nil {
				t.Fatalf("expected validation error for %s", tc.name)
			}
		})
	}
}

func TestHomeEnv(t *testing.T) {
	want := filepath.Join(t.TempDir(), "data")
	t.Setenv("AGENTGO_HOME", want)
	got, err := Home()
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("Home() = %q, want %q", got, want)
	}
}
