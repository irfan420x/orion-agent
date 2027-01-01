package core

// Round 222: pre-step ceiling projection. Root cause: the ceiling
// was checked only after a provider response, and the soft step
// budget (8) fires at step 9 — past the ceiling at any prompt
// above ~7.3k — so a simple turn at ~14k/step died at 75,486
// (Atlas CLI proof, main b60225ee) with pending calls discarded
// and no answer. Seam: Agent.Run with a scripted provider; the
// provider answers only when no tools are offered, modelling a
// model forced to answer from evidence in hand.

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/irfan/orion/internal/model"
)

// Negative: 30k + 30k tool steps; projecting the next prompt
// (60k used + 30k next prompt >= 65,536 ceiling) must hard-stop
// before step 3 (r384: the old forced-final step spent a crossing
// prompt and delivered at 90k, 137% of ceiling). Terminal is a
// TurnCeilingError with partial findings, total under ceiling.
func TestCeilingProjectionForcesFinalAnswer222(t *testing.T) {
	tool := &ceilingTool{}
	prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if len(req.Tools) == 0 {
			t.Errorf("call %d: tools stripped before projection crossed ceiling", call)
		}
		return usageToolResponse(fmt.Sprintf("c%d", call), 30000), nil
	}}
	a, _, _ := budgetTestAgent(t, prov, tool)
	a.cfg.PerTurnTokenCeiling = 65536 // explicit: hard stop (default now extends on progress)
	_, err := a.Run(context.Background(), "simple turn that wanders")
	var cerr *TurnCeilingError
	if !errors.As(err, &cerr) || cerr.Ceiling != 65536 || cerr.Used != 60000 {
		t.Fatalf("projected-ceiling err = %v, want TurnCeilingError 65536/60000", err)
	}
	if prov.calls() != 2 || tool.calls.Load() != 2 {
		t.Errorf("provider/tool calls = %d/%d, want 2/2 (no extra call after crossing)",
			prov.calls(), tool.calls.Load())
	}
}

// Innocent: projection under the ceiling leaves tools offered;
// a disabled ceiling never forces a final answer.
func TestCeilingProjectionInnocent222(t *testing.T) {
	// Under projection: 10k used + 10k last prompt << 65,536.
	tool := &ceilingTool{}
	prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if len(req.Tools) == 0 {
			t.Errorf("call %d: tools stripped under ceiling projection", call)
		}
		if call == 1 {
			return usageToolResponse("c1", 10000), nil
		}
		r := textResponse("done")
		r.Usage = model.Usage{PromptTokens: 10000, TotalTokens: 10000}
		return r, nil
	}}
	a, _, _ := budgetTestAgent(t, prov, tool)
	if out, err := a.Run(context.Background(), "ordinary task"); err != nil || out != "done" {
		t.Fatalf("under-projection turn = %q, %v; want done, nil", out, err)
	}

	// Disabled ceiling: same 30k+30k shape keeps tools on step 3.
	tool2 := &ceilingTool{}
	prov2 := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if len(req.Tools) == 0 {
			t.Errorf("call %d: tools stripped with ceiling disabled", call)
		}
		if call <= 2 {
			return usageToolResponse(fmt.Sprintf("c%d", call), 30000), nil
		}
		return textResponse("finished"), nil
	}}
	a2, _, _ := budgetTestAgent(t, prov2, tool2)
	a2.cfg.PerTurnTokenCeiling = -1
	if out, err := a2.Run(context.Background(), "long task, ceiling off"); err != nil || out != "finished" {
		t.Fatalf("disabled-ceiling turn = %q, %v; want finished, nil", out, err)
	}
}

// Side-channel + subagent legs: usage added outside the main loop
// counts in the projection, not only after the next full prompt
// is paid (subagent tokens were finishTurn-only, invisible to the
// ceiling). 20k main + 15k side + 15k subagent + 20k next prompt
// projects past 65,536, so the r384 hard stop binds before step 2.
func TestCeilingProjectionCountsSideChannel222(t *testing.T) {
	tool := &ceilingTool{}
	var a *Agent
	prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if call == 1 {
			a.AddSubagentUsage(15000)
			return usageToolResponse("c1", 20000), nil
		}
		if len(req.Tools) > 0 {
			return usageToolResponse(fmt.Sprintf("c%d", call), 20000), nil
		}
		r := textResponse("side-aware answer")
		r.Usage = model.Usage{PromptTokens: 20000, TotalTokens: 20000}
		return r, nil
	}}
	a, _, _ = budgetTestAgent(t, prov, tool)
	a.cfg.PerTurnTokenCeiling = 65536 // explicit: hard stop (default now extends on progress)
	a.AddSideChannelUsage(model.Usage{PromptTokens: 15000, TotalTokens: 15000})
	_, err := a.Run(context.Background(), "task with subagent spend")
	var cerr *TurnCeilingError
	if !errors.As(err, &cerr) || cerr.Ceiling != 65536 || cerr.Used != 50000 {
		t.Fatalf("side-channel projection err = %v, want TurnCeilingError 65536/50000", err)
	}
	if prov.calls() != 1 || tool.calls.Load() != 1 {
		t.Errorf("provider/tool calls = %d/%d, want 1/1", prov.calls(), tool.calls.Load())
	}
}
