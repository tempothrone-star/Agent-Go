package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// Gemini implements Google's generateContent streaming endpoint
// (streamGenerateContent?alt=sse). Function calling maps to/from the
// provider-neutral ToolCall shape.
type Gemini struct {
	name    string
	baseURL string
	apiKey  string
	headers map[string]string
	client  *http.Client
}

// NewGemini constructs the provider. baseURL e.g.
// "https://generativelanguage.googleapis.com" (no /v1beta suffix).
func NewGemini(name, baseURL, apiKey string, extraHeaders map[string]string) *Gemini {
	if baseURL == "" {
		baseURL = "https://generativelanguage.googleapis.com"
	}
	return &Gemini{
		name:    name,
		baseURL: strings.TrimRight(baseURL, "/"),
		apiKey:  apiKey,
		headers: extraHeaders,
		client:  newTimeoutClient(60 * 1e9),
	}
}

func (p *Gemini) Name() string { return p.name }

type geminiRequest struct {
	Contents          []geminiContent  `json:"contents"`
	SystemInstruction *geminiContent   `json:"system_instruction,omitempty"`
	Tools             []geminiTools    `json:"tools,omitempty"`
	GenerationConfig  *geminiGenConfig `json:"generationConfig,omitempty"`
}

type geminiContent struct {
	Role  string       `json:"role,omitempty"`
	Parts []geminiPart `json:"parts"`
}

type geminiPart struct {
	Text           string          `json:"text,omitempty"`
	FunctionCall   *geminiFnCall   `json:"functionCall,omitempty"`
	FunctionResult *geminiFnResult `json:"functionResponse,omitempty"`
}

type geminiFnCall struct {
	Name string          `json:"name"`
	Args json.RawMessage `json:"args"`
}

type geminiFnResult struct {
	Name     string          `json:"name"`
	Response json.RawMessage `json:"response"`
}

type geminiTools struct {
	FunctionDeclarations []geminiFnDecl `json:"function_declarations"`
}

type geminiFnDecl struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters,omitempty"`
}

type geminiGenConfig struct {
	Temperature     *float64 `json:"temperature,omitempty"`
	MaxOutputTokens *int     `json:"maxOutputTokens,omitempty"`
}

// geminiStreamEvent is one SSE data payload.
type geminiStreamEvent struct {
	Candidates []struct {
		Content struct {
			Parts []geminiPart `json:"parts"`
			Role  string       `json:"role"`
		} `json:"content"`
		FinishReason string `json:"finishReason"`
	} `json:"candidates"`
	UsageMetadata *struct {
		PromptTokenCount     int `json:"promptTokenCount"`
		CandidatesTokenCount int `json:"candidatesTokenCount"`
	} `json:"usageMetadata"`
	Error *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Status  string `json:"status"`
	} `json:"error"`
}

