package core

// r409 lane A: Atlas b863e479 live fail — defsel406 deployed,
// chain-force refused first plain navigate, model plain
// navigated again (escape), reserve-final + provider 400,
// type/click/title NOT done at 15933 tokens. Deterministic
// chain synthesis from owner intent, not model choice. Seam:
// Agent.Run with scripted provider + arg-capturing browser stub.

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/permissions"
)

type chainSynthStub409 struct {
	calls atomic.Int32
	args  atomic.Value // string, last executed arguments
}

func (*chainSynthStub409) Name() string        { return "browser" }
func (*chainSynthStub409) Description() string { return "browser stub" }
func (*chainSynthStub409) RiskClass() permissions.Class {
	return permissions.ClassDestructive
}
func (*chainSynthStub409) Definition() model.ToolDefinition {
	return model.ToolDefinition{Name: "browser", Description: "browser stub", Parameters: map[string]any{"type": "object"}}
}
func (b *chainSynthStub409) Execute(_ context.Context, raw json.RawMessage) (string, error) {
	b.calls.Add(1)
	b.args.Store(string(raw))
	return "results page title: orion at DuckDuckGo", nil
}
func (b *chainSynthStub409) lastArgs() string {
	if v := b.args.Load(); v != nil {
		return v.(string)
	}
	return ""
}

// plainThenTitle409 scripts the b863e479 model: plain navigate,
// then answer. Synthesis must turn that ONE call into the chain.
func plainThenTitle409() *fakeProvider {
	return &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if call == 1 {
			r := toolCallResponse("cs-1", "browser", `{"action":"navigate","url":"https://duckduckgo.com/"}`)
			r.Usage = model.Usage{PromptTokens: 8000, TotalTokens: 8000}
			return r, nil
		}
		r := textResponse("results title read")
		r.Usage = model.Usage{PromptTokens: 8000, TotalTokens: 8000}
		return r, nil
	}}
}

func TestChainSynth409PlainNavigateSynthesized(t *testing.T) {
	tool := &chainSynthStub409{}
	prov := plainThenTitle409()
	a, _, _ := budgetTestAgent(t, prov, tool)
	a.RestoreRevealedTools([]string{"browser"})
	out, err := a.Run(context.Background(), "open duckduckgo.com in the browser, type orion and click Search, then tell me the results title")
	if err != nil || out != "results title read" {
		t.Fatalf("synth task = %q, %v; want chain executed then title", out, err)
	}
	if tool.calls.Load() != 1 || prov.calls() != 2 {
		t.Errorf("executions/calls = %d/%d, want 1/2 (no refusal round-trip)", tool.calls.Load(), prov.calls())
	}
	args := tool.lastArgs()
	if !strings.Contains(args, `"value":"orion"`) || !strings.Contains(args, `"text":"Search"`) {
		t.Errorf("executed args = %s, want synthesized value=orion text=Search", args)
	}
	if strings.Contains(args, "selector") {
		t.Errorf("executed args = %s, want NO selector (defsel406 resolves default)", args)
	}
}

func TestChainSynth409QuotedValueAndLabel(t *testing.T) {
	tool := &chainSynthStub409{}
	prov := plainThenTitle409()
	a, _, _ := budgetTestAgent(t, prov, tool)
	a.RestoreRevealedTools([]string{"browser"})
	out, err := a.Run(context.Background(), `open duckduckgo.com in the browser, type "orion agent" in the search box and click the Search button, then tell me the results title`)
	if err != nil || out != "results title read" {
		t.Fatalf("quoted synth task = %q, %v", out, err)
	}
	args := tool.lastArgs()
	if !strings.Contains(args, `"value":"orion agent"`) || !strings.Contains(args, `"text":"Search"`) {
		t.Errorf("executed args = %s, want value=orion agent text=Search", args)
	}
}

// No extractable value: existing chainforce refusal + escape
// hatch unchanged (second plain navigate executes plain).
func TestChainSynth409NoValueFallsBackToEscape(t *testing.T) {
	tool := &chainSynthStub409{}
	prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if call <= 2 {
			r := toolCallResponse("cs-e", "browser", `{"action":"navigate","url":"https://duckduckgo.com/"}`)
			r.Usage = model.Usage{PromptTokens: 4000, TotalTokens: 4000}
			return r, nil
		}
		r := textResponse("page open")
		r.Usage = model.Usage{PromptTokens: 4000, TotalTokens: 4000}
		return r, nil
	}}
	a, _, _ := budgetTestAgent(t, prov, tool)
	a.RestoreRevealedTools([]string{"browser"})
	out, err := a.Run(context.Background(), "open duckduckgo.com in the browser, type in the search box and click Search")
	if err != nil || out != "page open" {
		t.Fatalf("fallback task = %q, %v; want escape plain navigate", out, err)
	}
	if tool.calls.Load() != 1 {
		t.Errorf("executions = %d, want 1 (first refused, second plain)", tool.calls.Load())
	}
	if strings.Contains(tool.lastArgs(), "value") {
		t.Errorf("executed args = %s, want plain (nothing synthesized)", tool.lastArgs())
	}
}

// Secret-looking input is never synthesized deterministically.
func TestChainSynth409SecretNotSynthesized(t *testing.T) {
	tool := &chainSynthStub409{}
	prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if call <= 2 {
			r := toolCallResponse("cs-s", "browser", `{"action":"navigate","url":"https://example.com/login"}`)
			r.Usage = model.Usage{PromptTokens: 4000, TotalTokens: 4000}
			return r, nil
		}
		r := textResponse("login page open")
		r.Usage = model.Usage{PromptTokens: 4000, TotalTokens: 4000}
		return r, nil
	}}
	a, _, _ := budgetTestAgent(t, prov, tool)
	a.RestoreRevealedTools([]string{"browser"})
	out, err := a.Run(context.Background(), "open example.com in the browser, type my password hunter2 and click Log in")
	if err != nil || out != "login page open" {
		t.Fatalf("secret task = %q, %v; want escape plain navigate", out, err)
	}
	if strings.Contains(tool.lastArgs(), "hunter2") || strings.Contains(tool.lastArgs(), "value") {
		t.Errorf("executed args = %s, want plain, secret never synthesized", tool.lastArgs())
	}
}
