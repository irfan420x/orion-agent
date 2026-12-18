package core

// r416 lane A2: Atlas deefc590 live — chainsynth412 deployed,
// navigate + homepage title verified, type/click NOT done,
// budget reserve final, 24,467 tok. Exact prompt/sequence
// UNVERIFIED in the note, so these tests cover the whole class
// of paths where an armed/extractable type+click turn spends
// its simple step on a non-chain call and reserve-final then
// strips tools: search/enter arming gap, partial-chain gap,
// extract/auto wrong-action gap, synth blocked after a prior
// browser action, navigate+legs classified simple, and reserve
// continuation conditions exhausted with legs undone.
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

// Search-only prompt (no type/click verb) must arm + synthesize
// in the FIRST call, with the implied Search click leg: typing
// alone never submits, so the results title is unreachable.
func TestChainFirst416SearchVerbArmedSynth(t *testing.T) {
	tool, prov, _ := runChainFirst416(t,
		"open duckduckgo.com in the browser, search orion agent and tell me the results title",
		`{"action":"navigate","url":"https://duckduckgo.com/"}`)
	if tool.calls.Load() != 1 || prov.calls() != 2 {
		t.Errorf("executions/calls = %d/%d, want 1/2 (chain in first call)", tool.calls.Load(), prov.calls())
	}
	args := tool.lastArgs()
	if !strings.Contains(args, `"value":"orion agent"`) || !strings.Contains(args, `"text":"Search"`) {
		t.Errorf("executed args = %s, want synthesized value=orion agent text=Search", args)
	}
}

// Enter-verb prompt must arm + synthesize the value leg.
func TestChainFirst416EnterVerbArmedSynth(t *testing.T) {
	tool, _, _ := runChainFirst416(t,
		"open duckduckgo.com in the browser, enter orion agent in the search box and tell me the page title",
		`{"action":"navigate","url":"https://duckduckgo.com/"}`)
	args := tool.lastArgs()
	if !strings.Contains(args, `"value":"orion agent"`) {
		t.Errorf("executed args = %s, want synthesized value=orion agent", args)
	}
}

// Bengali search (খুঁজে) must arm + extract value-first and
// synthesize with the implied Search click leg.
func TestChainFirst416BengaliSearchSynth(t *testing.T) {
	tool, _, _ := runChainFirst416(t,
		"ব্রাউজারে duckduckgo.com খুলে orion agent খুঁজে results title বলো",
		`{"action":"navigate","url":"https://duckduckgo.com/"}`)
	args := tool.lastArgs()
	if !strings.Contains(args, `"value":"orion agent"`) || !strings.Contains(args, `"text":"Search"`) {
		t.Errorf("executed args = %s, want synthesized value=orion agent text=Search", args)
	}
}

// Partial chains must be completed deterministically: only the
// missing extracted legs are added, model fields are kept.
func TestChainFirst416PartialChainCompleted(t *testing.T) {
	input := "open duckduckgo.com in the browser, type orion agent and click Search, then tell me the results title"
	cases := []struct {
		name      string
		firstArgs string
		want      []string
	}{
		{"selector-only", `{"action":"navigate","url":"https://duckduckgo.com/","selector":"input[name=q]"}`,
			[]string{`"selector":"input[name=q]"`, `"value":"orion agent"`, `"text":"Search"`}},
		{"value-only", `{"action":"navigate","url":"https://duckduckgo.com/","value":"orion agent"}`,
			[]string{`"value":"orion agent"`, `"text":"Search"`}},
		{"text-only", `{"action":"navigate","url":"https://duckduckgo.com/","text":"Search"}`,
			[]string{`"value":"orion agent"`, `"text":"Search"`}},
		{"selector+value", `{"action":"navigate","url":"https://duckduckgo.com/","selector":"#q","value":"orion agent"}`,
			[]string{`"selector":"#q"`, `"value":"orion agent"`, `"text":"Search"`}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tool, prov, _ := runChainFirst416(t, input, tc.firstArgs)
			if tool.calls.Load() != 1 || prov.calls() != 2 {
				t.Errorf("executions/calls = %d/%d, want 1/2", tool.calls.Load(), prov.calls())
			}
			args := tool.lastArgs()
			for _, w := range tc.want {
				if !strings.Contains(args, w) {
					t.Errorf("executed args = %s, want %s", args, w)
				}
			}
		})
	}
}

