// Package mathmod provides deterministic mathematical utility modules
// (native Go, registered into the module registry at startup).
package mathmod

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strings"

	"github.com/tempothrone-star/Agent-Go/internal/modules"
)

// Module returns the math module descriptor + implementations.
func Module() modules.NativeModule {
	return modules.NativeModule{
		Manifest: modules.Manifest{
			ID:           "math",
			Name:         "Mathematics",
			Version:      "1.0.0",
			Kind:         "native",
			Capabilities: []string{"none"},
			Description:  "Deterministic arithmetic and statistics.",
			Functions: []modules.Function{
				{
					Name:          "evaluate",
					Description:   "Evaluate an arithmetic expression with + - * / ^ ( ) and decimal numbers. Returns the numeric result.",
					Deterministic: true,
					Parameters: json.RawMessage(`{
						"type":"object",
						"properties":{"expression":{"type":"string","description":"e.g. (2+3)*4^2"}},
						"required":["expression"]
					}`),
				},
				{
					Name:          "statistics",
					Description:   "Descriptive statistics over a list of numbers.",
					Deterministic: true,
					Parameters: json.RawMessage(`{
						"type":"object",
						"properties":{"values":{"type":"array","items":{"type":"number"}}},
						"required":["values"]
					}`),
				},
			},
		},
		Funcs: map[string]modules.NativeFunc{
			"evaluate":   evalExpr,
			"statistics": stats,
		},
	}
}

// evalExpr implements a shunting-yard parser — no eval, no recursion
// depth risks beyond expression length (input capped at 4 KiB).
func evalExpr(ctx context.Context, input []byte) ([]byte, error) {
	var in struct {
		Expression string `json:"expression"`
	}
	if err := json.Unmarshal(input, &in); err != nil {
		return nil, err
	}
	if len(in.Expression) > 4096 {
		return nil, fmt.Errorf("expression too long")
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	default:
	}
	v, err := evaluate(in.Expression)
	if err != nil {
		return nil, err
	}
	return json.Marshal(map[string]float64{"result": v})
}

type token struct {
	num float64
	op  byte
}

func evaluate(expr string) (float64, error) {
	// Tokenize.
	var tokens []token
	i := 0
	for i < len(expr) {
		c := expr[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n':
			i++
		case c >= '0' && c <= '9' || c == '.':
			j := i
			for j < len(expr) && (expr[j] >= '0' && expr[j] <= '9' || expr[j] == '.') {
				j++
			}
			var f float64
			if _, err := fmt.Sscanf(expr[i:j], "%g", &f); err != nil {
				return 0, fmt.Errorf("bad number %q", expr[i:j])
			}
			tokens = append(tokens, token{num: f})
			i = j
		case strings.ContainsRune("+-*/^()", rune(c)):
			tokens = append(tokens, token{op: c})
			i++
		default:
			return 0, fmt.Errorf("unexpected character %q at %d", c, i)
		}
	}
	if len(tokens) == 0 {
		return 0, fmt.Errorf("empty expression")
	}

	// Shunting-yard to RPN.
	var output []token
	var ops []token
	prec := map[byte]int{'+': 1, '-': 1, '*': 2, '/': 2, '^': 3}
	rightAssoc := map[byte]bool{'^': true}
	prevWasValue := false
	for _, t := range tokens {
		if t.op == 0 {
			output = append(output, t)
			prevWasValue = true
			continue
		}
		switch t.op {
		case '(':
			ops = append(ops, t)
			prevWasValue = false
		case ')':
			found := false
			for len(ops) > 0 {
				o := ops[len(ops)-1]
				ops = ops[:len(ops)-1]
				if o.op == '(' {
					found = true
					break
				}
				output = append(output, o)
			}
			if !found {
				return 0, fmt.Errorf("mismatched )")
			}
			prevWasValue = true
		default:
			// Unary minus: at start or after an operator/'('.
			if t.op == '-' && !prevWasValue {
				// push unary as 0 - x: emit 0 then treat as binary later
				output = append(output, token{num: 0})
				ops = append(ops, t)
				prevWasValue = false
				continue
			}
			for len(ops) > 0 {
				o := ops[len(ops)-1]
				if o.op == '(' {
					break
				}
				if prec[o.op] > prec[t.op] || (prec[o.op] == prec[t.op] && !rightAssoc[t.op]) {
					output = append(output, o)
					ops = ops[:len(ops)-1]
				} else {
					break
				}
			}
			ops = append(ops, t)
			prevWasValue = false
		}
	}
	for len(ops) > 0 {
		o := ops[len(ops)-1]
		ops = ops[:len(ops)-1]
		if o.op == '(' {
			return 0, fmt.Errorf("mismatched (")
		}
		output = append(output, o)
	}

	// Evaluate RPN.
	var stack []float64
	for _, t := range output {
		if t.op == 0 {
			stack = append(stack, t.num)
			continue
		}
		if len(stack) < 2 {
			return 0, fmt.Errorf("bad expression")
		}
		b := stack[len(stack)-1]
		a := stack[len(stack)-2]
		stack = stack[:len(stack)-2]
		var r float64
		switch t.op {
		case '+':
			r = a + b
		case '-':
			r = a - b
		case '*':
			r = a * b
		case '/':
			if b == 0 {
				return 0, fmt.Errorf("division by zero")
			}
			r = a / b
		case '^':
			r = math.Pow(a, b)
		}
		if math.IsNaN(r) || math.IsInf(r, 0) {
			return 0, fmt.Errorf("result out of range")
		}
		stack = append(stack, r)
	}
	if len(stack) != 1 {
		return 0, fmt.Errorf("bad expression")
	}
	return stack[0], nil
}

func stats(ctx context.Context, input []byte) ([]byte, error) {
	var in struct {
		Values []float64 `json:"values"`
	}
	if err := json.Unmarshal(input, &in); err != nil {
		return nil, err
	}
	n := len(in.Values)
	if n == 0 {
		return nil, fmt.Errorf("values must be non-empty")
	}
	if n > 100000 {
		return nil, fmt.Errorf("too many values (max 100000)")
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	default:
	}
	var sum float64
	min, max := in.Values[0], in.Values[0]
	sorted := append([]float64(nil), in.Values...)
	for _, v := range in.Values {
		sum += v
		if v < min {
			min = v
		}
		if v > max {
			max = v
		}
	}
	mean := sum / float64(n)
	// insertion-free variance pass
	var ss float64
	for _, v := range in.Values {
		d := v - mean
		ss += d * d
	}
	var std float64
	if n > 1 {
		std = math.Sqrt(ss / float64(n-1))
	}
	// median (sort a copy)
	for i := 1; i < len(sorted); i++ {
		v := sorted[i]
		j := i - 1
		for j >= 0 && sorted[j] > v {
			sorted[j+1] = sorted[j]
			j--
		}
		sorted[j+1] = v
	}
	var median float64
	if n%2 == 1 {
		median = sorted[n/2]
	} else {
		median = (sorted[n/2-1] + sorted[n/2]) / 2
	}
	return json.Marshal(map[string]float64{
		"sum": sum, "mean": mean, "min": min, "max": max,
		"median": median, "stddev": std,
	})
}
