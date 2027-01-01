package core

// Per-turn token ceiling + same-error stop (Atlas assignment
// 2026-12-16, token contract D1). Seams: Agent.Run with a scripted
// provider (public boundary) and maxHistoryTokens derivation.
// Expected values are literals from the contract (cap 65,536),
// not recomputed from implementation constants.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/permissions"
	"github.com/irfan/orion/internal/tools"
)

// S1 negative: derived budget is capped at 65,536 even on a huge
// window (contract B1). Innocent: small window and explicit
// override above the cap are unchanged (B2/B4).
func TestDerivedHistoryBudgetCappedAt65536(t *testing.T) {
	for _, tc := range []struct{ window, want int }{
		{1048576, 65536}, // or-free fallback window: was 524,288
		{262144, 65536},  // was 131,072
		{131072, 65536},  // exactly at cap, unchanged
		{65536, 32768},   // small window: ceiling, not floor
	} {
		cfg := testConfig(5)
		cfg.MaxHistoryTokens = 0
		a := newTestAgent(t, cfg, &windowProvider{fakeProvider: &fakeProvider{}, window: tc.window}, tools.NewRegistry(), newFakeStore())
		if got := a.HistoryBudget(); got != tc.want {
			t.Errorf("window %d: HistoryBudget() = %d, want %d", tc.window, got, tc.want)
		}
	}
	cfg := testConfig(5)
	cfg.MaxHistoryTokens = 200000 // explicit owner override wins over cap
	a := newTestAgent(t, cfg, &windowProvider{fakeProvider: &fakeProvider{}, window: 1048576}, tools.NewRegistry(), newFakeStore())
	if got := a.HistoryBudget(); got != 200000 {
		t.Errorf("explicit override: HistoryBudget() = %d, want 200000", got)
	}
}

// ceilingTool counts executions; always succeeds. Registered as
// datetime: a core (always-offered) non-dedupable tool, so
// identical repeats execute — these tests measure ceiling/step
// accounting per execution and that tools stay offered.
type ceilingTool struct{ calls atomic.Int32 }

func (*ceilingTool) Name() string        { return "datetime" }
func (*ceilingTool) Description() string { return "ceiling stub" }
func (*ceilingTool) RiskClass() permissions.Class {
	return permissions.ClassSafe
}
func (*ceilingTool) Definition() model.ToolDefinition {
	return model.ToolDefinition{Name: "datetime", Description: "ceiling stub", Parameters: map[string]any{"type": "object"}}
}
func (c *ceilingTool) Execute(_ context.Context, _ json.RawMessage) (string, error) {
	c.calls.Add(1)
	return "ok result", nil
}

func usageToolResponse(id string, tokens int) *model.ChatResponse {
	r := toolCallResponse(id, "datetime", `{"n":1}`)
	r.Usage = model.Usage{PromptTokens: tokens, TotalTokens: tokens}
	return r
}

// Negative: cumulative turn usage reaching the 65,536 ceiling
// stops the turn before executing the pending tool call / making
// another provider call, with a typed honest error.
func TestPerTurnCeilingStopsBeforeNextSpend(t *testing.T) {
	tool := &ceilingTool{}
	prov := &fakeProvider{chatFn: func(call int, _ model.ChatRequest) (*model.ChatResponse, error) {
		return usageToolResponse(fmt.Sprintf("c%d", call), 30000), nil
	}}
	a, _, _ := budgetTestAgent(t, prov, tool)
	a.cfg.PerTurnTokenCeiling = 65536 // explicit: hard stop (default now extends on progress)
	_, err := a.Run(context.Background(), "do the long thing")
	var ceilErr *TurnCeilingError
	if !errors.As(err, &ceilErr) {
		t.Fatalf("err = %v (%T), want *TurnCeilingError", err, err)
	}
	// r384 hard stop: 60k used + 30k next prompt projects past
	// 65,536, so step 3 never happens and total stays under it.
	if ceilErr.Ceiling != 65536 || ceilErr.Used != 60000 {
		t.Errorf("ceiling/used = %d/%d, want 65536/60000 (stopped before ceiling)", ceilErr.Ceiling, ceilErr.Used)
	}
	if prov.calls() != 2 {
		t.Errorf("provider calls = %d, want 2 (no extra call after crossing)", prov.calls())
	}
	if tool.calls.Load() != 2 {
		t.Errorf("tool executions = %d, want 2 (pending call at ceiling not executed)", tool.calls.Load())
	}
	if !strings.Contains(err.Error(), "ceiling") {
		t.Errorf("error %q does not name the ceiling", err)
	}
}

