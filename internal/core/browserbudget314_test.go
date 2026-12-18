package core

// Round 314 lane B P0-5: enforced <25k simple-browser budget.
// Root cause (muse-notes/browser-budget25k-314b-rootcause.md): the
// ceiling is flow-kind-blind — a read-only navigate/snapshot/extract
// task gets the same 131,072 interactive grace as a login flow, the
// 50/75% checkpoint notices never landed on main, and nothing stops
// or steers a simple browser task before it burns 26k-69k+.
// Seam: Agent.Run with a scripted provider and the r289 browser stub
// carrying real action arguments.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/model"
)

func simpleBrowserStep314(id, action string, n, tokens int) *model.ChatResponse {
	// r432: fixtures must be Parse-valid browser calls — the
	// old url-only click/type/snapshot shapes are refused by
	// the real tool and no longer latch complex/grace.
	var args string
	switch action {
	case "click":
		args = fmt.Sprintf(`{"action":"click","text":"Step %d","expect_origin":"https://example.com"}`, n)
	case "type":
		args = fmt.Sprintf(`{"action":"type","selector":"#q-%d","value":"x","expect_origin":"https://example.com"}`, n)
	case "snapshot":
		args = `{"action":"snapshot"}`
	default:
		args = fmt.Sprintf(`{"action":%q,"url":"https://example.com/%d"}`, action, n)
	}
	r := toolCallResponse(id, "browser", args)
	r.Usage = model.Usage{PromptTokens: tokens, TotalTokens: tokens}
	return r
}

// At an 8k prompt floor a simple navigate task must wrap up under
// 25k total: 2 tool steps + tool-free final = ~24k, enforced by the
// reserve-final projection, not by the 131,072 grace ceiling.
func TestSimpleBrowserBudget25kForcesFinalUnderBudget314(t *testing.T) {
	tool := &browserStubTool289{}
	totalUsed := 0
	finalNotice := ""
	prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		totalUsed += 8000
		if len(req.Tools) == 0 {
			for _, m := range req.Messages {
				if strings.Contains(m.Content, "simple browser budget") {
					finalNotice = m.Content
				}
			}
			r := textResponse("page title read")
			r.Usage = model.Usage{PromptTokens: 8000, TotalTokens: 8000}
			return r, nil
		}
		return simpleBrowserStep314(fmt.Sprintf("nav-%d", call), "navigate", call, 8000), nil
	}}
	a, _, _ := budgetTestAgent(t, prov, tool)
	a.RestoreRevealedTools([]string{"browser"})
	out, err := a.Run(context.Background(), "open the page and tell me the title")
	if err != nil || out != "page title read" {
		t.Fatalf("simple browser task = %q, %v; want forced final delivered", out, err)
	}
	if prov.calls() != 3 || tool.calls.Load() != 2 {
		t.Errorf("calls/executions = %d/%d, want 3/2 (reserve-final projection at 25k)", prov.calls(), tool.calls.Load())
	}
	if totalUsed >= 25000 {
		t.Errorf("total used = %d, want < 25000 for a simple browser task", totalUsed)
	}
	if !strings.Contains(finalNotice, "25,000") {
		t.Errorf("final notice = %q, want it to name the 25,000 simple browser budget", finalNotice)
	}
}

// At a 15k prompt floor tool+final cannot fit under 25k; enforcement
// is one tool step then forced final (overshoot bounded by one
// prompt), never a run to the grace ceiling.
func TestSimpleBrowserBudget15kPromptOneExec314(t *testing.T) {
	tool := &browserStubTool289{}
	prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if len(req.Tools) == 0 {
			r := textResponse("snapshot read")
			r.Usage = model.Usage{PromptTokens: 15000, TotalTokens: 15000}
			return r, nil
		}
		return simpleBrowserStep314(fmt.Sprintf("snap-%d", call), "snapshot", call, 15000), nil
	}}
	a, _, _ := budgetTestAgent(t, prov, tool)
	a.RestoreRevealedTools([]string{"browser"})
	out, err := a.Run(context.Background(), "snapshot the page")
	if err != nil || out != "snapshot read" {
		t.Fatalf("15k simple task = %q, %v; want forced final after one step", out, err)
	}
	if prov.calls() != 2 || tool.calls.Load() != 1 {
		t.Errorf("calls/executions = %d/%d, want 2/1", prov.calls(), tool.calls.Load())
	}
}

