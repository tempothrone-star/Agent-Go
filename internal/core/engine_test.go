package core

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tempothrone-star/Agent-Go/internal/config"
	"github.com/tempothrone-star/Agent-Go/internal/events"
	"github.com/tempothrone-star/Agent-Go/internal/memory"
	"github.com/tempothrone-star/Agent-Go/internal/modules"
	"github.com/tempothrone-star/Agent-Go/internal/providers"
	"github.com/tempothrone-star/Agent-Go/internal/scheduler"
	"github.com/tempothrone-star/Agent-Go/internal/security"
	"github.com/tempothrone-star/Agent-Go/internal/storage"
	mathmod "github.com/tempothrone-star/Agent-Go/modules/native/math"
)

type engineFixture struct {
	engine *Engine
	store  *storage.Store
	bus    *events.Bus
	server *httptest.Server
	cfg    *config.Config
}

// newEngine wires a full engine against an httptest OpenAI-compatible
// endpoint whose handler is provided by the test.
func newEngine(t *testing.T, handler http.HandlerFunc, mutate func(*config.Config)) *engineFixture {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	cfg := config.Default()
	cfg.Provider = "mock"
	cfg.Model = "test-model"
	cfg.Security.ApprovalMode = "deny"
	if mutate != nil {
		mutate(cfg)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}

	store, err := storage.Open(filepath.Join(t.TempDir(), "e.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })

	reg := providers.NewRegistry(func(ref string) (string, error) { return "", nil })
	if err := reg.Register("mock", providers.EndpointSpec{
		Kind: "openai", BaseURL: srv.URL, APIKey: "test",
	}); err != nil {
		t.Fatal(err)
	}
	reg.SetDefault("mock")

	mods := modules.New(modules.Options{DefaultWallMS: 1000})
	if err := mods.RegisterNative(mathmod.Module()); err != nil {
		t.Fatal(err)
	}

	mem := memory.NewManager(store, cfg.Memory)
	policy := security.NewPolicy(cfg.Security)
	gate := security.NewGate(policy, nil, security.NewAuditor(store))
	bus := events.NewBus(64)
	bucket := scheduler.NewBucket(1_000_000)

	engine := New(Deps{
		Cfg: cfg, Store: store, Providers: reg, Modules: mods,
		Memory: mem, Bus: bus, Gate: gate, Bucket: bucket,
		Auditor: security.NewAuditor(store),
	})
	return &engineFixture{engine: engine, store: store, bus: bus, server: srv, cfg: cfg}
}

func sse(w http.ResponseWriter, lines ...string) {
	w.Header().Set("Content-Type", "text/event-stream")
	for _, l := range lines {
		fmt.Fprint(w, "data: "+l+"\n\n")
	}
	fmt.Fprint(w, "data: [DONE]\n\n")
}

func TestEngineStreamsTurnAndPersists(t *testing.T) {
	fx := newEngine(t, func(w http.ResponseWriter, r *http.Request) {
		sse(w,
			`{"choices":[{"index":0,"delta":{"content":"Hello "}}]}`,
			`{"choices":[{"index":0,"delta":{"content":"world"},"finish_reason":"stop"}]}`,
			`{"choices":[],"usage":{"prompt_tokens":10,"completion_tokens":4}}`,
		)
	}, nil)

	res := fx.engine.RunTurn(context.Background(), TurnRequest{Input: "hi"})
	if res.Err != nil {
		t.Fatalf("turn: %v", res.Err)
	}
	if res.Output != "Hello world" {
		t.Fatalf("output = %q", res.Output)
	}
	if res.PromptTokens != 10 || res.CompletionTokens != 4 {
		t.Fatalf("tokens = %d/%d", res.PromptTokens, res.CompletionTokens)
	}
	if res.SessionID == "" {
		t.Fatal("no session created")
	}

	// Persisted: session + user + assistant messages.
	msgs, err := fx.store.Messages(res.SessionID, 10, 0, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 2 || msgs[0].Role != "user" || msgs[1].Role != "assistant" {
		t.Fatalf("messages = %+v", msgs)
	}
	if msgs[1].PromptTokens != 10 || msgs[1].CompletionTokens != 4 {
		t.Fatalf("usage not persisted: %+v", msgs[1])
	}

	// Streaming events were published.
	if !containsKind(fx.bus.History(), events.KindTextDelta) {
		t.Fatal("no text.delta events published")
	}
}

func containsKind(evs []events.Event, k events.Kind) bool {
	for _, e := range evs {
		if e.Kind == k {
			return true
		}
	}
	return false
}

func TestEngineToolLoopDenied(t *testing.T) {
	call := 0
	fx := newEngine(t, func(w http.ResponseWriter, r *http.Request) {
		call++
		if call == 1 {
			sse(w,
				`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"c1","type":"function","function":{"name":"math_statistics","arguments":"{\"values\":[1,2,3]}"}}]},"finish_reason":"tool_calls"}]}`,
			)
			return
		}
		sse(w,
			`{"choices":[{"index":0,"delta":{"content":"done"},"finish_reason":"stop"}]}`,
			`{"choices":[],"usage":{"prompt_tokens":20,"completion_tokens":9}}`,
		)
	}, nil) // approval deny

	res := fx.engine.RunTurn(context.Background(), TurnRequest{Input: "stats"})
	if res.Err != nil {
		t.Fatalf("turn: %v", res.Err)
	}
	if res.Iterations != 2 {
		t.Fatalf("iterations = %d, want 2", res.Iterations)
	}
	if res.Output != "done" {
		t.Fatalf("output = %q", res.Output)
	}

	msgs, err := fx.store.Messages(res.SessionID, 20, 0, false)
	if err != nil {
		t.Fatal(err)
	}
	var sawTool bool
	for _, m := range msgs {
		if m.Role == "tool" {
			sawTool = true
			if !strings.Contains(m.Content, "permission denied") {
				t.Fatalf("tool result = %q, want denial", m.Content)
			}
		}
	}
	if !sawTool {
		t.Fatal("no tool result persisted")
	}
}

func TestEngineToolLoopExecutesWhenAllowed(t *testing.T) {
	call := 0
	fx := newEngine(t, func(w http.ResponseWriter, r *http.Request) {
		call++
		if call == 1 {
			sse(w,
				`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"c1","type":"function","function":{"name":"math_statistics","arguments":"{\"values\":[2,4,6]}"}}]},"finish_reason":"tool_calls"}]}`,
			)
			return
		}
		sse(w,
			`{"choices":[{"index":0,"delta":{"content":"mean is 4"},"finish_reason":"stop"}]}`,
			`{"choices":[],"usage":{"prompt_tokens":20,"completion_tokens":5}}`,
		)
	}, func(c *config.Config) {
		// Explicit least-privilege grant instead of blanket allow.
		c.Security.AutoAllow = []string{"module.invoke:math"}
	})

	res := fx.engine.RunTurn(context.Background(), TurnRequest{Input: "stats"})
	if res.Err != nil {
		t.Fatalf("turn: %v", res.Err)
	}
	msgs, _ := fx.store.Messages(res.SessionID, 20, 0, false)
	var toolOut string
	for _, m := range msgs {
		if m.Role == "tool" {
			toolOut = m.Content
		}
	}
	var stats struct {
		Mean float64 `json:"mean"`
	}
	if err := json.Unmarshal([]byte(toolOut), &stats); err != nil {
		t.Fatalf("tool output not JSON: %q (%v)", toolOut, err)
	}
	if stats.Mean != 4 {
		t.Fatalf("mean = %v, want 4 (module must have executed)", stats.Mean)
	}
}

func TestEngineRetryOn429(t *testing.T) {
	attempts := 0
	fx := newEngine(t, func(w http.ResponseWriter, r *http.Request) {
		attempts++
		if attempts < 3 {
			w.WriteHeader(http.StatusTooManyRequests)
			fmt.Fprint(w, `{"error":{"message":"rate limited"}}`)
			return
		}
		sse(w,
			`{"choices":[{"index":0,"delta":{"content":"ok"},"finish_reason":"stop"}]}`,
			`{"choices":[],"usage":{"prompt_tokens":3,"completion_tokens":1}}`,
		)
	}, func(c *config.Config) {
		c.Limits.MaxRetries = 3
	})

	res := fx.engine.RunTurn(context.Background(), TurnRequest{Input: "retry"})
	if res.Err != nil {
		t.Fatalf("turn after retries: %v", res.Err)
	}
	if res.Output != "ok" {
		t.Fatalf("output = %q", res.Output)
	}
	if attempts != 3 {
		t.Fatalf("attempts = %d, want 3", attempts)
	}
}

func TestEngineCancellation(t *testing.T) {
	fx := newEngine(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `data: {"choices":[{"index":0,"delta":{"content":"partial "}}]}`+"\n\n")
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		// Heartbeats: detect the client's cancellation promptly (a
		// blocked handler would otherwise never notice the closed conn).
		tick := time.NewTicker(100 * time.Millisecond)
		defer tick.Stop()
		deadline := time.After(5 * time.Second)
		for {
			select {
			case <-r.Context().Done():
				return
			case <-deadline:
				return
			case <-tick.C:
				if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
					return
				}
				if f, ok := w.(http.Flusher); ok {
					f.Flush()
				}
			}
		}
	}, nil)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan TurnResult, 1)
	go func() {
		done <- fx.engine.RunTurn(ctx, TurnRequest{Input: "slow"})
	}()
	// Give the stream a moment to start, then cancel.
	time.Sleep(150 * time.Millisecond)
	cancel()

	select {
	case res := <-done:
		if res.Err != nil {
			t.Fatalf("cancelled turn must not be an error: %v", res.Err)
		}
		if !res.Cancelled {
			t.Fatal("res.Cancelled not set")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("turn did not return after cancellation")
	}
}

