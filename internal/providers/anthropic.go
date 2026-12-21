package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// Anthropic implements the Anthropic Messages API (streaming SSE).
// System prompts live in a top-level field, tool results are user-role
// content blocks, and prompt caching uses cache_control breakpoints (§8).
type Anthropic struct {
	name    string
	baseURL string
	apiKey  string
	version string
	headers map[string]string
	client  *http.Client
}

// NewAnthropic constructs the provider. baseURL e.g. "https://api.anthropic.com".
func NewAnthropic(name, baseURL, apiKey string, extraHeaders map[string]string) *Anthropic {
	if baseURL == "" {
		baseURL = "https://api.anthropic.com"
	}
	return &Anthropic{
		name:    name,
		baseURL: strings.TrimRight(baseURL, "/"),
		apiKey:  apiKey,
		version: "2023-06-01",
		headers: extraHeaders,
		client:  newTimeoutClient(60 * 1e9), // 60s
	}
}

func (p *Anthropic) Name() string { return p.name }

type anthropicRequest struct {
	Model       string             `json:"model"`
	Messages    []anthropicMessage `json:"messages"`
	System      any                `json:"system,omitempty"`
	Tools       []anthropicTool    `json:"tools,omitempty"`
	MaxTokens   int                `json:"max_tokens"`
	Temperature *float64           `json:"temperature,omitempty"`
	Stream      bool               `json:"stream"`
}

type anthropicMessage struct {
	Role    string        `json:"role"`
	Content []anthropicBC `json:"content"`
}

// anthropicBC is a content block (text, tool_use, tool_result).
type anthropicBC struct {
	Type         string          `json:"type"`
	Text         string          `json:"text,omitempty"`
	ID           string          `json:"id,omitempty"`
	Name         string          `json:"name,omitempty"`
	Input        json.RawMessage `json:"input,omitempty"`
	ToolUseID    string          `json:"tool_use_id,omitempty"`
	Content      string          `json:"content,omitempty"`
	CacheControl *cacheCtl       `json:"cache_control,omitempty"`
}

type cacheCtl struct {
	Type string `json:"type"` // "ephemeral"
}

type anthropicTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	InputSchema json.RawMessage `json:"input_schema"`
}

// anthropicStreamEvent is one SSE event (typed by "type").
type anthropicStreamEvent struct {
	Type    string `json:"type"`
	Index   int    `json:"index,omitempty"`
	Message *struct {
		Usage struct {
			InputTokens  int `json:"input_tokens"`
			OutputTokens int `json:"output_tokens"`
		} `json:"usage"`
	} `json:"message,omitempty"`
	ContentBlock *struct {
		Type string `json:"type"`
		ID   string `json:"id,omitempty"`
		Name string `json:"name,omitempty"`
		Text string `json:"text,omitempty"`
	} `json:"content_block,omitempty"`
	Delta *struct {
		Type        string `json:"type"`
		Text        string `json:"text,omitempty"`
		PartialJSON string `json:"partial_json,omitempty"`
		StopReason  string `json:"stop_reason,omitempty"`
	} `json:"delta,omitempty"`
	Usage *struct {
		OutputTokens int `json:"output_tokens"`
		InputTokens  int `json:"input_tokens"`
	} `json:"usage,omitempty"`
	Error *struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

// convert splits system messages and rewrites tool traffic into content
// blocks. Cache breakpoints are placed on the final system block when the
// caller asked for prompt caching.
func (p *Anthropic) convert(req Request) anthropicRequest {
	var systemBlocks []anthropicBC
	msgs := make([]anthropicMessage, 0, len(req.Messages))
	for _, m := range req.Messages {
		switch m.Role {
		case RoleSystem:
			bc := anthropicBC{Type: "text", Text: m.Content}
			systemBlocks = append(systemBlocks, bc)
		case RoleTool:
			msgs = append(msgs, anthropicMessage{
				Role: "user",
				Content: []anthropicBC{{
					Type: "tool_result", ToolUseID: m.ToolCallID, Content: m.Content,
				}},
			})
		case RoleAssistant:
			var blocks []anthropicBC
			if m.Content != "" {
				blocks = append(blocks, anthropicBC{Type: "text", Text: m.Content})
			}
			for _, tc := range m.ToolCalls {
				in := json.RawMessage(tc.Arguments)
				if len(in) == 0 {
					in = json.RawMessage(`{}`)
				}
				blocks = append(blocks, anthropicBC{Type: "tool_use", ID: tc.ID, Name: tc.Name, Input: in})
			}
			if len(blocks) == 0 {
				blocks = []anthropicBC{{Type: "text", Text: ""}}
			}
			msgs = append(msgs, anthropicMessage{Role: "assistant", Content: blocks})
		default: // user
			msgs = append(msgs, anthropicMessage{
				Role:    "user",
				Content: []anthropicBC{{Type: "text", Text: m.Content}},
			})
		}
	}
	// Prompt caching: breakpoint on the last system block (§8).
	if reqHasCacheHint(req) && len(systemBlocks) > 0 {
		systemBlocks[len(systemBlocks)-1].CacheControl = &cacheCtl{Type: "ephemeral"}
	}

	merged := msgs[:0]
	for _, msg := range msgs {
		if n := len(merged); n > 0 && merged[n-1].Role == msg.Role {
			merged[n-1].Content = append(merged[n-1].Content, msg.Content...)
		} else {
			merged = append(merged, msg)
		}
	}
	out := anthropicRequest{
		Model: req.Model, Messages: merged, Stream: true,
		MaxTokens: req.MaxTokens,
	}
	if out.MaxTokens <= 0 {
		out.MaxTokens = 4096 // API requires an explicit value
	}
	if len(systemBlocks) > 0 {
		out.System = systemBlocks
	}
	if req.Temperature >= 0 {
		t := req.Temperature
		out.Temperature = &t
	}
	for _, t := range req.Tools {
		out.Tools = append(out.Tools, anthropicTool{
			Name: t.Name, Description: t.Description, InputSchema: t.Parameters,
		})
	}
	return out
}

func reqHasCacheHint(req Request) bool {
	for _, m := range req.Messages {
		if m.CacheSystem {
			return true
		}
	}
	return false
}

func (p *Anthropic) Stream(ctx context.Context, req Request) (Stream, error) {
	body, err := json.Marshal(p.convert(req))
	if err != nil {
		return nil, err
	}
	header := map[string]string{
		"x-api-key":         p.apiKey,
		"anthropic-version": p.version,
	}
	for k, v := range p.headers {
		header[k] = v
	}
	resp, err := httpPostJSON(ctx, p.client, p.baseURL+"/v1/messages", "application/json", body, header)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		resp.Body.Close()
		return nil, &APIError{
			Provider: p.name, StatusCode: resp.StatusCode,
			Message:      redactProviderError(string(msg), p.apiKey),
			RetryAfterMS: parseRetryAfter(resp.Header.Get("Retry-After")),
		}
	}
	return &anthropicStream{
		name: p.name, apiKey: p.apiKey, sse: newSSEReader(resp.Body),
		toolIdx: map[int]*ToolCall{},
	}, nil
}

