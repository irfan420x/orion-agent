package core

// Token-ceiling progress extension (Irfan 2027-01-01): the
// BUILT-IN default ceiling must not stop a turn mid-work while
// tool steps are succeeding (live case: stopped after 3 files
// at 54,382/65,536); it auto-extends per progress. Stops remain
// for repeated failure / no progress, and an explicit owner
// ceiling keeps its exact hard-stop semantics. Seam: Agent.Run
// with a scripted provider; expected values are literals.

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/irfan/orion/internal/model"
)

// Progress past the default ceiling continues: four successful
// 30k-token tool steps (120k cumulative, past 65,536) then a
// final answer completes instead of a ceiling stop.
func TestDefaultCeilingExtendsWhileProgressing(t *testing.T) {
	tool := &ceilingTool{}
	prov := &fakeProvider{chatFn: func(call int, _ model.ChatRequest) (*model.ChatResponse, error) {
		if call <= 4 {
			r := usageToolResponse(fmt.Sprintf("c%d", call), 30000)
			// Simulate distinct tasks. Repeating the same successful read
			// must not unlock another extension.
			r.Message.ToolCalls[0].Arguments = fmt.Sprintf(`{"n":%d}`, call)
			return r, nil
		}
		r := textResponse("finished past ceiling")
		r.Usage = model.Usage{PromptTokens: 30000, TotalTokens: 30000}
		return r, nil
	}}
	a, _, _ := budgetTestAgent(t, prov, tool)
	out, err := a.Run(context.Background(), "write the files")
	if err != nil || out != "finished past ceiling" {
		t.Fatalf("progressing turn = %q, %v; want finished past ceiling, nil", out, err)
	}
	if tool.calls.Load() != 4 {
		t.Errorf("tool executions = %d, want 4 (no mid-work ceiling stop)", tool.calls.Load())
	}
}

// No progress past the default ceiling still stops: varied
// failures (same-error guard not tripped) earn no extension, so
// the projection hard stop fires at 60k used + 30k next prompt.
func TestDefaultCeilingStopsWithoutProgress(t *testing.T) {
	tool := &argErrorTool{}
	prov := &fakeProvider{chatFn: func(call int, _ model.ChatRequest) (*model.ChatResponse, error) {
		r := toolCallResponse(fmt.Sprintf("c%d", call), "calculator",
			fmt.Sprintf(`{"err":"distinct failure %d happened"}`, call))
		r.Usage = model.Usage{PromptTokens: 30000, TotalTokens: 30000}
		return r, nil
	}}
	a, _, _ := budgetTestAgent(t, prov, tool)
	_, err := a.Run(context.Background(), "keep failing differently")
	var ceilErr *TurnCeilingError
	if !errors.As(err, &ceilErr) {
		t.Fatalf("err = %v (%T), want *TurnCeilingError", err, err)
	}
	if ceilErr.Ceiling != 65536 || ceilErr.Used != 60000 {
		t.Errorf("ceiling/used = %d/%d, want 65536/60000", ceilErr.Ceiling, ceilErr.Used)
	}
	if prov.calls() != 2 {
		t.Errorf("provider calls = %d, want 2", prov.calls())
	}
}

// Repeated identical failure stops via the fail-loop guard even
// though each step also burns ceiling budget: stop on repeated
// failure, not on tokens.
func TestRepeatedFailureStopsPastCeiling(t *testing.T) {
	tool := &argErrorTool{}
	prov := &fakeProvider{chatFn: func(call int, _ model.ChatRequest) (*model.ChatResponse, error) {
		r := toolCallResponse(fmt.Sprintf("c%d", call), "calculator",
			fmt.Sprintf(`{"err":"same boom","attempt":%d}`, call))
		r.Usage = model.Usage{PromptTokens: 10000, TotalTokens: 10000}
		return r, nil
	}}
	a, _, _ := budgetTestAgent(t, prov, tool)
	_, err := a.Run(context.Background(), "retry the same thing")
	var loopErr *FailLoopError
	if !errors.As(err, &loopErr) || !loopErr.SameError {
		t.Fatalf("err = %v (%T), want same-error *FailLoopError", err, err)
	}
	if prov.calls() != 3 || tool.calls.Load() != 3 {
		t.Errorf("provider/tool calls = %d/%d, want 3/3", prov.calls(), tool.calls.Load())
	}
}

// Explicit owner ceiling is exact: successful progress does NOT
// extend it; the hard stop fires before the crossing step.
func TestExplicitCeilingStillHardStops(t *testing.T) {
	tool := &ceilingTool{}
	prov := &fakeProvider{chatFn: func(call int, _ model.ChatRequest) (*model.ChatResponse, error) {
		return usageToolResponse(fmt.Sprintf("c%d", call), 30000), nil
	}}
	a, _, _ := budgetTestAgent(t, prov, tool)
	a.cfg.PerTurnTokenCeiling = 65536
	_, err := a.Run(context.Background(), "do the long thing")
	var ceilErr *TurnCeilingError
	if !errors.As(err, &ceilErr) {
		t.Fatalf("err = %v (%T), want *TurnCeilingError", err, err)
	}
	if ceilErr.Ceiling != 65536 || ceilErr.Used != 60000 {
		t.Errorf("ceiling/used = %d/%d, want 65536/60000", ceilErr.Ceiling, ceilErr.Used)
	}
	if prov.calls() != 2 || tool.calls.Load() != 2 {
		t.Errorf("provider/tool calls = %d/%d, want 2/2", prov.calls(), tool.calls.Load())
	}
}
