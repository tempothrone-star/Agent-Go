// Package providers isolates provider-specific wire formats behind one
// streaming interface (D6). The core engine only ever sees Provider and
// Stream; protocol details never leak past this package.
package providers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// Role mirrors chat roles across providers.
type Role string

const (
	RoleSystem    Role = "system"
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
	RoleTool      Role = "tool"
)

// ToolCall is a fully-assembled function call requested by the model.
type ToolCall struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"` // raw JSON object text
}

// Message is the provider-neutral conversation message.
type Message struct {
	Role        Role       `json:"role"`
	Content     string     `json:"content"`
	ToolCalls   []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID  string     `json:"tool_call_id,omitempty"` // for RoleTool results
	ToolName    string     `json:"tool_name,omitempty"`
	CacheSystem bool       `json:"cache_system,omitempty"` // provider prompt caching hint
}

// ToolSpec declares a callable function for the model.
type ToolSpec struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"` // JSON Schema object
}

// Usage reports token consumption.
type Usage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
}

// Total returns prompt+completion tokens.
func (u Usage) Total() int { return u.PromptTokens + u.CompletionTokens }

// Request is one streaming completion request.
type Request struct {
	Model       string
	Messages    []Message
	Tools       []ToolSpec
	Temperature float64 // negative = provider default
	MaxTokens   int     // 0 = provider default
	StreamUsage bool    // request usage in the final stream chunk when supported
}

// DeltaKind discriminates stream deltas.
type DeltaKind int

const (
	DeltaText DeltaKind = iota
	DeltaToolCall
	DeltaUsage
)

// Delta is one incremental stream event. Next() returns io.EOF when the
// stream completed successfully.
type Delta struct {
	Kind     DeltaKind
	Text     string
	ToolCall *ToolCall
	Usage    *Usage
}

// Stream yields deltas until io.EOF. Close must be called exactly once
// (deferred by the engine) and is safe after errors.
type Stream interface {
	Next() (*Delta, error)
	Close() error
}

// Provider is the unified interface. Implementations are safe for
// concurrent use; connections are created per request and reused by the
// HTTP transport (keep-alive), satisfying "reuse connections".
type Provider interface {
	// Name is the registry key ("openai", "anthropic", ...).
	Name() string
	// Stream starts a streaming completion. Errors are classified as
	// Temporary (retryable) or not via APIError.
	Stream(ctx context.Context, req Request) (Stream, error)
}

// APIError classifies HTTP/wire failures for the retry policy (§4).
type APIError struct {
	Provider     string
	StatusCode   int
	Message      string
	RetryAfterMS int64 // from Retry-After header, if present
}

func (e *APIError) Error() string {
	return fmt.Sprintf("%s: HTTP %d: %s", e.Provider, e.StatusCode, e.Message)
}

func redactProviderError(message, apiKey string) string {
	if apiKey != "" {
		message = strings.ReplaceAll(message, apiKey, "[redacted]")
	}
	return strings.TrimSpace(message)
}

// Temporary reports whether the error is worth retrying with backoff
// (429, 5xx, timeouts, connection resets).
func (e *APIError) Temporary() bool {
	if e.StatusCode == 429 || e.StatusCode == 408 {
		return true
	}
	return e.StatusCode >= 500
}

// IsTemporary reports whether err is a retryable provider failure.
func IsTemporary(err error) bool {
	var ae *APIError
	if errors.As(err, &ae) {
		return ae.Temporary()
	}
	// Context errors are handled separately by the engine.
	return false
}

// ErrStreamClosed is returned by Next after Close.
var ErrStreamClosed = errors.New("providers: stream closed")