func TestEngineSessionContinuity(t *testing.T) {
	fx := newEngine(t, func(w http.ResponseWriter, r *http.Request) {
		// Echo the last user message content length in the reply so we
		// can tell which turn this is.
		var req struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &req)
		n := len(req.Messages)
		sse(w,
			fmt.Sprintf(`{"choices":[{"index":0,"delta":{"content":"msgs=%d"},"finish_reason":"stop"}]}`, n),
			`{"choices":[],"usage":{"prompt_tokens":5,"completion_tokens":2}}`,
		)
	}, nil)

	r1 := fx.engine.RunTurn(context.Background(), TurnRequest{Input: "one"})
	if r1.Err != nil {
		t.Fatal(r1.Err)
	}
	r2 := fx.engine.RunTurn(context.Background(), TurnRequest{SessionID: r1.SessionID, Input: "two"})
	if r2.Err != nil {
		t.Fatal(r2.Err)
	}
	if r2.SessionID != r1.SessionID {
		t.Fatalf("session changed: %s -> %s", r1.SessionID, r2.SessionID)
	}
	// Turn 2 must carry history (system + user1 + assistant1 + user2 = 4+).
	if !strings.Contains(r2.Output, "msgs=4") && !strings.Contains(r2.Output, "msgs=5") {
		t.Fatalf("history not carried: %q", r2.Output)
	}
}

func TestEngineRetainsSessionModelAndDeliversAllOutputEvents(t *testing.T) {
	const chunks = 300
	fx := newEngine(t, func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Model string }
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Model != "switched-model" {
			http.Error(w, "unexpected model", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for i := 0; i < chunks; i++ {
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"x\"}}]}\n\n")
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}, nil)
	first := fx.engine.RunTurn(context.Background(), TurnRequest{Input: "hello", Model: "switched-model"})
	if first.Err != nil {
		t.Fatal(first.Err)
	}
	var seen int
	second := fx.engine.RunTurn(context.Background(), TurnRequest{
		SessionID: first.SessionID, Input: "continue",
		OnEvent: func(ev events.Event) {
			if ev.Kind == events.KindTextDelta {
				seen++
			}
		},
	})
	if second.Err != nil || seen != chunks || len(second.Output) != chunks {
		t.Fatalf("follow-up: %v, %d events, %d output bytes", second.Err, seen, len(second.Output))
	}
}
