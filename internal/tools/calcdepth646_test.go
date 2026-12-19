package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// calcdepth646: the calculator is ClassSafe (no approval gate) and
// its expression is model-supplied, but the recursive-descent
// parser had no depth or length cap: ~2M opening parens fit in one
// 4 MiB provider response, driving unbounded goroutine-stack
// growth toward Go's fatal stack-exhaustion crash. Every recursion
// cycle (parens, function calls, unary signs, right-associative
// powers) must refuse past the depth cap, over-length expressions
// must refuse, and ordinary expressions must keep working.
func TestCalcDepth646(t *testing.T) {
	tool := &calculatorTool{}
	run := func(expr string) (string, error) {
		args, err := json.Marshal(map[string]string{"expression": expr})
		if err != nil {
			t.Fatalf("marshal args: %v", err)
		}
		return tool.Execute(context.Background(), args)
	}

	refused := map[string]string{
		"deep parens":   strings.Repeat("(", 200) + "1" + strings.Repeat(")", 200),
		"deep unary":    strings.Repeat("-", 200) + "1",
		"deep power":    "1" + strings.Repeat("^1", 200),
		"deep function": strings.Repeat("sqrt(", 200) + "1" + strings.Repeat(")", 200),
		"over length":   strings.Repeat("1+", 5000) + "1",
	}
	for name, expr := range refused {
		if out, err := run(expr); err == nil {
			t.Errorf("%s: Execute succeeded with %q, want refusal", name, out)
		}
	}

	innocent := map[string]string{
		"nested parens": strings.Repeat("(", 50) + "1+2" + strings.Repeat(")", 50),
		"unary chain":   strings.Repeat("-", 20) + "5",
		"power chain":   "2^3^2",
		"nested funcs":  "sqrt(abs(-16))",
		"precedence":    "-2^2+3*-2",
		"flat sum":      strings.Repeat("1+", 999) + "1",
	}
	for name, expr := range innocent {
		if out, err := run(expr); err != nil {
			t.Errorf("%s: Execute(%q) error %v, want success", name, expr, err)
		} else if out == "" {
			t.Errorf("%s: Execute(%q) returned empty result", name, expr)
		}
	}
}