// Already at/over 25k before a step: stop with partial findings and
// zero further provider spend.
func TestSimpleBrowserBudgetStopNoCallWhenUsedOver314(t *testing.T) {
	tool := &browserStubTool289{}
	prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		return simpleBrowserStep314("big-1", "navigate", call, 26000), nil
	}}
	a, _, _ := budgetTestAgent(t, prov, tool)
	a.RestoreRevealedTools([]string{"browser"})
	_, err := a.Run(context.Background(), "open the huge page")
	var cerr *TurnCeilingError
	if !errors.As(err, &cerr) {
		t.Fatalf("err = %v, want TurnCeilingError", err)
	}
	if cerr.Ceiling != 25000 || cerr.Used < 25000 {
		t.Errorf("ceiling/used = %d/%d, want 25000/>=25000", cerr.Ceiling, cerr.Used)
	}
	if prov.calls() != 1 || tool.calls.Load() != 1 {
		t.Errorf("calls/executions = %d/%d, want 1/1 (no further spend)", prov.calls(), tool.calls.Load())
	}
	if !strings.Contains(cerr.PartialSummary(), "page state after step 1") {
		t.Errorf("partial summary = %q, want the gathered browser evidence", cerr.PartialSummary())
	}
}

// Checkpoint steering at 50% (12,500) and 75% (18,750) of the simple
// budget: once per tier, cheapest-evidence + no-blind-retry guidance,
// stripped from the recorded transcript.
func TestSimpleBrowserCheckpointNotices314(t *testing.T) {
	tool := &browserStubTool289{}
	// Notices persist in the request once injected, so count the
	// most copies seen in any single request: once per tier means
	// exactly one copy, and it must appear at all.
	notice50, notice75 := 0, 0
	prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		seen50, seen75 := 0, 0
		for _, m := range req.Messages {
			if strings.Contains(m.Content, "simple browser budget") && strings.Contains(m.Content, "50%") {
				seen50++
			}
			if strings.Contains(m.Content, "simple browser budget") && strings.Contains(m.Content, "75%") {
				seen75++
			}
		}
		if seen50 > notice50 {
			notice50 = seen50
		}
		if seen75 > notice75 {
			notice75 = seen75
		}
		switch call {
		case 1:
			r := simpleBrowserStep314("cp-1", "navigate", 1, 2000)
			r.Usage = model.Usage{PromptTokens: 2000, TotalTokens: 17000}
			return r, nil
		case 2:
			return simpleBrowserStep314("cp-2", "snapshot", 2, 2000), nil
		default:
			r := textResponse("done from evidence")
			r.Usage = model.Usage{PromptTokens: 2000, TotalTokens: 2000}
			return r, nil
		}
	}}
	a, mem, _ := budgetTestAgent(t, prov, tool)
	a.RestoreRevealedTools([]string{"browser"})
	out, err := a.Run(context.Background(), "read the page cheaply")
	if err != nil || out != "done from evidence" {
		t.Fatalf("checkpoint task = %q, %v", out, err)
	}
	if notice50 != 1 || notice75 != 1 {
		t.Errorf("checkpoint notices 50%%/75%% seen = %d/%d, want 1/1 (once per tier)", notice50, notice75)
	}
	for _, m := range mem.messages {
		if strings.Contains(m.Content, "simple browser budget") {
			t.Errorf("checkpoint notice leaked into recorded transcript: %q", m.Content)
		}
	}
}

// A click/type step is a complex interactive flow (login): it exits
// the simple budget and keeps the r289 grace ceiling.
func TestBrowserClickEscalatesOutOfSimpleBudget314(t *testing.T) {
	tool := &browserStubTool289{}
	prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if len(req.Tools) == 0 {
			t.Errorf("call %d: tools stripped inside a click flow", call)
			r := textResponse("forced incomplete")
			r.Usage = model.Usage{PromptTokens: 8000, TotalTokens: 8000}
			return r, nil
		}
		if call == 1 {
			return simpleBrowserStep314("esc-1", "navigate", 1, 8000), nil
		}
		if call <= 5 {
			// r432: a real valid click (text + expect_origin);
			// the old url-only click shape is refused by the
			// tool and no longer latches complex.
			r := toolCallResponse(fmt.Sprintf("esc-%d", call), "browser",
				fmt.Sprintf(`{"action":"click","text":"Step %d","expect_origin":"https://example.com"}`, call))
			r.Usage = model.Usage{PromptTokens: 8000, TotalTokens: 8000}
			return r, nil
		}
		r := textResponse("clicked through")
		r.Usage = model.Usage{PromptTokens: 8000, TotalTokens: 8000}
		return r, nil
	}}
	a, _, _ := budgetTestAgent(t, prov, tool)
	a.RestoreRevealedTools([]string{"browser"})
	out, err := a.Run(context.Background(), "open and click through")
	if err != nil || out != "clicked through" {
		t.Fatalf("click flow = %q, %v; want grace ceiling to govern", out, err)
	}
	if tool.calls.Load() != 5 {
		t.Errorf("browser executions = %d, want 5 (no 25k stop after click)", tool.calls.Load())
	}
}

