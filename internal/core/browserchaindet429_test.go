package core

// r429 lane A chaindet429: Atlas 83a2f34c live fail — chaindet427
// promoted main 183d731e + deployed, plain navigate refused only,
// ceiling 29172, type/click/title NOT done. Refusal proves
// armed+plain-url, so extraction returned empty again (exact prompt
// UNVERIFIED). Verb-list extraction (409/412/416/423/427) is
// whack-a-mole; r429 adds a phrasing-independent last-resort:
// in search context with type/search intent, strip scaffolding
// tokens from the owner input and the leftover is the value.
// Seam: Agent.Run with the r409 scripted provider.

import (
	"context"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/model"
)

func TestChainDet429GenericPhrasingsSynthesized(t *testing.T) {
	cases := []struct {
		name  string
		input string
	}{
		{"banglish-type-diye", "browser e duckduckgo.com khule orion agent type diye Search button e click kore title bolo, under 25000 tokens"},
		{"value-is-what-i-want-typed", "go to duckduckgo.com in the browser, orion agent is what I want typed, click Search and tell me the title"},
		{"bengali-diye-search", "ব্রাউজারে duckduckgo.com খুলে orion agent দিয়ে সার্চ দিয়ে Search ক্লিক করে টাইটেল বলো"},
		{"use-box-for", "open duckduckgo.com in the browser, use the search box for orion agent and press Search, tell me the title"},
		{"look-for-hit", "open duckduckgo.com in the browser and look for orion agent, hit Search and tell me the title"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tool := &chainSynthStub409{}
			prov := plainThenTitle409()
			a, _, _ := budgetTestAgent(t, prov, tool)
			a.RestoreRevealedTools([]string{"browser"})
			out, err := a.Run(context.Background(), tc.input)
			if err != nil || out != "results title read" {
				t.Fatalf("synth task = %q, %v; want chain executed then title", out, err)
			}
			if tool.calls.Load() != 1 || prov.calls() != 2 {
				t.Errorf("executions/calls = %d/%d, want 1/2 (no refusal round-trip)", tool.calls.Load(), prov.calls())
			}
			args := tool.lastArgs()
			if !strings.Contains(args, `"value":"orion agent"`) || !strings.Contains(args, `"text":"Search"`) {
				t.Errorf("executed args = %s, want synthesized value=orion agent text=Search", args)
			}
		})
	}
}

// Innocent paths: click-only never invents a value, a value-less
// type instruction still falls back, and a typed password in
// search context is never synthesized by the generic fallback.
func TestChainDet429InnocentPathsPreserved(t *testing.T) {
	// Click-only: label leg only, no invented type value.
	tool := &chainSynthStub409{}
	prov := plainThenTitle409()
	a, _, _ := budgetTestAgent(t, prov, tool)
	a.RestoreRevealedTools([]string{"browser"})
	out, err := a.Run(context.Background(),
		"open duckduckgo.com in the browser and click Search, tell me the title")
	if err != nil || out != "results title read" {
		t.Fatalf("click-only task = %q, %v", out, err)
	}
	if strings.Contains(tool.lastArgs(), `"value"`) {
		t.Errorf("click-only executed args = %s, want no invented value", tool.lastArgs())
	}

	for _, input := range []string{
		"open duckduckgo.com in the browser, type in the search box and click Search, tell me the title",
		"open duckduckgo.com in the browser, type my password in the search box and click Search",
	} {
		tool := &chainSynthStub409{}
		prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
			if call <= 2 {
				r := toolCallResponse("cd429-s", "browser", `{"action":"navigate","url":"https://duckduckgo.com/"}`)
				r.Usage = model.Usage{PromptTokens: 4000, TotalTokens: 4000}
				return r, nil
			}
			r := textResponse("page open")
			r.Usage = model.Usage{PromptTokens: 4000, TotalTokens: 4000}
			return r, nil
		}}
		a, _, _ := budgetTestAgent(t, prov, tool)
		a.RestoreRevealedTools([]string{"browser"})
		out, err := a.Run(context.Background(), input)
		if err != nil || out != "page open" {
			t.Fatalf("fallback task %q = %q, %v; want escape plain navigate", input, out, err)
		}
		if strings.Contains(tool.lastArgs(), `"value"`) || strings.Contains(tool.lastArgs(), "password") {
			t.Errorf("fallback task %q executed args = %s, want plain, nothing synthesized", input, tool.lastArgs())
		}
	}
}