func (p *Gemini) convert(req Request) geminiRequest {
	var sysParts []geminiPart
	var contents []geminiContent
	for _, m := range req.Messages {
		switch m.Role {
		case RoleSystem:
			sysParts = append(sysParts, geminiPart{Text: m.Content})
		case RoleAssistant:
			c := geminiContent{Role: "model"}
			if m.Content != "" {
				c.Parts = append(c.Parts, geminiPart{Text: m.Content})
			}
			for _, tc := range m.ToolCalls {
				args := json.RawMessage(tc.Arguments)
				if len(args) == 0 {
					args = json.RawMessage(`{}`)
				}
				c.Parts = append(c.Parts, geminiPart{FunctionCall: &geminiFnCall{Name: tc.Name, Args: args}})
			}
			if len(c.Parts) > 0 {
				contents = append(contents, c)
			}
		case RoleTool:
			// functionResponse wraps the tool result as JSON.
			resp := json.RawMessage(m.Content)
			if !json.Valid(resp) || len(resp) == 0 {
				b, _ := json.Marshal(map[string]string{"result": m.Content})
				resp = b
			}
			name := m.ToolName
			if name == "" {
				name = "tool"
			}
			contents = append(contents, geminiContent{
				Role:  "user",
				Parts: []geminiPart{{FunctionResult: &geminiFnResult{Name: name, Response: resp}}},
			})
		default:
			contents = append(contents, geminiContent{
				Role: "user", Parts: []geminiPart{{Text: m.Content}},
			})
		}
	}
	out := geminiRequest{Contents: contents}
	if len(sysParts) > 0 {
		out.SystemInstruction = &geminiContent{Parts: sysParts}
	}
	if len(req.Tools) > 0 {
		decls := make([]geminiFnDecl, 0, len(req.Tools))
		for _, t := range req.Tools {
			decls = append(decls, geminiFnDecl{Name: t.Name, Description: t.Description, Parameters: t.Parameters})
		}
		out.Tools = []geminiTools{{FunctionDeclarations: decls}}
	}
	gc := &geminiGenConfig{}
	if req.Temperature >= 0 {
		gc.Temperature = &req.Temperature
	}
	if req.MaxTokens > 0 {
		gc.MaxOutputTokens = &req.MaxTokens
	}
	out.GenerationConfig = gc
	return out
}

func (p *Gemini) Stream(ctx context.Context, req Request) (Stream, error) {
	body, err := json.Marshal(p.convert(req))
	if err != nil {
		return nil, err
	}
	endpoint := p.baseURL + "/v1beta/models/" + url.PathEscape(req.Model) + ":streamGenerateContent?alt=sse"
	header := map[string]string{"x-goog-api-key": p.apiKey}
	for k, v := range p.headers {
		header[k] = v
	}
	resp, err := httpPostJSON(ctx, p.client, endpoint, "application/json", body, header)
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
	return &geminiStream{name: p.name, apiKey: p.apiKey, sse: newSSEReader(resp.Body)}, nil
}

type geminiStream struct {
	name       string
	apiKey     string
	sse        *sseReader
	usage      *Usage
	closed     bool
	pending    []Delta
	nextToolID int
}

func (s *geminiStream) Next() (*Delta, error) {
	for {
		if len(s.pending) > 0 {
			delta := s.pending[0]
			s.pending[0] = Delta{}
			s.pending = s.pending[1:]
			return &delta, nil
		}
		data, err := s.sse.nextEvent()
		if err != nil {
			if err == io.EOF && s.usage != nil {
				u := *s.usage
				s.usage = nil
				return &Delta{Kind: DeltaUsage, Usage: &u}, nil
			}
			return nil, err
		}
		var ev geminiStreamEvent
		if err := json.Unmarshal(data, &ev); err != nil {
			continue
		}
		if ev.Error != nil {
			return nil, &APIError{Provider: s.name, StatusCode: ev.Error.Code, Message: redactProviderError(ev.Error.Message, s.apiKey)}
		}
		if ev.UsageMetadata != nil {
			s.usage = &Usage{
				PromptTokens:     ev.UsageMetadata.PromptTokenCount,
				CompletionTokens: ev.UsageMetadata.CandidatesTokenCount,
			}
		}
		if len(ev.Candidates) == 0 {
			continue
		}
		for _, part := range ev.Candidates[0].Content.Parts {
			if part.Text != "" {
				s.pending = append(s.pending, Delta{Kind: DeltaText, Text: part.Text})
			}
			if part.FunctionCall != nil {
				args := string(part.FunctionCall.Args)
				if args == "" {
					args = "{}"
				}
				s.nextToolID++
				s.pending = append(s.pending, Delta{Kind: DeltaToolCall, ToolCall: &ToolCall{
					ID: fmt.Sprintf("gemini-%d", s.nextToolID), Name: part.FunctionCall.Name, Arguments: args,
				}})
			}
		}
	}
}

func (s *geminiStream) Close() error {
	if s.closed {
		return nil
	}
	s.closed = true
	return s.sse.close()
}
