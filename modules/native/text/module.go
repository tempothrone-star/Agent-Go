// Package textmod provides deterministic text processing utilities
// (native Go). Regex uses Go's RE2 engine — linear-time, immune to
// catastrophic backtracking (§6 input validation).
package textmod

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"unicode"

	"github.com/tempothrone-star/Agent-Go/internal/modules"
)

// Module returns the text module descriptor + implementations.
func Module() modules.NativeModule {
	return modules.NativeModule{
		Manifest: modules.Manifest{
			ID:           "text",
			Name:         "Text utilities",
			Version:      "1.0.0",
			Kind:         "native",
			Capabilities: []string{"none"},
			Description:  "Word counts, transformations and safe pattern extraction.",
			Functions: []modules.Function{
				{
					Name:          "stats",
					Description:   "Count words, characters, lines and sentences in a text.",
					Deterministic: true,
					Parameters: json.RawMessage(`{
						"type":"object",
						"properties":{"text":{"type":"string"}},
						"required":["text"]
					}`),
				},
				{
					Name:          "transform",
					Description:   "Apply a text transformation: upper, lower, title, trim, or squeeze whitespace.",
					Deterministic: true,
					Parameters: json.RawMessage(`{
						"type":"object",
						"properties":{
							"text":{"type":"string"},
							"mode":{"type":"string","enum":["upper","lower","title","trim","squeeze"]}
						},
						"required":["text","mode"]
					}`),
				},
				{
					Name:          "find",
					Description:   "Find all matches of a regular expression (RE2, linear time) in a text, capped at 1000 matches.",
					Deterministic: true,
					Parameters: json.RawMessage(`{
						"type":"object",
						"properties":{
							"text":{"type":"string"},
							"regex":{"type":"string","description":"RE2 pattern, e.g. \\b[A-Z]{3}\\b"}
						},
						"required":["text","regex"]
					}`),
				},
			},
		},
		Funcs: map[string]modules.NativeFunc{
			"stats":     stats,
			"transform": transform,
			"find":      find,
		},
	}
}

func stats(ctx context.Context, input []byte) ([]byte, error) {
	var in struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(input, &in); err != nil {
		return nil, err
	}
	if len(in.Text) > 1<<20 {
		return nil, fmt.Errorf("text too large (max 1 MiB)")
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	default:
	}
	words := strings.Fields(in.Text)
	lines := 0
	if in.Text != "" {
		lines = strings.Count(in.Text, "\n") + 1
	}
	sentences := 0
	for _, r := range in.Text {
		if r == '.' || r == '!' || r == '?' {
			sentences++
		}
	}
	noSpace := 0
	for _, r := range in.Text {
		if !unicode.IsSpace(r) {
			noSpace++
		}
	}
	return json.Marshal(map[string]int{
		"words": len(words), "chars": len(in.Text),
		"chars_no_space": noSpace, "lines": lines, "sentences": sentences,
	})
}

func transform(ctx context.Context, input []byte) ([]byte, error) {
	var in struct {
		Text string `json:"text"`
		Mode string `json:"mode"`
	}
	if err := json.Unmarshal(input, &in); err != nil {
		return nil, err
	}
	if len(in.Text) > 1<<20 {
		return nil, fmt.Errorf("text too large (max 1 MiB)")
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	default:
	}
	var out string
	switch in.Mode {
	case "upper":
		out = strings.ToUpper(in.Text)
	case "lower":
		out = strings.ToLower(in.Text)
	case "title":
		out = strings.Title(in.Text) //nolint:staticcheck // simple title casing
	case "trim":
		out = strings.TrimSpace(in.Text)
	case "squeeze":
		out = strings.Join(strings.Fields(in.Text), " ")
	default:
		return nil, fmt.Errorf("unknown mode %q", in.Mode)
	}
	return json.Marshal(map[string]string{"text": out})
}

func find(ctx context.Context, input []byte) ([]byte, error) {
	var in struct {
		Text  string `json:"text"`
		Regex string `json:"regex"`
	}
	if err := json.Unmarshal(input, &in); err != nil {
		return nil, err
	}
	if len(in.Text) > 1<<20 || len(in.Regex) > 512 {
		return nil, fmt.Errorf("input too large")
	}
	re, err := regexp.Compile(in.Regex)
	if err != nil {
		return nil, fmt.Errorf("invalid regex: %w", err)
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	default:
	}
	matches := re.FindAllString(in.Text, 1000)
	if matches == nil {
		matches = []string{}
	}
	return json.Marshal(map[string]any{"matches": matches, "count": len(matches)})
}
