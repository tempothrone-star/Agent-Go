package modules_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	mathmod "github.com/tempothrone-star/Agent-Go/modules/native/math"

	"github.com/tempothrone-star/Agent-Go/internal/modules"
)

// Native module invocation (in-process, no sandbox).
func BenchmarkNativeStatistics(b *testing.B) {
	r := modules.New(modules.Options{DefaultWallMS: 1000})
	if err := r.RegisterNative(mathmod.Module()); err != nil {
		b.Fatal(err)
	}
	input := []byte(`{"values":[1,2,3,4,5,6,7,8,9,10]}`)
	ctx := context.Background()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := r.Execute(ctx, "math", "statistics", input); err != nil {
			b.Fatal(err)
		}
	}
}

// WASI module invocation through wazero (fresh instance per call when
// instance reuse is off — the default, safest configuration).
func BenchmarkWasmWordCount(b *testing.B) {
	src := filepath.Join("..", "..", "modules", "wasm")
	if _, err := os.Stat(filepath.Join(src, "wordcount", "module.wasm")); err != nil {
		b.Skip("module.wasm not built (run scripts/wasm.sh)")
	}
	dir := b.TempDir()
	copyWasmModule(b, src, dir)
	r := modules.New(modules.Options{DefaultWallMS: 10000})
	if err := r.ScanWasm(dir); err != nil {
		b.Fatal(err)
	}
	if err := r.SetEnabled("wordcount", true); err != nil {
		b.Fatal(err)
	}
	input := []byte(`{"text":"the quick brown fox jumps over the lazy dog again and again"}`)
	ctx := context.Background()
	// Warm the compile cache.
	if _, err := r.Execute(ctx, "wordcount", "word_count", input); err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := r.Execute(ctx, "wordcount", "word_count", input); err != nil {
			b.Fatal(err)
		}
	}
}

func copyWasmModule(b *testing.B, srcRoot, dstRoot string) {
	b.Helper()
	src := filepath.Join(srcRoot, "wordcount")
	dst := filepath.Join(dstRoot, "wordcount")
	if err := os.MkdirAll(dst, 0o755); err != nil {
		b.Fatal(err)
	}
	for _, name := range []string{"manifest.json", "module.wasm"} {
		data, err := os.ReadFile(filepath.Join(src, name))
		if err != nil {
			b.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dst, name), data, 0o644); err != nil {
			b.Fatal(err)
		}
	}
}
