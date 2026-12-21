package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// OpenAI implements the OpenAI chat-completions wire format. Every
// OpenAI-compatible endpoint (OpenAI, OpenRouter, Ollama, LM Studio and
// arbitrary compatible servers) is this one implementation with a
// different BaseURL — a single protocol surface, not seven clients (D6).
type OpenAI struct {
	name    string
	baseURL string
	apiKey  string
	headers map[string]string
	client  *http.Client
}

// NewOpenAI constructs an OpenAI-compatible provider. baseURL must include
// the version prefix (e.g. "https://api.openai.com/v1" or
// "http://localhost:11434/v1"). Empty apiKey is allowed (local servers).
func NewOpenAI(name, baseURL, apiKey string, extraHeaders map[string]string) *OpenAI {
	return &OpenAI{
		name:    name,
		baseURL: strings.TrimRight(baseURL, "/"),
		apiKey:  apiKey,
		headers: extraHeaders,
		client:  newTimeoutClient(60 * time.Second),
	}
}

func (p *OpenAI) Name() string { return p.name }

// openAIRequest is the chat-completions body.
type openAIRequest struct {
	Model         string          `json:"model"`
	Messages      []openAIMessage `json:"messages"`
	Tools         []openAITool    `json:"tools,omitempty"`
	Temperature   *float64        `json:"temperature,omitempty"`
	MaxTokens     *int            `json:"max_tokens,omitempty"`
	Stream        bool            `json:"stream"`
	StreamOptions *streamOptions  `json:"stream_options,omitempty"`
}

type streamOptions struct {
	IncludeUsage bool `json:"include_usage"`
}

type openAIMessage struct {
	Role       string           `json:"role"`
	Content    string           `json:"content"`
	ToolCalls  []openAIToolCall `json:"tool_calls,omitempty"`
	ToolCallID string           `json:"tool_call_id,omitempty"`
	ToolName   string           `json:"name,omitempty"`
}

type openAIToolCall struct {
	Index    *int   `json:"index,omitempty"`
	ID       string `json:"id,omitempty"`
	Type     string `json:"type,omitempty"`
	Function struct {
		Name      string `json:"name,omitempty"`
		Arguments string `json:"arguments,omitempty"`
	} `json:"function,omitempty"`
}

type openAITool struct {
	Type     string         `json:"type"`
	Function openAIFunction `json:"function"`
}

type openAIFunction struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters,omitempty"`
}

