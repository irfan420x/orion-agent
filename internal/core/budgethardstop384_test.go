package core

// Round 384 lane B: hard budget stop before the ceiling (Atlas
// fail2 06c5c506: DDG click+type 112,313 tokens = 171% of base
// 65,536, budget reserve failed). Root cause: click/type escapes
// the 25k simple budget into the 131,072 grace ceiling, and the
// pre-step projection's response to crossing was to spend another
// prompt (tool-free forced final) that itself crosses; its
// projection also ignored tool results appended since the last
// prompt. Seam: Agent.Run with a scripted provider.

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
)

// A progressing click flow at 15k/step crosses the 131,072
// grace ceiling: since Irfan 2027-01-01 the default ceiling
// auto-extends while steps succeed instead of hard-stopping
// mid-flow, so 10 steps (150k) plus a final answer complete.
// (Explicit-ceiling hard-stop mechanics are pinned below and in
// token_ceiling_progress_test.go.)
func TestBudgetHardStopBeforeCeiling384(t *testing.T) {
	tool := &browserStubTool289{}
	prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if len(req.Tools) == 0 {
			r := textResponse("forced final past ceiling")
			r.Usage = model.Usage{PromptTokens: 15000, TotalTokens: 15000}
			return r, nil
		}
		if call <= 10 {
			return simpleBrowserStep314(fmt.Sprintf("click-%d", call), "click", call, 15000), nil
		}
		r := textResponse("clicked through")
		r.Usage = model.Usage{PromptTokens: 15000, TotalTokens: 15000}
		return r, nil
	}}
	a, _, _ := budgetTestAgent(t, prov, tool)
	a.RestoreRevealedTools([]string{"browser"})
	out, err := a.Run(context.Background(), "click through the results")
	if err != nil || out != "clicked through" {
		t.Fatalf("out/err = %q, %v; want completed past grace ceiling", out, err)
	}
	if prov.calls() != 11 || tool.calls.Load() != 10 {
		t.Errorf("calls/executions = %d/%d, want 11/10", prov.calls(), tool.calls.Load())
	}
}

type bigResultTool384 struct{ calls atomic.Int32 }

func (*bigResultTool384) Name() string        { return "datetime" }
func (*bigResultTool384) Description() string { return "big result stub" }
func (*bigResultTool384) RiskClass() permissions.Class {
	return permissions.ClassSafe
}
func (*bigResultTool384) Definition() model.ToolDefinition {
	return model.ToolDefinition{Name: "datetime", Description: "big result stub", Parameters: map[string]any{"type": "object"}}
}
func (b *bigResultTool384) Execute(_ context.Context, _ json.RawMessage) (string, error) {
	b.calls.Add(1)
	// dense varied runs: estimator ~20 tokens per 31-char run
	return strings.Repeat("abcdefghijklmnopqrstuvwxyz0123 ", 4000), nil
}

// The projection must count tool results appended since the last
// prompt (history+tools estimate), not only the last reported
// prompt: reported prompt 2k but a huge dense result appended and
// 55k used projects past 65,536, so step 2 never happens.
// Pre-fix projection was 55k+2k < ceiling and tools stayed on.
func TestBudgetHardStopCountsAppendedResult384(t *testing.T) {
	tool := &bigResultTool384{}
	prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		r := toolCallResponse(fmt.Sprintf("big-%d", call), "datetime", `{"n":1}`)
		r.Usage = model.Usage{PromptTokens: 2000, TotalTokens: 55000}
		return r, nil
	}}
	a, _, _ := budgetTestAgent(t, prov, tool)
	a.cfg.PerTurnTokenCeiling = 65536 // explicit: hard stop (default now extends on progress)
	_, err := a.Run(context.Background(), "read the huge snapshot")
	var cerr *TurnCeilingError
	if !errors.As(err, &cerr) {
		t.Fatalf("err = %v, want TurnCeilingError hard stop", err)
	}
	if cerr.Ceiling != 65536 || cerr.Used != 55000 {
		t.Errorf("ceiling/used = %d/%d, want 65536/55000", cerr.Ceiling, cerr.Used)
	}
	if prov.calls() != 1 || tool.calls.Load() != 1 {
		t.Errorf("calls/executions = %d/%d, want 1/1 (appended result counted in projection)", prov.calls(), tool.calls.Load())
	}
}

// Innocent: an under-budget click flow completes untouched, and a
// disabled ceiling never hard-stops.
func TestBudgetHardStopInnocent384(t *testing.T) {
	tool := &browserStubTool289{}
	prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if len(req.Tools) == 0 {
			t.Errorf("call %d: tools stripped under budget", call)
			return textResponse("forced"), nil
		}
		if call <= 3 {
			return simpleBrowserStep314(fmt.Sprintf("ok-%d", call), "click", call, 8000), nil
		}
		r := textResponse("clicked and done")
		r.Usage = model.Usage{PromptTokens: 8000, TotalTokens: 8000}
		return r, nil
	}}
	a, _, _ := budgetTestAgent(t, prov, tool)
	a.RestoreRevealedTools([]string{"browser"})
	if out, err := a.Run(context.Background(), "click the button"); err != nil || out != "clicked and done" {
		t.Fatalf("under-budget click flow = %q, %v; want completed", out, err)
	}

	tool2 := &browserStubTool289{}
	prov2 := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if call <= 10 {
			return simpleBrowserStep314(fmt.Sprintf("off-%d", call), "click", call, 15000), nil
		}
		r := textResponse("long flow done, ceiling off")
		r.Usage = model.Usage{PromptTokens: 15000, TotalTokens: 15000}
		return r, nil
	}}
	a2, _, _ := budgetTestAgent(t, prov2, tool2)
	a2.RestoreRevealedTools([]string{"browser"})
	a2.cfg.PerTurnTokenCeiling = -1
	if out, err := a2.Run(context.Background(), "long click flow"); err != nil || out != "long flow done, ceiling off" {
		t.Fatalf("disabled-ceiling flow = %q, %v; want completed", out, err)
	}
}
