package core

// Round 289: ceiling projection vs multi-step browser/login flow.
// Root cause (muse-notes/browser-ceiling-289-rootcause.md): the
// flow-blind 65,536 default ceiling + pre-step projection strips
// tools after ~3-4 steps at a realistic prompt, mid-login, before
// submit/verify. Seam: Agent.Run with a scripted provider and a
// stub interactive tool named "browser".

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

type browserStubTool289 struct{ calls atomic.Int32 }

func (*browserStubTool289) Name() string        { return "browser" }
func (*browserStubTool289) Description() string { return "browser stub" }
func (*browserStubTool289) RiskClass() permissions.Class {
	return permissions.ClassDestructive
}
func (*browserStubTool289) Definition() model.ToolDefinition {
	return model.ToolDefinition{Name: "browser", Description: "browser stub", Parameters: map[string]any{"type": "object"}}
}
func (b *browserStubTool289) Execute(_ context.Context, _ json.RawMessage) (string, error) {
	n := b.calls.Add(1)
	return fmt.Sprintf("page state after step %d", n), nil
}

func browserStep289(id string, step, tokens int) *model.ChatResponse {
	r := toolCallResponse(id, "browser", fmt.Sprintf(`{"action":"click","text":"Step %d","expect_origin":"https://example.com"}`, step)) // r432: valid click shape
	r.Usage = model.Usage{PromptTokens: tokens, TotalTokens: tokens}
	return r
}

// A login flow at 15k/step needs 6 tool steps (open, snapshot,
// type user, type password, submit, verify). Under the old
// projection, step 5 (60k used + 15k prompt >= 65,536) was forced
// tool-free mid-login. With the interactive-flow grace it must
// complete, tools offered on every step, with one grace notice.
func TestBrowserLoginFlowSurvivesCeilingProjection289(t *testing.T) {
	tool := &browserStubTool289{}
	graceNotices := 0
	prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if len(req.Tools) == 0 {
			t.Errorf("call %d: tools stripped mid-login-flow", call)
			r := textResponse("forced incomplete answer")
			r.Usage = model.Usage{PromptTokens: 15000, TotalTokens: 15000}
			return r, nil
		}
		for _, m := range req.Messages {
			if strings.Contains(m.Content, "Finish the current browser/computer flow") {
				graceNotices++
			}
		}
		if call <= 6 {
			return browserStep289(fmt.Sprintf("login-%d", call), call, 15000), nil
		}
		r := textResponse("logged in and verified")
		r.Usage = model.Usage{PromptTokens: 15000, TotalTokens: 15000}
		return r, nil
	}}
	a, _, _ := budgetTestAgent(t, prov, tool)
	a.RestoreRevealedTools([]string{"browser"})
	out, err := a.Run(context.Background(), "log in to the site")
	if err != nil || out != "logged in and verified" {
		t.Fatalf("login flow = %q, %v; want completed login, nil", out, err)
	}
	if tool.calls.Load() != 6 {
		t.Errorf("browser executions = %d, want 6", tool.calls.Load())
	}
	if graceNotices == 0 {
		t.Error("no grace notice shown after crossing the base ceiling")
	}
}

// Past the grace ceiling: at 30k/step a progressing flow
// auto-extends the default ceiling (Irfan 2027-01-01) instead
// of hard-stopping at 131,072, so 6 steps (180k) complete.
func TestBrowserFlowGraceStillBounded289(t *testing.T) {
	tool := &browserStubTool289{}
	prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if len(req.Tools) == 0 {
			r := textResponse("wrapped up at grace ceiling")
			r.Usage = model.Usage{PromptTokens: 30000, TotalTokens: 30000}
			return r, nil
		}
		if call <= 6 {
			return browserStep289(fmt.Sprintf("loop-%d", call), call, 30000), nil
		}
		r := textResponse("flow finished past grace")
		r.Usage = model.Usage{PromptTokens: 30000, TotalTokens: 30000}
		return r, nil
	}}
	a, _, _ := budgetTestAgent(t, prov, tool)
	a.RestoreRevealedTools([]string{"browser"})
	out, err := a.Run(context.Background(), "long browser flow")
	if err != nil || out != "flow finished past grace" {
		t.Fatalf("out/err = %q, %v; want completed past grace ceiling", out, err)
	}
	if prov.calls() != 7 || tool.calls.Load() != 6 {
		t.Errorf("calls/executions = %d/%d, want 7/6", prov.calls(), tool.calls.Load())
	}
}

// An explicit owner ceiling is respected exactly: no grace even
// inside a browser flow.
func TestExplicitCeilingNoBrowserGrace289(t *testing.T) {
	tool := &browserStubTool289{}
	prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if len(req.Tools) == 0 {
			r := textResponse("stopped at explicit ceiling")
			r.Usage = model.Usage{PromptTokens: 15000, TotalTokens: 15000}
			return r, nil
		}
		return browserStep289(fmt.Sprintf("exp-%d", call), call, 15000), nil
	}}
	a, _, _ := budgetTestAgent(t, prov, tool)
	a.RestoreRevealedTools([]string{"browser"})
	a.cfg.PerTurnTokenCeiling = 65536
	_, err := a.Run(context.Background(), "log in, explicit ceiling")
	var cerr *TurnCeilingError
	if !errors.As(err, &cerr) || cerr.Ceiling != 65536 || cerr.Used != 60000 {
		t.Fatalf("explicit ceiling err = %v, want TurnCeilingError 65536/60000", err)
	}
	// 15k steps: r384 hard stop before call 5 (60k+15k>=65,536).
	if prov.calls() != 4 || tool.calls.Load() != 4 {
		t.Errorf("calls/executions = %d/%d, want 4/4 (no grace on explicit ceiling)", prov.calls(), tool.calls.Load())
	}
}
