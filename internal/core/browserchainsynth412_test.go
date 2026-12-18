package core

// r412 lane A: Atlas e1b3cdac live fail — chainsynth409 deployed
// (main 120e10e5) yet chain-force refused the plain navigate and
// the escape plain executed, 15986 tok, type/click/title NOT
// done. Branch elimination: refusal proves armed+plain-key, so
// synth returned "" via empty extraction. extractChainSynth409
// only handled verb-first English; field-first, search-verb and
// Bengali value-first phrasings extracted zero (and the click
// label was discarded with the value). Seam: Agent.Run with the
// r409 scripted provider + arg-capturing browser stub.

import (
	"context"
	"strings"
	"testing"
)

func TestChainSynth412PhrasingsSynthesized(t *testing.T) {
	cases := []struct {
		name  string
		input string
	}{
		{"field-first", "open duckduckgo.com in the browser, type in the search box orion agent and click Search, then tell me the results title"},
		{"field-first-quoted", `open duckduckgo.com in the browser, type in the search box "orion agent" and click Search, then tell me the results title`},
		{"fill-with", "open duckduckgo.com in the browser, fill the search box with orion agent and click the Search button, then tell me the results title"},
		{"search-verb", "open duckduckgo.com in the browser, search orion agent and click Search, then tell me the results title"},
		{"bengali", "ব্রাউজারে duckduckgo.com খুলে orion agent টাইপ করে Search ক্লিক করে results title বলো"},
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
