package modules

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
)

// schema implements the manifest's bounded JSON Schema subset.
type schema struct {
	Type                 string             `json:"type"`
	Description          string             `json:"description"`
	Properties           map[string]*schema `json:"properties"`
	Required             []string           `json:"required"`
	Items                *schema            `json:"items"`
	Enum                 []string           `json:"enum"`
	AdditionalProperties *bool              `json:"additionalProperties"`
}

func parseSchema(data []byte) (*schema, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var s *schema
	if err := dec.Decode(&s); err != nil {
		return nil, err
	}
	if s == nil {
		return nil, errors.New("schema must be an object")
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("trailing schema data")
	}
	if err := s.check(0); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *schema) check(depth int) error {
	if s == nil || depth > 16 {
		return errors.New("invalid schema or nesting exceeds 16")
	}
	switch s.Type {
	case "", "object", "array", "string", "number", "integer", "boolean", "null":
	default:
		return fmt.Errorf("unknown schema type %q", s.Type)
	}
	if (len(s.Required) > 0 || len(s.Properties) > 0 || s.AdditionalProperties != nil) && s.Type != "object" {
		return errors.New("object constraints require type object")
	}
	if s.Items != nil {
		if s.Type != "array" {
			return errors.New("items requires type array")
		}
		if err := s.Items.check(depth + 1); err != nil {
			return err
		}
	}
	if s.Enum != nil && (s.Type != "string" || len(s.Enum) == 0) {
		return errors.New("enum requires a nonempty array of strings and type string")
	}
	for _, property := range s.Properties {
		if err := property.check(depth + 1); err != nil {
			return err
		}
	}
	return nil
}

func (s *schema) validate(data []byte) error {
	if s == nil {
		if !json.Valid(data) {
			return errors.New("invalid JSON")
		}
		return nil
	}
	var value any
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	return s.validateValue(value)
}

func (s *schema) validateValue(value any) error {
	var matches bool
	switch s.Type {
	case "":
		return nil
	case "object":
		fields, ok := value.(map[string]any)
		if !ok {
			break
		}
		for _, required := range s.Required {
			if _, ok := fields[required]; !ok {
				return fmt.Errorf("missing property %q", required)
			}
		}
		for name, field := range fields {
			if property, ok := s.Properties[name]; ok {
				if err := property.validateValue(field); err != nil {
					return fmt.Errorf("property %q: %w", name, err)
				}
			} else if s.AdditionalProperties != nil && !*s.AdditionalProperties {
				return fmt.Errorf("additional property %q", name)
			}
		}
		matches = true
	case "array":
		items, ok := value.([]any)
		if !ok {
			break
		}
		if s.Items != nil {
			for index, item := range items {
				if err := s.Items.validateValue(item); err != nil {
					return fmt.Errorf("item %d: %w", index, err)
				}
			}
		}
		matches = true
	case "string":
		text, ok := value.(string)
		matches = ok && (s.Enum == nil || slices.Contains(s.Enum, text))
	case "number":
		_, matches = value.(float64)
	case "integer":
		n, ok := value.(float64)
		matches = ok && math.Trunc(n) == n
	case "boolean":
		_, matches = value.(bool)
	case "null":
		matches = value == nil
	}
	if !matches {
		return fmt.Errorf("expected allowed %s value", s.Type)
	}
	return nil
}