// openAIStreamEvent mirrors the streaming chunk payload.
type openAIStreamEvent struct {
	Choices []struct {
		Index int `json:"index"`
		Delta struct {
			Content   string           `json:"content"`
			ToolCalls []openAIToolCall `json:"tool_calls"`
		} `json:"delta"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage *struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
	} `json:"usage"`
	Error *struct {
		Message string `json:"message"`
		Type    string `json:"type"`
	} `json:"error"`
}

func (p *OpenAI) convert(req Request) openAIRequest {
	msgs := make([]openAIMessage, 0, len(req.Messages))
	for _, m := range req.Messages {
		om := openAIMessage{Role: string(m.Role), Content: m.Content, ToolCallID: m.ToolCallID}
		if m.Role == RoleTool {
			om.Role = "tool"
			om.ToolName = m.ToolName // some compat servers want name
			if om.ToolName == "" {
				om.ToolName = "tool"
			}
		}
		for _, tc := range m.ToolCalls {
			o := openAIToolCall{ID: tc.ID, Type: "function"}
			o.Function.Name = tc.Name
			o.Function.Arguments = tc.Arguments
			om.ToolCalls = append(om.ToolCalls, o)
		}
		msgs = append(msgs, om)
	}
	out := openAIRequest{Model: req.Model, Messages: msgs, Stream: true}
	if len(req.Tools) > 0 {
		out.Tools = make([]openAITool, 0, len(req.Tools))
		for _, t := range req.Tools {
			out.Tools = append(out.Tools, openAITool{
				Type: "function",
				Function: openAIFunction{
					Name: t.Name, Description: t.Description, Parameters: t.Parameters,
				},
			})
		}
	}
	if req.Temperature >= 0 {
		temp := req.Temperature
		out.Temperature = &temp
	}
	if req.MaxTokens > 0 {
		mt := req.MaxTokens
		out.MaxTokens = &mt
	}
	if req.StreamUsage {
		out.StreamOptions = &streamOptions{IncludeUsage: true}
	}
	return out
}

// Stream starts a streaming chat completion.
func (p *OpenAI) Stream(ctx context.Context, req Request) (Stream, error) {
	body, err := json.Marshal(p.convert(req))
	if err != nil {
		return nil, err
	}
	header := map[string]string{}
	if p.apiKey != "" {
		header["Authorization"] = "Bearer " + p.apiKey
	}
	for k, v := range p.headers {
		header[k] = v
	}
	resp, err := httpPostJSON(ctx, p.client, p.baseURL+"/chat/completions", "application/json", body, header)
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
	return &openAIStream{name: p.name, apiKey: p.apiKey, ctx: ctx, sse: newSSEReader(resp.Body), pending: map[int]*ToolCall{}}, nil
}

type openAIStream struct {
	name         string
	apiKey       string
	ctx          context.Context
	sse          *sseReader
	pending      map[int]*ToolCall
	finishReason string
	usage        *Usage
	emitted      bool
	closed       bool
}

func (s *openAIStream) Next() (*Delta, error) {
	for {
		data, err := s.sse.nextEvent()
		if err != nil {
			if ctxErr := s.ctx.Err(); ctxErr != nil {
				return nil, ctxErr
			}
			if err == io.EOF {
				if !s.sse.done && s.finishReason == "" {
					return nil, fmt.Errorf("%s: stream ended before completion: %w", s.name, io.ErrUnexpectedEOF)
				}
				switch s.finishReason {
				case "length":
					return nil, fmt.Errorf("%s: completion reached its output token limit", s.name)
				case "content_filter":
					return nil, fmt.Errorf("%s: completion stopped by the provider's content filter", s.name)
				}
				// Emit calls only after the provider has completed the stream.
				if tc := s.popToolCall(); tc != nil {
					if tc.ID == "" || tc.Name == "" {
						return nil, fmt.Errorf("%s: incomplete tool call", s.name)
					}
					if strings.TrimSpace(tc.Arguments) == "" {
						tc.Arguments = "{}"
					}
					if !json.Valid([]byte(tc.Arguments)) {
						return nil, fmt.Errorf("%s: invalid tool call arguments", s.name)
					}
					return &Delta{Kind: DeltaToolCall, ToolCall: tc}, nil
				}
				if s.usage != nil && !s.emitted {
					s.emitted = true
					return &Delta{Kind: DeltaUsage, Usage: s.usage}, nil
				}
			}
			return nil, err
		}
		var ev openAIStreamEvent
		if err := json.Unmarshal(data, &ev); err != nil {
			continue // tolerate keep-alives / non-JSON lines
		}
		if ev.Error != nil {
			return nil, &APIError{Provider: s.name, StatusCode: 400, Message: redactProviderError(ev.Error.Message, s.apiKey)}
		}
		if ev.Usage != nil {
			s.usage = &Usage{PromptTokens: ev.Usage.PromptTokens, CompletionTokens: ev.Usage.CompletionTokens}
		}
		for _, ch := range ev.Choices {
			if ch.Index != 0 {
				continue
			}
			for _, tc := range ch.Delta.ToolCalls {
				idx := 0
				if tc.Index != nil {
					idx = *tc.Index
				}
				if idx < 0 || idx >= 16 {
					return nil, fmt.Errorf("providers: invalid tool call index %d", idx)
				}
				cur := s.pending[idx]
				if cur == nil {
					cur = &ToolCall{ID: tc.ID, Name: tc.Function.Name}
					s.pending[idx] = cur
				}
				if tc.ID != "" {
					cur.ID = tc.ID
				}
				if tc.Function.Name != "" {
					cur.Name = tc.Function.Name
				}
				if len(cur.Arguments)+len(tc.Function.Arguments) > 128<<10 {
					return nil, fmt.Errorf("providers: tool arguments exceed byte limit")
				}
				cur.Arguments += tc.Function.Arguments
			}
			if ch.FinishReason != "" {
				s.finishReason = ch.FinishReason
			}
			if ch.Delta.Content != "" {
				return &Delta{Kind: DeltaText, Text: ch.Delta.Content}, nil
			}
		}
	}
}

// popToolCall returns the lowest-index pending assembled call, if any.
func (s *openAIStream) popToolCall() *ToolCall {
	if len(s.pending) == 0 {
		return nil
	}
	lo := -1
	for i := range s.pending {
		if lo < 0 || i < lo {
			lo = i
		}
	}
	tc := s.pending[lo]
	delete(s.pending, lo)
	return tc
}

func (s *openAIStream) Close() error {
	if s.closed {
		return nil
	}
	s.closed = true
	return s.sse.close()
}

func parseRetryAfter(v string) int64 {
	if v == "" {
		return 0
	}
	var secs float64
	if _, err := fmt.Sscanf(v, "%f", &secs); err == nil && secs > 0 {
		return int64(secs * 1000)
	}
	if t, err := http.ParseTime(v); err == nil {
		d := time.Until(t).Milliseconds()
		if d > 0 {
			return d
		}
	}
	return 0
}
