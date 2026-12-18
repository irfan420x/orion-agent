package core

// Round 309: Vega FIX-NEEDED (note e24cc924) on browser-ceiling
// r289. interactiveFlowTool matched the raw model-supplied name,
// but execution folds it via permissions.NormalizeToolName
// (prepareToolCall), so "BROWSER"/" browser " drive the real
// browser tool yet got no ceiling grace — mid-login death for
// folded spellings. Seam: Agent.Run scripted provider, same as
// browserceiling_289_test.go, emitting a folded spelling.

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/model"
)

func TestInteractiveFlowToolFoldedNames309(t *testing.T) {
	for _, name := range []string{
		"browser", "BROWSER", "Browser", " browser ", "\tGround\n",
		"SCREENSHOT", " input", "INPUT ",
	} {
		if !interactiveFlowTool(name) {
			t.Errorf("interactiveFlowTool(%q) = false, want true (folded identity)", name)
		}
	}
	for _, name := range []string{"", "shell_exec", "browsers", " browserx", "web_search"} {
		if interactiveFlowTool(name) {
			t.Errorf("interactiveFlowTool(%q) = true, want false", name)
		}
	}
}

// A 6-step login at 15k/step emitted as " BROWSER " must get the
// same grace as exact "browser": tools offered every step, flow
// completes, one grace notice after crossing the base ceiling.
func TestFoldedBrowserLoginFlowSurvivesCeiling309(t *testing.T) {
	tool := &browserStubTool289{}
	graceNotices := 0
	prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if len(req.Tools) == 0 {
			t.Errorf("call %d: tools stripped mid-login-flow (folded name, no grace)", call)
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
			r := toolCallResponse(fmt.Sprintf("login-%d", call), " BROWSER ", fmt.Sprintf(`{"action":"click","text":"Step %d","expect_origin":"https://example.com"}`, call)) // r432 valid shape
			r.Usage = model.Usage{PromptTokens: 15000, TotalTokens: 15000}
			return r, nil
		}
		r := textResponse("logged in and verified")
		r.Usage = model.Usage{PromptTokens: 15000, TotalTokens: 15000}
		return r, nil
	}}
	a, _, _ := budgetTestAgent(t, prov, tool)
	a.RestoreRevealedTools([]string{"browser"})
	out, err := a.Run(context.Background(), "log in to the site")
	if err != nil || out != "logged in and verified" {
		t.Fatalf("folded login flow = %q, %v; want completed login, nil", out, err)
	}
	if tool.calls.Load() != 6 {
		t.Errorf("browser executions = %d, want 6", tool.calls.Load())
	}
	if graceNotices == 0 {
		t.Error("no grace notice shown after crossing the base ceiling")
	}
}
