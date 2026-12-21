// Package benchmarks contains end-to-end measurements of framework
// overhead against a mocked LLM endpoint. Numbers are recorded in
// docs/benchmarks/ after each run; never fabricate results.
package benchmarks

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/tempothrone-star/Agent-Go/internal/config"
	"github.com/tempothrone-star/Agent-Go/internal/core"
	"github.com/tempothrone-star/Agent-Go/internal/events"
	"github.com/tempothrone-star/Agent-Go/internal/memory"
	"github.com/tempothrone-star/Agent-Go/internal/modules"
	"github.com/tempothrone-star/Agent-Go/internal/providers"
	"github.com/tempothrone-star/Agent-Go/internal/scheduler"
	"github.com/tempothrone-star/Agent-Go/internal/security"
	"github.com/tempothrone-star/Agent-Go/internal/storage"
)

const mockBody = `data: {"choices":[{"index":0,"delta":{"content":"mock reply "}}]}

data: {"choices":[{"index":0,"delta":{"content":"streamed."},"finish_reason":"stop"}]}

data: {"choices":[],"usage":{"prompt_tokens":42,"completion_tokens":17}}

data: [DONE]

`

func mockLLM(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/event-stream")
	io.Copy(io.Discard, r.Body)
	fmt.Fprint(w, mockBody)
}

// BenchmarkDirectSSECall measures the raw HTTP+SSE round trip with no
// framework involved — the baseline for overhead subtraction.
func BenchmarkDirectSSECall(b *testing.B) {
	srv := httptest.NewServer(http.HandlerFunc(mockLLM))
	defer srv.Close()
	payload := []byte(`{"model":"m","stream":true,"messages":[{"role":"user","content":"hi"}]}`)
	client := &http.Client{}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		resp, err := client.Post(srv.URL+"/chat/completions", "application/json", bytes.NewReader(payload))
		if err != nil {
			b.Fatal(err)
		}
		// Drain SSE like a minimal client.
		buf := make([]byte, 4096)
		for {
			if _, err := resp.Body.Read(buf); err != nil {
				break
			}
		}
		resp.Body.Close()
	}
}

// BenchmarkEngineTurn measures a full engine turn: assembly, provider
// stream, event bus, session persistence, usage accounting.
func BenchmarkEngineTurn(b *testing.B) {
	srv := httptest.NewServer(http.HandlerFunc(mockLLM))
	defer srv.Close()

	cfg := config.Default()
	cfg.Provider = "mock"
	cfg.Model = "bench"
	cfg.Security.ApprovalMode = "deny"

	store, err := storage.Open(filepath.Join(b.TempDir(), "b.db"))
	if err != nil {
		b.Fatal(err)
	}
	defer store.Close()

	reg := providers.NewRegistry(func(string) (string, error) { return "", nil })
	if err := reg.Register("mock", providers.EndpointSpec{Kind: "openai", BaseURL: srv.URL, APIKey: "k"}); err != nil {
		b.Fatal(err)
	}
	reg.SetDefault("mock")

	engine := core.New(core.Deps{
		Cfg: cfg, Store: store, Providers: reg,
		Modules: modules.New(modules.Options{DefaultWallMS: 1000}),
		Memory:  memory.NewManager(store, cfg.Memory),
		Bus:     events.NewBus(64),
		Gate:    security.NewGate(security.NewPolicy(cfg.Security), nil, security.NewAuditor(store)),
		Bucket:  scheduler.NewBucket(1_000_000),
		Auditor: security.NewAuditor(store),
	})

	ctx := context.Background()
	// Warm one turn (session creation, WAL files).
	if res := engine.RunTurn(ctx, core.TurnRequest{Input: "warmup"}); res.Err != nil {
		b.Fatal(res.Err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res := engine.RunTurn(ctx, core.TurnRequest{Input: "ping"})
		if res.Err != nil {
			b.Fatal(res.Err)
		}
	}
}

// BenchmarkEngineTurnNoPersist isolates event/assembly overhead from
// SQLite by reusing one session (append cost remains — documents the
// persistence floor).
func BenchmarkEngineTurnJSON(b *testing.B) {
	// Sanity: ensure JSON marshalling of results stays cheap.
	type result struct {
		SessionID string `json:"session_id"`
		Output    string `json:"output"`
		Tokens    int    `json:"tokens"`
	}
	r := result{SessionID: "0123456789abcdef", Output: "hello world", Tokens: 59}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := json.Marshal(r); err != nil {
			b.Fatal(err)
		}
	}
}
