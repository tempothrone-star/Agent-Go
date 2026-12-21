package providers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// reqBody decodes the body the provider sends.
type reqBody struct {
	Model    string          `json:"model"`
	Messages []any           `json:"messages"`
	Stream   bool            `json:"stream"`
	Tools    json.RawMessage `json:"tools,omitempty"`
}

func sseServer(t *testing.T, handler http.HandlerFunc) *httptest.Server {
	t.Helper()
	return httptest.NewServer(handler)
}

func TestOpenAIStreamTextAndUsage(t *testing.T) {
	srv := sseServer(t, func(w http.ResponseWriter, r *http.Request) {
		var req reqBody
		body, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(body, &req); err != nil {
			t.Errorf("bad request JSON: %v", err)
		}
		if !req.Stream {
			t.Errorf("stream not requested")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `data: {"choices":[{"index":0,"delta":{"content":"hel"}}]}`+"\n\n")
		fmt.Fprint(w, `data: {"choices":[{"index":0,"delta":{"content":"lo"},"finish_reason":"stop"}]}`+"\n\n")
		fmt.Fprint(w, `data: {"choices":[],"usage":{"prompt_tokens":11,"completion_tokens":5}}`+"\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	})
	defer srv.Close()

	p := NewOpenAI("mock", srv.URL, "test-key", nil)
	s, err := p.Stream(context.Background(), Request{Model: "m", Messages: []Message{{Role: RoleUser, Content: "hi"}}})
	if err != nil {
		t.Fatalf("stream: %v", err)
	}
	defer s.Close()

	var got string
	var usage *Usage
	for {
		d, err := s.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("next: %v", err)
		}
		switch d.Kind {
		case DeltaText:
			got += d.Text
		case DeltaUsage:
			usage = d.Usage
		}
	}
	if got != "hello" {
		t.Fatalf("text = %q", got)
	}
	if usage == nil || usage.PromptTokens != 11 || usage.CompletionTokens != 5 {
		t.Fatalf("usage = %+v", usage)
	}
}

func TestOpenAIToolCallAssembly(t *testing.T) {
	srv := sseServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		// Split tool-call arguments across chunks (OpenAI streams JSON fragments).
		fmt.Fprint(w, `data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"math_statistics","arguments":"{\"va"}}]}}]}`+"\n\n")
		fmt.Fprint(w, `data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"lues\":[1,2]}"}}]}}]}`+"\n\n")
		fmt.Fprint(w, `data: {"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`+"\n\n")
		fmt.Fprint(w, `data: {"choices":[],"usage":{"prompt_tokens":7,"completion_tokens":3}}`+"\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	})
	defer srv.Close()

	p := NewOpenAI("mock", srv.URL, "k", nil)
	s, err := p.Stream(context.Background(), Request{Model: "m"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	var tc *ToolCall
	var usage *Usage
	for {
		d, err := s.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("next: %v", err)
		}
		switch d.Kind {
		case DeltaToolCall:
			tc = d.ToolCall
		case DeltaUsage:
			usage = d.Usage
		}
	}
	if tc == nil {
		t.Fatal("no tool call emitted")
	}
	if tc.Name != "math_statistics" {
		t.Fatalf("name = %q", tc.Name)
	}
	var args struct {
		Values []float64 `json:"values"`
	}
	if err := json.Unmarshal([]byte(tc.Arguments), &args); err != nil {
		t.Fatalf("arguments not assembled: %q (%v)", tc.Arguments, err)
	}
	if len(args.Values) != 2 {
		t.Fatalf("values = %v", args.Values)
	}
	if usage == nil {
		t.Fatal("missing usage delta")
	}
}

func TestOpenAIRequiresCompletedStream(t *testing.T) {
	tests := []struct {
		name string
		data string
		want error
	}{
		{
			name: "truncated response",
			data: `{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"unfinished","function":{"name":"math_statistics","arguments":"{"}}]}}]}`,
			want: io.ErrUnexpectedEOF,
		},
		{
			name: "explicit finish without sentinel",
			data: `{"choices":[{"delta":{},"finish_reason":"stop"}]}`,
			want: io.EOF,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			stream := &openAIStream{
				name:    "mock",
				ctx:     context.Background(),
				sse:     newSSEReader(io.NopCloser(strings.NewReader("data: " + test.data + "\n\n"))),
				pending: map[int]*ToolCall{},
			}
			delta, err := stream.Next()
			if delta != nil || !errors.Is(err, test.want) {
				t.Fatalf("delta = %v, error = %v, want no delta and %v", delta, err, test.want)
			}
		})
	}
}

func TestOpenAIRejectsOutputLimitAndRedactsProviderErrors(t *testing.T) {
	const apiKey = "test-key-sentinel"
	srv := sseServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Header.Get("X-Test-Case") {
		case "http":
			w.WriteHeader(http.StatusUnauthorized)
			fmt.Fprint(w, "rejected credential "+apiKey)
		case "stream":
			fmt.Fprintf(w, "data: {\"error\":{\"message\":\"rejected credential %s\"}}\n\n", apiKey)
		default:
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"partial\"},\"finish_reason\":\"length\"}]}\n\ndata: [DONE]\n\n")
		}
	})
	defer srv.Close()
	for _, test := range []string{"http", "stream", "length"} {
		t.Run(test, func(t *testing.T) {
			p := NewOpenAI("mock", srv.URL, apiKey, map[string]string{"X-Test-Case": test})
			stream, err := p.Stream(context.Background(), Request{Model: "m"})
			if err == nil {
				defer stream.Close()
				if test == "length" {
					delta, nextErr := stream.Next()
					if nextErr != nil || delta.Text != "partial" {
						t.Fatalf("first delta = %v, error = %v", delta, nextErr)
					}
				}
				_, err = stream.Next()
			}
			want := "[redacted]"
			if test == "length" {
				want = "output token limit"
			}
			if err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), apiKey) {
				t.Fatalf("expected a sanitized %s error", test)
			}
		})
	}
}