// Innocent: an ordinary turn under the ceiling completes; a final
// answer that itself crosses the ceiling is delivered (spend is
// already done, no further call is made); an explicit higher
// ceiling / disabled ceiling lets a long turn finish.
func TestPerTurnCeilingInnocentCases(t *testing.T) {
	// Under ceiling: tool step then final answer.
	tool := &ceilingTool{}
	prov := &fakeProvider{chatFn: func(call int, _ model.ChatRequest) (*model.ChatResponse, error) {
		if call == 1 {
			return usageToolResponse("c1", 10000), nil
		}
		r := textResponse("done")
		r.Usage = model.Usage{PromptTokens: 10000, TotalTokens: 10000}
		return r, nil
	}}
	a, _, _ := budgetTestAgent(t, prov, tool)
	out, err := a.Run(context.Background(), "ordinary task")
	if err != nil || out != "done" {
		t.Fatalf("under-ceiling turn = %q, %v; want done, nil", out, err)
	}

	// Final answer crossing the ceiling is still delivered.
	prov2 := &fakeProvider{chatFn: func(call int, _ model.ChatRequest) (*model.ChatResponse, error) {
		r := textResponse("big final answer")
		r.Usage = model.Usage{PromptTokens: 90000, TotalTokens: 90000}
		return r, nil
	}}
	a2, _, _ := budgetTestAgent(t, prov2, &ceilingTool{})
	out, err = a2.Run(context.Background(), "one big answer")
	if err != nil || out != "big final answer" {
		t.Fatalf("final-answer-over-ceiling = %q, %v; want delivered, nil", out, err)
	}

	// Explicit higher ceiling and disabled ceiling.
	for _, ceiling := range []int{200000, -1} {
		tool3 := &ceilingTool{}
		prov3 := &fakeProvider{chatFn: func(call int, _ model.ChatRequest) (*model.ChatResponse, error) {
			if call <= 3 {
				return usageToolResponse(fmt.Sprintf("c%d", call), 30000), nil
			}
			return textResponse("finished long task"), nil
		}}
		a3, _, _ := budgetTestAgent(t, prov3, tool3)
		a3.cfg.PerTurnTokenCeiling = ceiling
		out, err = a3.Run(context.Background(), "long task")
		if err != nil || out != "finished long task" {
			t.Fatalf("ceiling %d: = %q, %v; want finished, nil", ceiling, out, err)
		}
	}
}

// argErrorTool fails with an error text chosen by its argument,
// so tests can vary arguments while keeping the error identical
// (or vary the error while keeping the shape).
type argErrorTool struct{ calls atomic.Int32 }

func (*argErrorTool) Name() string        { return "calculator" }
func (*argErrorTool) Description() string { return "arg error stub" }
func (*argErrorTool) RiskClass() permissions.Class {
	return permissions.ClassSafe
}
func (*argErrorTool) Definition() model.ToolDefinition {
	return model.ToolDefinition{Name: "calculator", Description: "arg error stub", Parameters: map[string]any{"type": "object"}}
}
func (e *argErrorTool) Execute(_ context.Context, args json.RawMessage) (string, error) {
	e.calls.Add(1)
	var p struct {
		Err string `json:"err"`
	}
	_ = json.Unmarshal(args, &p)
	if p.Err == "" {
		return "ok result", nil
	}
	return "", errors.New(p.Err)
}

// Negative: the identical tool error three times in one turn —
// even with different arguments each time, which the identical-
// call guard cannot see — stops the loop honestly.
func TestSameErrorStopAcrossVaryingArguments(t *testing.T) {
	tool := &argErrorTool{}
	prov := &fakeProvider{chatFn: func(call int, _ model.ChatRequest) (*model.ChatResponse, error) {
		return toolCallResponse(fmt.Sprintf("c%d", call), "calculator",
			fmt.Sprintf(`{"err":"screenshot failed: no vision model","attempt":%d}`, call)), nil
	}}
	a, _, _ := budgetTestAgent(t, prov, tool)
	_, err := a.Run(context.Background(), "keep trying")
	var loopErr *FailLoopError
	if !errors.As(err, &loopErr) {
		t.Fatalf("err = %v (%T), want *FailLoopError", err, err)
	}
	if !loopErr.SameError {
		t.Errorf("FailLoopError.SameError = false, want true (same-error stop)")
	}
	if prov.calls() != 3 || tool.calls.Load() != 3 {
		t.Errorf("provider/tool calls = %d/%d, want 3/3 (stop after 3rd identical error, no 4th step)",
			prov.calls(), tool.calls.Load())
	}
	if !strings.Contains(err.Error(), "screenshot failed") {
		t.Errorf("error %q does not carry the repeated failure", err)
	}
}

// Innocent: different errors do not trip the same-error stop, and
// two identical errors followed by success complete normally.
func TestSameErrorStopInnocentCases(t *testing.T) {
	// Three different errors, then a final answer.
	tool := &argErrorTool{}
	prov := &fakeProvider{chatFn: func(call int, _ model.ChatRequest) (*model.ChatResponse, error) {
		if call <= 3 {
			return toolCallResponse(fmt.Sprintf("c%d", call), "calculator",
				fmt.Sprintf(`{"err":"distinct failure %d happened"}`, call)), nil
		}
		return textResponse("recovered"), nil
	}}
	a, _, _ := budgetTestAgent(t, prov, tool)
	out, err := a.Run(context.Background(), "varied failures")
	if err != nil || out != "recovered" {
		t.Fatalf("different-errors turn = %q, %v; want recovered, nil", out, err)
	}

	// Same error twice, then success, then final answer.
	tool2 := &argErrorTool{}
	prov2 := &fakeProvider{chatFn: func(call int, _ model.ChatRequest) (*model.ChatResponse, error) {
		switch call {
		case 1, 2:
			return toolCallResponse(fmt.Sprintf("c%d", call), "calculator",
				fmt.Sprintf(`{"err":"transient glitch","attempt":%d}`, call)), nil
		case 3:
			return toolCallResponse("c3", "calculator", `{"err":""}`), nil
		default:
			return textResponse("done after glitch"), nil
		}
	}}
	a2, _, _ := budgetTestAgent(t, prov2, tool2)
	out, err = a2.Run(context.Background(), "glitch then ok")
	if err != nil || out != "done after glitch" {
		t.Fatalf("two-same-errors-then-success = %q, %v; want done, nil", out, err)
	}
}
