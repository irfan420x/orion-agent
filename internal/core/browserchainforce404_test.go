package core

// r404 lane A: Atlas 4c9d442d live fail — dedup works, model still
// no chain, ceiling 30200/25000, type/click/title NOT done. Chain
// must be forced/default, not steer. Seam: Agent.Run with the
// r314 scripted provider + browser stub.

import (
	"context"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/model"
)

// First plain navigate on a type/click task is refused before
// execution; the model then chains in ONE call and only the chain
// executes. Before the fix the plain navigate executes and its
// snapshot rides every later prompt.
func TestChainForce404FirstPlainNavigateRefused(t *testing.T) {
	tool := &browserStubTool289{}
	stubSeen := ""
	prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		switch call {
		case 1:
			r := toolCallResponse("cf-1", "browser", `{"action":"navigate","url":"https://duckduckgo.com/"}`)
			r.Usage = model.Usage{PromptTokens: 8000, TotalTokens: 8000}
			return r, nil
		case 2:
			for _, m := range req.Messages {
				if strings.Contains(m.Content, "plain navigate refused") {
					stubSeen = m.Content
				}
			}
			if stubSeen == "" {
				r := textResponse("plain navigate executed, no chain forced")
				r.Usage = model.Usage{PromptTokens: 8000, TotalTokens: 8000}
				return r, nil
			}
			r := toolCallResponse("cf-2", "browser", `{"action":"navigate","url":"https://duckduckgo.com/","selector":"input[name=q]","value":"orion","text":"Search"}`)
			r.Usage = model.Usage{PromptTokens: 8000, TotalTokens: 8000}
			return r, nil
		default:
			r := textResponse("results title read")
			r.Usage = model.Usage{PromptTokens: 8000, TotalTokens: 8000}
			return r, nil
		}
	}}
	a, _, _ := budgetTestAgent(t, prov, tool)
	a.RestoreRevealedTools([]string{"browser"})
	out, err := a.Run(context.Background(), "open duckduckgo.com in the browser, type orion and click Search, then tell me the results title")
	if err != nil || out != "results title read" {
		t.Fatalf("chainforce task = %q, %v; want chain executed then title", out, err)
	}
	if tool.calls.Load() != 1 {
		t.Errorf("executions = %d, want 1 (only the chain; plain navigate refused pre-exec)", tool.calls.Load())
	}
	if !strings.Contains(stubSeen, "selector") || !strings.Contains(stubSeen, "ONE") {
		t.Errorf("stub = %q, want it to demand the ONE-call chain with selector", stubSeen)
	}
}

// Escape hatch: a second plain navigate executes — refusal is once,
// never a loop trip or dead end (unknown selectors stay possible).
func TestChainForce404SecondPlainNavigateExecutes(t *testing.T) {
	tool := &browserStubTool289{}
	prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if call <= 2 {
			r := toolCallResponse("cf-e", "browser", `{"action":"navigate","url":"https://duckduckgo.com/"}`)
			r.Usage = model.Usage{PromptTokens: 4000, TotalTokens: 4000}
			return r, nil
		}
		r := textResponse("page open")
		r.Usage = model.Usage{PromptTokens: 4000, TotalTokens: 4000}
		return r, nil
	}}
	a, _, _ := budgetTestAgent(t, prov, tool)
	a.RestoreRevealedTools([]string{"browser"})
	out, err := a.Run(context.Background(), "open duckduckgo.com in the browser, type orion and click Search")
	if err != nil || out != "page open" {
		t.Fatalf("escape task = %q, %v; want second plain navigate executed", out, err)
	}
	if tool.calls.Load() != 1 {
		t.Errorf("executions = %d, want 1 (first refused, second executed)", tool.calls.Load())
	}
}

// Read-only/open-only turns are untouched: plain navigate executes
// first try when the task has no type/click intent.
func TestChainForce404ReadOnlyNavigateUntouched(t *testing.T) {
	tool := &browserStubTool289{}
	prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if call == 1 {
			r := toolCallResponse("cf-r", "browser", `{"action":"navigate","url":"https://duckduckgo.com/"}`)
			r.Usage = model.Usage{PromptTokens: 4000, TotalTokens: 4000}
			return r, nil
		}
		r := textResponse("homepage title")
		r.Usage = model.Usage{PromptTokens: 4000, TotalTokens: 4000}
		return r, nil
	}}
	a, _, _ := budgetTestAgent(t, prov, tool)
	a.RestoreRevealedTools([]string{"browser"})
	out, err := a.Run(context.Background(), "open duckduckgo.com in the browser and tell me the homepage title")
	if err != nil || out != "homepage title" {
		t.Fatalf("read-only task = %q, %v", out, err)
	}
	if tool.calls.Load() != 1 || prov.calls() != 2 {
		t.Errorf("executions/calls = %d/%d, want 1/2 (no refusal round-trip)", tool.calls.Load(), prov.calls())
	}
}

// The chain-continuation step offers ONLY the browser definition:
// browser-or-answer, catalogue cost shed from that prompt.
func TestChainForce404ContinuationBrowserOnly(t *testing.T) {
	defs := []model.ToolDefinition{
		{Name: "shell_exec"}, {Name: "browser"}, {Name: "web_search"}, {Name: "BROWSER"},
	}
	got := onlyBrowserToolDefs404(defs)
	if len(got) != 2 {
		t.Fatalf("onlyBrowserToolDefs404 = %v, want the 2 browser-folded defs", got)
	}
	for _, d := range got {
		if !strings.EqualFold(d.Name, "browser") {
			t.Errorf("kept non-browser def %q", d.Name)
		}
	}
	if onlyBrowserToolDefs404(nil) != nil {
		t.Errorf("nil defs must stay nil")
	}
}
