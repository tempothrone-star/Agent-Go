package modules_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	mathmod "github.com/tempothrone-star/Agent-Go/modules/native/math"

	"github.com/tempothrone-star/Agent-Go/internal/modules"
)

func TestToolNameFor(t *testing.T) {
	cases := []struct{ moduleID, fn, want string }{
		{"math", "statistics", "math_statistics"},
		{"my-module", "run_it", "my-module_run_it"},
	}
	for _, c := range cases {
		if got := modules.ToolNameFor(c.moduleID, c.fn); got != c.want {
			t.Errorf("modules.ToolNameFor(%q,%q) = %q, want %q", c.moduleID, c.fn, got, c.want)
		}
	}
	// Unsafe characters are sanitized; length is capped at 64.
	long := modules.ToolNameFor("x", strings.Repeat("a", 100))
	if len(long) > 64 {
		t.Fatalf("name length %d > 64", len(long))
	}
}

func TestNativeMathExecute(t *testing.T) {
	r := modules.New(modules.Options{DefaultWallMS: 1000})
	if err := r.RegisterNative(mathmod.Module()); err != nil {
		t.Fatal(err)
	}
	res, err := r.Execute(context.Background(), "math", "statistics", []byte(`{"values":[1,2,3,4]}`))
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if res.Kind != "native" {
		t.Fatalf("kind = %q", res.Kind)
	}
	var out struct {
		Mean float64 `json:"mean"`
		Sum  float64 `json:"sum"`
	}
	if err := json.Unmarshal(res.Output, &out); err != nil {
		t.Fatalf("output not JSON: %s (%v)", res.Output, err)
	}
	if out.Mean != 2.5 || out.Sum != 10 {
		t.Fatalf("stats wrong: %+v", out)
	}
}

func TestExecuteRejectsBadInput(t *testing.T) {
	r := modules.New(modules.Options{DefaultWallMS: 1000})
	_ = r.RegisterNative(mathmod.Module())
	if _, err := r.Execute(context.Background(), "math", "statistics", []byte(`[1,2]`)); err == nil {
		t.Fatal("non-object input must be rejected")
	}
	if _, err := r.Execute(context.Background(), "math", "nope", []byte(`{}`)); err == nil {
		t.Fatal("undeclared function must be rejected")
	}
	if _, err := r.Execute(context.Background(), "missing", "x", []byte(`{}`)); err == nil {
		t.Fatal("unknown module must be rejected")
	}
}

// TestWasmWordCount builds and runs the real sandboxed WASI module.
// The artifact is produced by scripts/wasm.sh (kept out of git).
func TestWasmWordCount(t *testing.T) {
	if raceEnabled {
		t.Skip("wazero compile under -race exceeds the module wall budget; covered by normal runs")
	}
	repoWasm := filepath.Join("..", "..", "modules", "wasm")
	if _, err := os.Stat(filepath.Join(repoWasm, "wordcount", "manifest.json")); err != nil {
		t.Skip("wordcount module not present")
	}
	dir := t.TempDir()
	// Copy the module so tamper tests don't touch the repo.
	src := filepath.Join(repoWasm, "wordcount")
	dst := filepath.Join(dir, "wordcount")
	if err := copyDir(src, dst); err != nil {
		t.Skipf("copy: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dst, "module.wasm")); err != nil {
		t.Skip("module.wasm not built (run scripts/wasm.sh)")
	}

	r := modules.New(modules.Options{DefaultWallMS: 5000})
	defer r.Close(context.Background())
	if err := r.ScanWasm(dir); err != nil {
		t.Fatalf("scan: %v", err)
	}
	// wasm modules are default-disabled (least privilege, §11).
	if err := r.SetEnabled("wordcount", true); err != nil {
		t.Fatalf("enable: %v", err)
	}
	res, err := r.Execute(context.Background(), "wordcount", "word_count",
		[]byte(`{"text":"one two two three"}`))
	if err != nil {
		t.Fatalf("wasm execute: %v", err)
	}
	if res.Kind != "wasm" {
		t.Fatalf("kind = %q", res.Kind)
	}
	var out struct {
		Words       int `json:"words"`
		UniqueWords int `json:"unique_words"`
	}
	if err := json.Unmarshal(res.Output, &out); err != nil {
		t.Fatalf("output: %s (%v)", res.Output, err)
	}
	if out.Words != 4 || out.UniqueWords != 3 {
		t.Fatalf("word count wrong: %+v", out)
	}

	// An artifact change between enablement and first compile must fail closed.
	r2 := modules.New(modules.Options{DefaultWallMS: 3000})
	defer r2.Close(context.Background())
	if err := r2.ScanWasm(dir); err != nil {
		t.Fatal(err)
	}
	if err := r2.SetEnabled("wordcount", true); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dst, "module.wasm"), []byte("not wasm"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := r2.Execute(context.Background(), "wordcount", "word_count", []byte(`{"text":"x"}`)); err == nil ||
		!strings.Contains(err.Error(), "integrity") {
		t.Fatalf("expected an integrity error, got %v", err)
	}
}

func copyDir(src, dst string) error {
	return filepath.Walk(src, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if info.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(target, b, 0o644)
	})
}
