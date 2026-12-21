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

// BenchmarkWasmWordCount measures the same request with and without cached
// compiled code. Each invocation uses a fresh guest instance.
func BenchmarkWasmWordCount(b *testing.B) {
	root := os.Getenv("AGENTGO_BENCH_WASM_DIR")
	if root == "" {
		root = filepath.Join("..", "..", "modules", "wasm")
	}
	if _, err := os.Stat(filepath.Join(root, "wordcount", "module.wasm")); err != nil {
		b.Fatal(err)
	}
	ctx := context.Background()
	input := []byte(`{"text":"the quick brown fox jumps over the lazy dog again and again"}`)
	open := func(b *testing.B) *modules.Registry {
		r := modules.New(modules.Options{DefaultWallMS: 30000})
		if err := r.ScanWasm(root); err != nil {
			b.Fatal(err)
		}
		if err := r.SetEnabled("wordcount", true); err != nil {
			b.Fatal(err)
		}
		return r
	}
	execute := func(b *testing.B, r *modules.Registry) {
		if _, err := r.Execute(ctx, "wordcount", "word_count", input); err != nil {
			b.Fatal(err)
		}
	}
	b.Run("warm", func(b *testing.B) {
		r := open(b)
		defer r.Close(ctx)
		execute(b, r)
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			execute(b, r)
		}
		b.StopTimer()
	})
	b.Run("cold", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			b.StopTimer()
			r := open(b)
			b.StartTimer()
			execute(b, r)
			b.StopTimer()
			if err := r.Close(ctx); err != nil {
				b.Fatal(err)
			}
		}
	})
}