// Wrong-action first call (extract/auto with URL) on an armed
// turn must become the navigate chain, not a read-only homepage
// read that spends the simple step.
func TestChainFirst416ExtractRewrittenToChain(t *testing.T) {
	for _, action := range []string{"extract", "auto"} {
		t.Run(action, func(t *testing.T) {
			tool, _, _ := runChainFirst416(t,
				"open duckduckgo.com in the browser, type orion agent and click Search, then tell me the results title",
				`{"action":"`+action+`","url":"https://duckduckgo.com/"}`)
			args := tool.lastArgs()
			if !strings.Contains(args, `"action":"navigate"`) ||
				!strings.Contains(args, `"value":"orion agent"`) ||
				!strings.Contains(args, `"text":"Search"`) {
				t.Errorf("executed args = %s, want navigate chain with value+text", args)
			}
		})
	}
}

// Synth must still complete the chain after a prior browser
// action (snapshot-first model): browserActed must not block
// deterministic completion while legs are undone.
func TestChainFirst416SynthAfterSnapshot(t *testing.T) {
	tool := &chainSynthStub409{}
	prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		switch call {
		case 1:
			r := toolCallResponse("cf-s1", "browser", `{"action":"snapshot"}`)
			r.Usage = model.Usage{PromptTokens: 4000, TotalTokens: 4000}
			return r, nil
		case 2:
			r := toolCallResponse("cf-s2", "browser", `{"action":"navigate","url":"https://duckduckgo.com/"}`)
			r.Usage = model.Usage{PromptTokens: 4000, TotalTokens: 4000}
			return r, nil
		default:
			r := textResponse("results title read")
			r.Usage = model.Usage{PromptTokens: 4000, TotalTokens: 4000}
			return r, nil
		}
	}}
	a, _, _ := budgetTestAgent(t, prov, tool)
	a.RestoreRevealedTools([]string{"browser"})
	out, err := a.Run(context.Background(),
		"open duckduckgo.com in the browser, type orion agent and click Search, then tell me the results title")
	if err != nil || out != "results title read" {
		t.Fatalf("snapshot-first task = %q, %v", out, err)
	}
	args := tool.lastArgs()
	if !strings.Contains(args, `"value":"orion agent"`) || !strings.Contains(args, `"text":"Search"`) {
		t.Errorf("executed args = %s, want chain completed after snapshot", args)
	}
}

// Reserve must not eat the chain: armed turn, extraction empty
// (model must chain itself), refusal + escape plain navigate +
// wasted continuation repeat, existing continuation/recovery
// grants exhausted at the reserve — exactly one extra
// chain-reserve continuation must be granted instead of
// reserve-final, and the model's chain then executes.
// Overshoot past 25k is the named fallback bound (r400
// precedent); the lean <25k path is chain-in-first-call above.
func TestChainFirst416ReserveChainUndoneExemption(t *testing.T) {
	tool := &chainSynthStub409{}
	toolsAtCall4 := -1
	prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		mk := func(r *model.ChatResponse) (*model.ChatResponse, error) {
			r.Usage = model.Usage{PromptTokens: 8000, TotalTokens: 8000}
			return r, nil
		}
		switch call {
		case 1, 2, 3: // plain navigate: refused, escape, dedup-stubbed repeat
			return mk(toolCallResponse("cf-r", "browser",
				`{"action":"navigate","url":"https://duckduckgo.com/"}`))
		case 4:
			toolsAtCall4 = len(req.Tools)
			if len(req.Tools) == 0 {
				return mk(textResponse("forced final, type/click not done"))
			}
			return mk(toolCallResponse("cf-r4", "browser",
				`{"action":"navigate","url":"https://duckduckgo.com/","selector":"input[name=q]","value":"orion agent","text":"Search"}`))
		default:
			return mk(textResponse("results title read"))
		}
	}}
	a, _, _ := budgetTestAgent(t, prov, tool)
	a.RestoreRevealedTools([]string{"browser"})
	out, err := a.Run(context.Background(),
		"open duckduckgo.com in the browser, type in the search box and click Search, then tell me the results title")
	if err != nil || out != "results title read" {
		t.Fatalf("reserve task = %q, %v; want chain executed then title", out, err)
	}
	if toolsAtCall4 == 0 {
		t.Errorf("call 4 was tool-free (reserve-final ate the chain), want chain-reserve continuation")
	}
	if !strings.Contains(tool.lastArgs(), `"value":"orion agent"`) {
		t.Errorf("executed args = %s, want the chain to have executed", tool.lastArgs())
	}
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