// An explicit owner ceiling is respected exactly: no simple-budget
// override on top of it (r289 principle).
func TestExplicitCeilingNoSimpleBudget314(t *testing.T) {
	tool := &browserStubTool289{}
	prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if len(req.Tools) == 0 {
			t.Errorf("call %d: tools stripped under explicit ceiling", call)
			r := textResponse("forced incomplete")
			r.Usage = model.Usage{PromptTokens: 8000, TotalTokens: 8000}
			return r, nil
		}
		if call <= 4 {
			return simpleBrowserStep314(fmt.Sprintf("exp-%d", call), "navigate", call, 8000), nil
		}
		r := textResponse("read under explicit ceiling")
		r.Usage = model.Usage{PromptTokens: 8000, TotalTokens: 8000}
		return r, nil
	}}
	a, _, _ := budgetTestAgent(t, prov, tool)
	a.RestoreRevealedTools([]string{"browser"})
	a.cfg.PerTurnTokenCeiling = 65536
	out, err := a.Run(context.Background(), "open the page, explicit ceiling")
	if err != nil || out != "read under explicit ceiling" {
		t.Fatalf("explicit-ceiling task = %q, %v", out, err)
	}
	if tool.calls.Load() != 4 {
		t.Errorf("browser executions = %d, want 4 (32k > 25k allowed by owner ceiling)", tool.calls.Load())
	}
}

// Classifier seam: read-only browser actions are simple; click/type/
// unknown/malformed and desktop observation/input are complex.
func TestSimpleBrowserClassifier314(t *testing.T) {
	simple := []string{
		`{}`, `{"action":"extract"}`, `{"action":"auto"}`,
		`{"action":"navigate","url":"https://example.com"}`,
		`{"action":"snapshot"}`, `{"action":"scroll","direction":"down"}`,
		`{"action":" Navigate "}`,
	}
	for _, args := range simple {
		if !simpleBrowserCall("browser", args) || complexInteractiveCall("browser", args) {
			t.Errorf("browser %s: want simple, not complex", args)
		}
		if !simpleBrowserCall(" BROWSER ", args) {
			t.Errorf("folded BROWSER %s: want simple (r309 identity)", args)
		}
	}
	complex := []struct{ name, args string }{
		{"browser", `{"action":"click","text":"Log in"}`},
		{"browser", `{"action":"type","selector":"#q","value":"x"}`},
		{"browser", `{"action":"step"}`},
		{"browser", `not json`},
		{"ground", `{}`}, {"screenshot", `{}`}, {"input", `{}`},
	}
	for _, c := range complex {
		if simpleBrowserCall(c.name, c.args) || !complexInteractiveCall(c.name, c.args) {
			t.Errorf("%s %s: want complex, not simple", c.name, c.args)
		}
	}
	if simpleBrowserCall("web_search", `{}`) || complexInteractiveCall("web_search", `{}`) {
		t.Error("web_search: want neither simple-browser nor complex")
	}
	if got := simpleBrowserCheckpointTier(12499); got != 0 {
		t.Errorf("tier(12499) = %d, want 0", got)
	}
	if got := simpleBrowserCheckpointTier(12500); got != 50 {
		t.Errorf("tier(12500) = %d, want 50", got)
	}
	if got := simpleBrowserCheckpointTier(18750); got != 75 {
		t.Errorf("tier(18750) = %d, want 75", got)
	}
	defs := []model.ToolDefinition{{Name: "browser"}, {Name: "screenshot"}, {Name: "Ground"}, {Name: "web_search"}}
	kept := withoutExpensiveObservationTools(defs)
	if len(kept) != 2 || kept[0].Name != "browser" || kept[1].Name != "web_search" {
		t.Errorf("withheld defs = %v, want [browser web_search]", kept)
	}
	if len(defs) != 4 {
		t.Errorf("filter mutated input defs: %v", defs)
	}
}