func TestOpenAIErrorClassification(t *testing.T) {
	srv := sseServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "2")
		w.WriteHeader(http.StatusTooManyRequests)
		fmt.Fprint(w, `{"error":{"message":"slow down"}}`)
	})
	defer srv.Close()

	p := NewOpenAI("mock", srv.URL, "k", nil)
	_, err := p.Stream(context.Background(), Request{Model: "m"})
	if err == nil {
		t.Fatal("expected error")
	}
	apiErr, ok := err.(*APIError)
	if !ok {
		t.Fatalf("got %T (%v), want *APIError", err, err)
	}
	if apiErr.StatusCode != 429 || apiErr.RetryAfterMS != 2000 {
		t.Fatalf("classification: %+v", apiErr)
	}
	if !strings.Contains(apiErr.Message, "slow down") {
		t.Fatalf("message = %q", apiErr.Message)
	}
	if !apiErr.Temporary() {
		t.Fatal("429 must be temporary (retryable)")
	}
}

func TestOpenAIStrimsEmptyText(t *testing.T) {
	srv := sseServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `data: {"choices":[{"index":0,"delta":{"content":""}}]}`+"\n\n")
		fmt.Fprint(w, `data: {"choices":[{"index":0,"delta":{"content":"x"},"finish_reason":"stop"}]}`+"\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	})
	defer srv.Close()
	p := NewOpenAI("m", srv.URL, "k", nil)
	s, err := p.Stream(context.Background(), Request{Model: "m"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var got string
	for {
		d, err := s.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if d.Kind == DeltaText {
			got += d.Text
		}
	}
	if got != "x" {
		t.Fatalf("text = %q, empty deltas must be dropped", got)
	}
}

func TestSSEReaderMalformedTolerance(t *testing.T) {
	body := ": keep-alive\n\n" +
		"garbage line\n\n" +
		`data: {"choices":[{"index":0,"delta":{"content":"ok"}}]}` + "\n\n" +
		"data: [DONE]\n\n"
	r := newSSEReader(io.NopCloser(strings.NewReader(body)))
	var got string
	for {
		ev, err := r.nextEvent()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("unexpected: %v", err)
		}
		var e struct {
			Choices []struct {
				Delta struct {
					Content string `json:"content"`
				} `json:"delta"`
			} `json:"choices"`
		}
		if json.Unmarshal(ev, &e) == nil && len(e.Choices) > 0 {
			got += e.Choices[0].Delta.Content
		}
	}
	if got != "ok" {
		t.Fatalf("got %q", got)
	}
}

// TestStreamContextCancel ensures cancellation surfaces promptly.
func TestStreamContextCancel(t *testing.T) {
	srv := sseServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `data: {"choices":[{"index":0,"delta":{"content":"x"}}]}`+"\n\n")
		if err := http.NewResponseController(w).Flush(); err != nil {
			t.Errorf("flush response: %v", err)
			return
		}
		// Never finish; keep the connection open.
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
	})
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	p := NewOpenAI("m", srv.URL, "k", nil)
	s, err := p.Stream(ctx, Request{Model: "m"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.Next(); err != nil {
		t.Fatalf("first delta: %v", err)
	}
	cancel()
	deadline := time.After(3 * time.Second)
	for {
		_, err := s.Next()
		if err != nil {
			if errors.Is(err, context.Canceled) {
				return
			}
			t.Fatalf("got %v, want cancellation", err)
		}
		select {
		case <-deadline:
			t.Fatal("stream did not observe cancellation")
		default:
		}
	}
}
