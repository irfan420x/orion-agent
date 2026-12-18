package core

// Round 418 lane A: side-channel cost must not eat the browser
// turn ceiling (Atlas a5ba04bd). Live chainfirst416 retest:
// ceiling 26,699/25,000 with side=13,329 — main-loop browser work
// was only 13,370, yet the r314 simple-browser budget stopped the
// turn before type/click/title because ceilingUsedSoFar folds
// mechanical side overhead (memory selector, auto-compaction,
// extraction folded in from the previous turn) into the 25k
// enforcement total. The simple-browser budget must measure
// browser work (main + subagent); side spend stays counted in
// TurnFinished/footer, the daily budget, and the general ceiling.

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/irfan/orion/internal/model"
)

// Live shape: side=13,329 already spent before the browser work,
// main steps of 6,685. Pre-fix the reserve projection at step 2
// (13,329+6,685 used + 2x6,685 prompt >= 25,000, and used+prompt
// = 26,699 already over) strips tools and forces a final after
// one navigate. Post-fix the second browser step executes and
// the answer is delivered; TurnFinished still carries the full
// side leg in its total and breakout — nothing is hidden.
func TestSimpleBrowserBudgetExcludesSideChannel418(t *testing.T) {
	tool := &browserStubTool289{}
	var a *Agent
	prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if call == 1 {
			// Delegated work consumed mid-turn (pre-turn
			// subagent usage is reset at turn start, unlike
			// the side leg which folds in by design).
			a.AddSubagentUsage(1000)
		}
		if call >= 3 {
			// Reserve-final legitimately strips tools here
			// (main 14,370 + 2x6,685 >= 25,000); the title
			// answer is delivered from gathered evidence.
			r := textResponse("page title read")
			r.Usage = model.Usage{PromptTokens: 6685, TotalTokens: 6685}
			return r, nil
		}
		if len(req.Tools) == 0 {
			r := textResponse("forced final without evidence")
			r.Usage = model.Usage{PromptTokens: 6685, TotalTokens: 6685}
			return r, nil
		}
		return simpleBrowserStep314(fmt.Sprintf("nav-%d", call), "navigate", call, 6685), nil
	}}
	a, _, _ = budgetTestAgent(t, prov, tool)
	a.RestoreRevealedTools([]string{"browser"})
	a.AddSideChannelUsage(model.Usage{PromptTokens: 13329, TotalTokens: 13329})
	var ev ProgressEvent
	seen := false
	out, err := a.RunWithEventHandler(context.Background(), "open the page and tell me the title", func(e ProgressEvent) {
		if e.Kind == EventTurnFinished {
			ev, seen = e, true
		}
	})
	if err != nil || out != "page title read" {
		t.Fatalf("side-heavy simple browser task = %q, %v; want title delivered (side must not eat the 25k browser budget)", out, err)
	}
	if prov.calls() != 3 || tool.calls.Load() != 2 {
		t.Errorf("calls/executions = %d/%d, want 3/2 (second browser step not stripped by side spend)", prov.calls(), tool.calls.Load())
	}
	if !seen {
		t.Fatal("no TurnFinished event")
	}
	if ev.SideTokens != 13329 {
		t.Errorf("SideTokens = %d, want 13329 (side breakout stays honest)", ev.SideTokens)
	}
	// Main 3x6,685 + subagent 1,000 + side 13,329: the turn
	// total still carries every leg.
	if ev.Usage.TotalTokens != 34384 {
		t.Errorf("Usage.TotalTokens = %d, want 34384 (20055 main + 1000 subagent + 13329 side)", ev.Usage.TotalTokens)
	}
}

// The budget itself is not removed: main-loop spend alone at/over
// 25,000 still stops before further provider spend, and the
// reported Used is the browser-work total (main+subagent), not
// inflated by the side leg.
func TestSimpleBrowserBudgetStillStopsOnMainSpend418(t *testing.T) {
	tool := &browserStubTool289{}
	prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		return simpleBrowserStep314("big-1", "navigate", call, 26000), nil
	}}
	a, _, _ := budgetTestAgent(t, prov, tool)
	a.RestoreRevealedTools([]string{"browser"})
	a.AddSideChannelUsage(model.Usage{PromptTokens: 13329, TotalTokens: 13329})
	_, err := a.Run(context.Background(), "open the huge page and tell me the title")
	var cerr *TurnCeilingError
	if !errors.As(err, &cerr) {
		t.Fatalf("err = %v, want TurnCeilingError", err)
	}
	if cerr.Ceiling != 25000 || cerr.Used != 26000 {
		t.Errorf("ceiling/used = %d/%d, want 25000/26000 (main spend only, side excluded)", cerr.Ceiling, cerr.Used)
	}
	if prov.calls() != 1 || tool.calls.Load() != 1 {
		t.Errorf("calls/executions = %d/%d, want 1/1 (no further spend)", prov.calls(), tool.calls.Load())
	}
}
