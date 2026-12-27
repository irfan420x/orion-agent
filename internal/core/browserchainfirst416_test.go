package core

// F19: neighbouring classifier/read-only/secret coverage formerly
// r416. Synthesis/completion/reserve-synth expectations are
// removed; explicit-step behaviour is in f19_norewrite_test.go.
// Seam: Agent.Run with scripted provider + arg-capturing stub.

import (
	"context"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/model"
)

// oneCall416 scripts a model whose first call is the given
// browser arguments, then answers. Usage mirrors the ~8k
// prompt floor behind the Atlas 24,467 total.
func oneCall416(args string) *fakeProvider {
	return &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if call == 1 {
			r := toolCallResponse("cf-1", "browser", args)
			r.Usage = model.Usage{PromptTokens: 8000, TotalTokens: 8000}
			return r, nil
		}
		r := textResponse("results title read")
		r.Usage = model.Usage{PromptTokens: 8000, TotalTokens: 8000}
		return r, nil
	}}
}

func runChainFirst416(t *testing.T, input, firstArgs string) (*chainSynthStub409, *fakeProvider, string) {
	t.Helper()
	tool := &chainSynthStub409{}
	prov := oneCall416(firstArgs)
	a, _, _ := budgetTestAgent(t, prov, tool)
	a.RestoreRevealedTools([]string{"browser"})
	out, err := a.Run(context.Background(), input)
	if err != nil {
		t.Fatalf("task %q = %v", input, err)
	}
	return tool, prov, out
}

// Classifier: navigate carrying value/text legs is click/type
// work (complex, exits the simple reserve); plain and
// selector-only navigate stay simple.
func TestChainFirst416NavigateLegsComplex(t *testing.T) {
	complex := []string{
		`{"action":"navigate","url":"https://example.com","value":"x"}`,
		`{"action":"navigate","url":"https://example.com","text":"Search"}`,
		`{"action":"navigate","url":"https://example.com","selector":"#q","value":"x","text":"Search"}`,
	}
	for _, args := range complex {
		if simpleBrowserCall("browser", args) || !complexInteractiveCall("browser", args) {
			t.Errorf("browser %s: want complex, not simple", args)
		}
	}
	simple := []string{
		`{"action":"navigate","url":"https://example.com"}`,
		`{"action":"navigate","url":"https://example.com","selector":"#q"}`,
		`{"action":"navigate","url":"https://example.com","value":"","text":""}`,
	}
	for _, args := range simple {
		if !simpleBrowserCall("browser", args) || complexInteractiveCall("browser", args) {
			t.Errorf("browser %s: want simple, not complex", args)
		}
	}
}

// Innocent read-only turn is untouched: plain navigate executes
// plain, no legs synthesized.
func TestChainFirst416ReadOnlyUntouched(t *testing.T) {
	tool, prov, _ := runChainFirst416(t,
		"open duckduckgo.com in the browser and tell me the homepage title",
		`{"action":"navigate","url":"https://duckduckgo.com/"}`)
	if tool.calls.Load() != 1 || prov.calls() != 2 {
		t.Errorf("executions/calls = %d/%d, want 1/2", tool.calls.Load(), prov.calls())
	}
	if strings.Contains(tool.lastArgs(), "value") || strings.Contains(tool.lastArgs(), "text") {
		t.Errorf("executed args = %s, want plain read-only navigate", tool.lastArgs())
	}
}

// Secret-looking input is never synthesized, search verb or not.
func TestChainFirst416SecretNotSynthesized(t *testing.T) {
	tool := &chainSynthStub409{}
	prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if call <= 2 {
			r := toolCallResponse("cf-sec", "browser", `{"action":"navigate","url":"https://example.com/login"}`)
			r.Usage = model.Usage{PromptTokens: 4000, TotalTokens: 4000}
			return r, nil
		}
		r := textResponse("login page open")
		r.Usage = model.Usage{PromptTokens: 4000, TotalTokens: 4000}
		return r, nil
	}}
	a, _, _ := budgetTestAgent(t, prov, tool)
	a.RestoreRevealedTools([]string{"browser"})
	out, err := a.Run(context.Background(),
		"open example.com in the browser, search my password hunter2 and click Search")
	if err != nil || out != "login page open" {
		t.Fatalf("secret task = %q, %v; want escape plain navigate", out, err)
	}
	if strings.Contains(tool.lastArgs(), "hunter2") || strings.Contains(tool.lastArgs(), "value") {
		t.Errorf("executed args = %s, want plain, secret never synthesized", tool.lastArgs())
	}
}
