package model

import (
	"testing"
	"time"
)

func weatherTool() []ToolDefinition {
	return []ToolDefinition{{
		Name: "weather",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"city": map[string]any{"type": "string"},
				"days": map[string]any{"type": "integer"},
			},
			"required": []any{"city"},
		},
	}}
}

// F4: tool credit requires a schema-valid call. Invalid args,
// unknown tool, malformed JSON and no-call tool turns earn none.
func TestValidPoolCalls(t *testing.T) {
	tools := weatherTool()
	cases := []struct {
		name  string
		calls []ToolCall
		want  bool
	}{
		{"valid", []ToolCall{{Name: "weather", Arguments: `{"city":"Dhaka","days":2}`}}, true},
		{"valid-required-only", []ToolCall{{Name: "weather", Arguments: `{"city":"Dhaka"}`}}, true},
		{"empty-args-missing-required", []ToolCall{{Name: "weather", Arguments: `{}`}}, false},
		{"wrong-type", []ToolCall{{Name: "weather", Arguments: `{"city":7}`}}, false},
		{"wrong-integer-type", []ToolCall{{Name: "weather", Arguments: `{"city":"Dhaka","days":"2"}`}}, false},
		{"unknown-tool", []ToolCall{{Name: "nope", Arguments: `{"city":"Dhaka"}`}}, false},
		{"malformed-json", []ToolCall{{Name: "weather", Arguments: `{"city":`}}, false},
		{"array-args", []ToolCall{{Name: "weather", Arguments: `[]`}}, false},
		{"no-call", nil, false},
		{"one-bad-of-two", []ToolCall{{Name: "weather", Arguments: `{"city":"Dhaka"}`}, {Name: "weather", Arguments: `{}`}}, false},
	}
	for _, required := range []any{[]any{"city"}, []string{"city"}} {
		tools[0].Parameters["required"] = required
		for _, c := range cases {
			if got := validPoolCalls(tools, c.calls); got != c.want {
				t.Errorf("%T %s: validPoolCalls=%v want %v", required, c.name, got, c.want)
			}
		}
	}
	for _, malformed := range []any{"city", []any{42}} {
		tools[0].Parameters["required"] = malformed
		if validPoolCalls(tools, cases[0].calls) {
			t.Errorf("gave credit with malformed required list %v", malformed)
		}
	}
}

func TestRecordSuccessToolCreditOnlyValid(t *testing.T) {
	p := &freePoolProvider{state: &freePoolState{stats: map[string]*freePoolModelStat{}}, now: time.Now}
	p.recordSuccess("bad", true, false, time.Millisecond, Usage{})
	p.recordSuccess("none", true, false, time.Millisecond, Usage{})
	p.recordSuccess("good", true, true, time.Millisecond, Usage{})
	for id, wantTool := range map[string]int{"bad": 0, "none": 0, "good": 1} {
		st := p.state.stats[id]
		if st.ToolAttempts != 1 || st.ToolSuccesses != wantTool {
			t.Errorf("%s: toolAttempts=%d toolSuccesses=%d want 1/%d", id, st.ToolAttempts, st.ToolSuccesses, wantTool)
		}
		if st.Successes != 1 {
			t.Errorf("%s: general success must still count, got %d", id, st.Successes)
		}
	}
	if freePoolScore(p.state.stats["bad"], true) >= freePoolScore(p.state.stats["good"], true) {
		t.Errorf("invalid tool turn must score below valid: bad=%v good=%v",
			freePoolScore(p.state.stats["bad"], true), freePoolScore(p.state.stats["good"], true))
	}
}

// F5: covered prompt tracks only reported parts.
func TestUsageCacheCovered(t *testing.T) {
	var u Usage
	u.Add(Usage{PromptTokens: 1000, PromptCacheHitTokens: 800, CacheReported: true, CacheCoveredPromptTokens: 1000})
	u.Add(Usage{PromptTokens: 9000})
	if u.PromptTokens != 10000 || u.CoveredPrompt() != 1000 {
		t.Fatalf("mixed: prompt=%d covered=%d want 10000/1000", u.PromptTokens, u.CoveredPrompt())
	}
	var z Usage
	z.Add(Usage{PromptTokens: 0, CacheReported: true})
	z.Add(Usage{PromptTokens: 9000})
	if z.CoveredPrompt() != 0 {
		t.Fatalf("zero-covered: covered=%d want 0 (unknown, not 0%% hit)", z.CoveredPrompt())
	}
	var n Usage
	n.Add(Usage{PromptTokens: 500})
	if n.CacheReported || n.CoveredPrompt() != 0 {
		t.Fatalf("unreported: reported=%v covered=%d want false/0", n.CacheReported, n.CoveredPrompt())
	}
}
