// Package datamod provides deterministic structured-data utilities
// (native Go): a safe JSON path reader and shape statistics.
package datamod

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/tempothrone-star/Agent-Go/internal/modules"
)

// Module returns the data module descriptor + implementations.
func Module() modules.NativeModule {
	return modules.NativeModule{
		Manifest: modules.Manifest{
			ID:           "data",
			Name:         "Structured data",
			Version:      "1.0.0",
			Kind:         "native",
			Capabilities: []string{"none"},
			Description:  "Read values from JSON documents by path and summarise their shape.",
			Functions: []modules.Function{
				{
					Name:          "get",
					Description:   "Extract a value from a JSON document using a dotted path with optional [index], e.g. users[0].name",
					Deterministic: true,
					Parameters: json.RawMessage(`{
						"type":"object",
						"properties":{
							"document":{"description":"Any JSON value"},
							"path":{"type":"string","description":"e.g. data.items[2].price"}
						},
						"required":["document","path"]
					}`),
				},
				{
					Name:          "shape",
					Description:   "Describe the shape of a JSON value: type, size, and top-level keys.",
					Deterministic: true,
					Parameters: json.RawMessage(`{
						"type":"object",
						"properties":{"document":{"description":"Any JSON value"}},
						"required":["document"]
					}`),
				},
			},
		},
		Funcs: map[string]modules.NativeFunc{
			"get":   get,
			"shape": shape,
		},
	}
}

// jsonValue normalises the loosely-typed "document" property.
func decodeValue(raw json.RawMessage) (any, error) {
	if len(raw) == 0 {
		return nil, fmt.Errorf("document is required")
	}
	var v any
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil {
		return nil, fmt.Errorf("invalid JSON document: %w", err)
	}
	return v, nil
}

func get(ctx context.Context, input []byte) ([]byte, error) {
	var in struct {
		Document json.RawMessage `json:"document"`
		Path     string          `json:"path"`
	}
	if err := json.Unmarshal(input, &in); err != nil {
		return nil, err
	}
	doc, err := decodeValue(in.Document)
	if err != nil {
		return nil, err
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	default:
	}
	v, err := walkPath(doc, in.Path)
	if err != nil {
		return nil, err
	}
	out, err := json.Marshal(v)
	if err != nil {
		// Non-serialisable (shouldn't happen with json values).
		return nil, fmt.Errorf("cannot serialise result: %w", err)
	}
	return json.Marshal(map[string]json.RawMessage{"value": out})
}

// walkPath parses "a.b[0].c" segments. O(segments); no regex.
func walkPath(doc any, path string) (any, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return doc, nil
	}
	cur := doc
	for _, seg := range splitPath(path) {
		if seg.index >= 0 {
			arr, ok := cur.([]any)
			if !ok {
				return nil, fmt.Errorf("segment %q: not an array", seg.name)
			}
			if seg.index >= len(arr) {
				return nil, fmt.Errorf("index %d out of range (len %d)", seg.index, len(arr))
			}
			cur = arr[seg.index]
			continue
		}
		obj, ok := cur.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("segment %q: not an object", seg.name)
		}
		next, ok := obj[seg.name]
		if !ok {
			return nil, fmt.Errorf("key %q not found", seg.name)
		}
		cur = next
	}
	return cur, nil
}

type pathSeg struct {
	name  string
	index int // -1 = none
}

func splitPath(p string) []pathSeg {
	var segs []pathSeg
	for _, part := range strings.Split(p, ".") {
		if part == "" {
			continue
		}
		name := part
		idx := -1
		if br := strings.IndexByte(part, '['); br >= 0 && strings.HasSuffix(part, "]") {
			name = part[:br]
			inner := part[br+1 : len(part)-1]
			if n, err := strconv.Atoi(inner); err == nil {
				idx = n
			}
		}
		segs = append(segs, pathSeg{name: name, index: idx})
		// handle "arr[0][1]": extra bracket groups after name
		if br := strings.IndexByte(part, '['); br >= 0 && strings.HasSuffix(part, "]") {
			inner := part[br+1 : len(part)-1]
			if _, err := strconv.Atoi(inner); err == nil {
				// consume chained [n] groups
				rest := part[br:]
				for {
					open := strings.IndexByte(rest, '[')
					if open < 0 || !strings.HasSuffix(rest, "]") {
						break
					}
					// already added first index; handle subsequent ones
					nextOpen := strings.IndexByte(rest[open+1:], '[')
					if nextOpen < 0 {
						break
					}
					chunk := rest[open+1 : open+1+nextOpen]
					chunk = strings.TrimSuffix(chunk, "]")
					if n, err := strconv.Atoi(chunk); err == nil {
						segs = append(segs, pathSeg{name: "", index: n})
					}
					rest = rest[open+1+nextOpen:]
				}
			}
		}
	}
	return segs
}

func shape(ctx context.Context, input []byte) ([]byte, error) {
	var in struct {
		Document json.RawMessage `json:"document"`
	}
	if err := json.Unmarshal(input, &in); err != nil {
		return nil, err
	}
	doc, err := decodeValue(in.Document)
	if err != nil {
		return nil, err
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	default:
	}
	out := map[string]any{}
	switch v := doc.(type) {
	case map[string]any:
		out["type"] = "object"
		keys := make([]string, 0, len(v))
		for k := range v {
			keys = append(keys, k)
		}
		out["size"] = len(keys)
		if len(keys) > 100 {
			keys = keys[:100]
		}
		out["keys"] = keys
	case []any:
		out["type"] = "array"
		out["size"] = len(v)
	case string:
		out["type"] = "string"
		out["size"] = len(v)
	case float64:
		out["type"] = "number"
	case bool:
		out["type"] = "boolean"
	case nil:
		out["type"] = "null"
	default:
		out["type"] = fmt.Sprintf("%T", v)
	}
	return json.Marshal(out)
}