type anthropicStream struct {
	name         string
	apiKey       string
	sse          *sseReader
	toolIdx      map[int]*ToolCall
	usage        Usage
	usageEmitted bool
	closed       bool
}

func (s *anthropicStream) Next() (*Delta, error) {
	for {
		data, err := s.sse.nextEvent()
		if err != nil {
			if err == io.EOF && !s.usageEmitted && (s.usage.PromptTokens > 0 || s.usage.CompletionTokens > 0) {
				s.usageEmitted = true
				u := s.usage
				return &Delta{Kind: DeltaUsage, Usage: &u}, nil
			}
			return nil, err
		}
		var ev anthropicStreamEvent
		if err := json.Unmarshal(data, &ev); err != nil {
			continue
		}
		if ev.Error != nil {
			return nil, &APIError{Provider: s.name, StatusCode: 400, Message: redactProviderError(ev.Error.Message, s.apiKey)}
		}
		switch ev.Type {
		case "message_start":
			if ev.Message != nil {
				s.usage.PromptTokens = ev.Message.Usage.InputTokens
			}
		case "content_block_start":
			if ev.ContentBlock != nil && ev.ContentBlock.Type == "tool_use" {
				if len(s.toolIdx) >= 16 {
					return nil, fmt.Errorf("providers: exceeded pending tool call limit")
				}
				s.toolIdx[ev.Index] = &ToolCall{ID: ev.ContentBlock.ID, Name: ev.ContentBlock.Name}
			}
		case "content_block_delta":
			if ev.Delta == nil {
				continue
			}
			switch ev.Delta.Type {
			case "text_delta":
				if ev.Delta.Text != "" {
					return &Delta{Kind: DeltaText, Text: ev.Delta.Text}, nil
				}
			case "input_json_delta":
				if tc := s.toolIdx[ev.Index]; tc != nil && ev.Delta.PartialJSON != "" {
					if len(tc.Arguments)+len(ev.Delta.PartialJSON) > 128<<10 {
						return nil, fmt.Errorf("providers: tool arguments exceed byte limit")
					}
					tc.Arguments += ev.Delta.PartialJSON
				}
			}
		case "content_block_stop":
			if tc, ok := s.toolIdx[ev.Index]; ok {
				delete(s.toolIdx, ev.Index)
				if tc.Arguments == "" {
					tc.Arguments = "{}"
				}
				return &Delta{Kind: DeltaToolCall, ToolCall: tc}, nil
			}
		case "message_delta":
			if ev.Delta != nil && ev.Usage != nil {
				s.usage.CompletionTokens = ev.Usage.OutputTokens
			}
			if ev.Usage != nil && ev.Usage.InputTokens > 0 {
				s.usage.PromptTokens = ev.Usage.InputTokens
			}
		}
	}
}

func (s *anthropicStream) Close() error {
	if s.closed {
		return nil
	}
	s.closed = true
	return s.sse.close()
}
