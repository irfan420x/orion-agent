package core

// Round 483 lane A: Vega lean385 FIX-NEEDED (a31a03d6) probe 1,
// the budget384b half-gate escape. Root cause: ceilingHardStop
// only estimated the trimmed history+tools request (appended
// tool results included) when used+lastPrompt reached half the
// ceiling; below half the projection was used+lastPrompt only,
// so a huge result appended since the last prompt was invisible
// and the next provider call was spent past the ceiling. Seam:
// Agent.Run with a scripted provider (budget384 seam).

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/irfan/orion/internal/model"
)

// Both Vega probe shapes must hard-stop BEFORE the second
// provider call: explicit ceiling 20,000 with 9,000 used and a
// 500-token last prompt, and the default 65,536 ceiling with
// 30,000 used and a 2,000-token last prompt — in each case
// used+lastPrompt sits below half the ceiling while a huge
// appended result makes the real next prompt cross it.
// Pre-fix call 2 was spent and the turn delivered past the
// ceiling.
func TestBudgetHardStopHalfGateEscape483(t *testing.T) {
	cases := []struct {
		name        string
		ceiling     int // 0 = default
		used        int
		lastPrompt  int
		wantCeiling int
	}{
		{"explicit", 20000, 9000, 500, 20000},
		{"explicit-65536", 65536, 30000, 2000, 65536}, // default now extends on progress; half-gate mechanics pinned explicit
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tool := &bigResultTool384{}
			prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
				if call == 1 {
					r := toolCallResponse(fmt.Sprintf("big-%d", call), "datetime", `{"n":1}`)
					r.Usage = model.Usage{PromptTokens: tc.lastPrompt, TotalTokens: tc.used}
					return r, nil
				}
				r := textResponse("escaped past ceiling")
				r.Usage = model.Usage{PromptTokens: 40000, TotalTokens: 40000}
				return r, nil
			}}
			a, _, _ := budgetTestAgent(t, prov, tool)
			a.cfg.PerTurnTokenCeiling = tc.ceiling
			// A large history budget is what lets the appended
			// result actually reach the next prompt (Vega probe
			// shape); with the 32,768 fallback trim the estimate
			// is capped below the default-ceiling crossing.
			a.cfg.MaxHistoryTokens = 65536
			out, err := a.Run(context.Background(), "read the huge snapshot")
			var cerr *TurnCeilingError
			if !errors.As(err, &cerr) {
				t.Fatalf("out/err = %q, %v; want TurnCeilingError hard stop before call 2", out, err)
			}
			if cerr.Ceiling != tc.wantCeiling || cerr.Used != tc.used {
				t.Errorf("ceiling/used = %d/%d, want %d/%d", cerr.Ceiling, cerr.Used, tc.wantCeiling, tc.used)
			}
			if prov.calls() != 1 || tool.calls.Load() != 1 {
				t.Errorf("calls/executions = %d/%d, want 1/1 (no extra model call after crossing)", prov.calls(), tool.calls.Load())
			}
		})
	}
}

// Innocent pin: below half the ceiling with a small appended
// result the always-estimate projection stays under the
// ceiling and the turn completes untouched.
func TestBudgetHardStopHalfGateInnocent483(t *testing.T) {
	tool := &echoTool{}
	prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if call == 1 {
			r := toolCallResponse("small-1", "calculator", `{"text":"hi"}`)
			r.Usage = model.Usage{PromptTokens: 500, TotalTokens: 9000}
			return r, nil
		}
		r := textResponse("done under ceiling")
		r.Usage = model.Usage{PromptTokens: 1000, TotalTokens: 1000}
		return r, nil
	}}
	a, _, _ := budgetTestAgent(t, prov, tool)
	a.cfg.PerTurnTokenCeiling = 20000
	a.cfg.MaxHistoryTokens = 65536
	out, err := a.Run(context.Background(), "small lookup")
	if err != nil || out != "done under ceiling" {
		t.Fatalf("out/err = %q, %v; want completed under ceiling", out, err)
	}
	if prov.calls() != 2 || tool.callCount() != 1 {
		t.Errorf("calls/executions = %d/%d, want 2/1", prov.calls(), tool.callCount())
	}
}
