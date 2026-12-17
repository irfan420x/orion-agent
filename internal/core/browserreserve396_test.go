package core

// r396 lane A: Atlas 69856cd9 live-fail — reserve-final forced at
// 8755 used (2x8627 >= 25000) after ONE navigate step, tools
// stripped before type/click could execute, model printed the
// type call as text, type/click/title NOT done (18372 tokens).
// Classification is retrospective (click/type exits the simple
// budget only once executed), so the reserve must allow exactly
// one chain-continuation step after a single simple step when
// one more prompt itself fits the budget. Seam: Agent.Run with
// the r314 scripted provider + browser stub.

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/model"
)

// Live numbers: navigate (prompt 8627, used 8755) then the model
// must still get a tools-available step to type/click; the type
// step latches the flow complex and the final answers with the
// title. Before the fix call 2 is tool-free and type never runs.
func TestReserve396ContinuationAfterOneNavigate(t *testing.T) {
	tool := &browserStubTool289{}
	continuationNotice := ""
	prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		switch call {
		case 1:
			r := simpleBrowserStep314("res-1", "navigate", 1, 8627)
			r.Usage = model.Usage{PromptTokens: 8627, TotalTokens: 8755}
			return r, nil
		case 2:
			if len(req.Tools) == 0 {
				r := textResponse("forced final, type printed as text")
				r.Usage = model.Usage{PromptTokens: 8627, TotalTokens: 8627}
				return r, nil
			}
			for _, m := range req.Messages {
				if strings.Contains(m.Content, "chain") {
					continuationNotice = m.Content
				}
			}
			return simpleBrowserStep314("res-2", "type", 2, 8627), nil
		default:
			r := textResponse("results title read")
			r.Usage = model.Usage{PromptTokens: 8627, TotalTokens: 8627}
			return r, nil
		}
	}}
	a, _, _ := budgetTestAgent(t, prov, tool)
	a.RestoreRevealedTools([]string{"browser"})
	out, err := a.Run(context.Background(), "search duckduckgo and tell me the results title")
	if err != nil || out != "results title read" {
		t.Fatalf("continuation task = %q, %v; want type executed then title", out, err)
	}
	if prov.calls() != 3 || tool.calls.Load() != 2 {
		t.Errorf("calls/executions = %d/%d, want 3/2 (navigate, type, final)", prov.calls(), tool.calls.Load())
	}
	if !strings.Contains(continuationNotice, "ONE") {
		t.Errorf("continuation notice = %q, want it to demand chaining in ONE call", continuationNotice)
	}
}

// The continuation is exactly one step: if the model spends it on
// another simple step, reserve-final forces the tool-free final
// next, as today. Overshoot stays bounded by one prompt.
func TestReserve396ContinuationSpentOnce(t *testing.T) {
	tool := &browserStubTool289{}
	prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if len(req.Tools) == 0 {
			r := textResponse("final from evidence")
			r.Usage = model.Usage{PromptTokens: 8627, TotalTokens: 8627}
			return r, nil
		}
		r := simpleBrowserStep314(fmt.Sprintf("res-%d", call), "navigate", call, 8627)
		if call == 1 {
			r.Usage = model.Usage{PromptTokens: 8627, TotalTokens: 8755}
		}
		return r, nil
	}}
	a, _, _ := budgetTestAgent(t, prov, tool)
	a.RestoreRevealedTools([]string{"browser"})
	out, err := a.Run(context.Background(), "open the page and tell me the title")
	if err != nil || out != "final from evidence" {
		t.Fatalf("spent-continuation task = %q, %v; want forced final", out, err)
	}
	if prov.calls() != 3 || tool.calls.Load() != 2 {
		t.Errorf("calls/executions = %d/%d, want 3/2 (one continuation, then final)", prov.calls(), tool.calls.Load())
	}
}
