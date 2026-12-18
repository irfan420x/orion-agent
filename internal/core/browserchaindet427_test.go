package core

// r427 lane A chaindet427: Atlas cd4ca693 live fail — chaindet423
// promoted main 155115db + deployed, plain/refused/deduped,
// ceiling 27625, type/click/title NOT done. Synth args-replacement
// site (agent.go, pre-gate) verified; refusal proves extraction
// still empty (exact prompt UNVERIFIED): site-intervening field
// suffix rejected whole, put/input/query verbs, value-before-
// field, and Banglish value-before-verb/label extract zero or
// wrong legs. Seam: Agent.Run with the r409 scripted provider.

import (
	"context"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/model"
)

func TestChainDet427PhrasingsSynthesized(t *testing.T) {
	cases := []struct {
		name  string
		input string
	}{
		{"site-field-suffix", "open duckduckgo.com in the browser, type orion agent in the DuckDuckGo search box and click Search, tell me the results title"},
		{"put-in-box", "open duckduckgo.com in the browser, put orion agent in the search box and click Search, tell me the results title"},
		{"input-verb", "open duckduckgo.com in the browser, input orion agent and click Search, tell me the results title"},
		{"value-before-field", "open duckduckgo.com in the browser, orion agent in the search box, click Search, tell me the results title"},
		{"banglish-type-kore", "browser e duckduckgo.com khule search box e orion agent type kore Search click kore title bolo"},
		{"banglish-likhe", "browser e duckduckgo.com khule search box e orion agent likhe Search button e click kore title bolo"},
		{"banglish-search-kore", "browser e duckduckgo.com khule orion agent search kore title bolo"},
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

// Innocent paths: read-only turn never synthesizes; typing a
// password via put/input never synthesizes (leg recheck / typed
// secret context), falling back to refusal+escape plain navigate.
func TestChainDet427InnocentPathsPreserved(t *testing.T) {
	tool := &chainSynthStub409{}
	prov := plainThenTitle409()
	a, _, _ := budgetTestAgent(t, prov, tool)
	a.RestoreRevealedTools([]string{"browser"})
	out, err := a.Run(context.Background(), "open duckduckgo.com in the browser and tell me the homepage title")
	if err != nil || out != "results title read" {
		t.Fatalf("read-only task = %q, %v; want plain navigate then title", out, err)
	}
	if strings.Contains(tool.lastArgs(), "value") || strings.Contains(tool.lastArgs(), "text") {
		t.Errorf("executed args = %s, want plain read-only navigate", tool.lastArgs())
	}

	for _, input := range []string{
		"open example.com in the browser, put my password in the box and click Log in",
		"browser e example.com khule search box e amar password likhe Log in click kore bolo",
	} {
		tool := &chainSynthStub409{}
		prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
			if call <= 2 {
				r := toolCallResponse("cd427-s", "browser", `{"action":"navigate","url":"https://example.com/login"}`)
				r.Usage = model.Usage{PromptTokens: 4000, TotalTokens: 4000}
				return r, nil
			}
			r := textResponse("login page open")
			r.Usage = model.Usage{PromptTokens: 4000, TotalTokens: 4000}
			return r, nil
		}}
		a, _, _ := budgetTestAgent(t, prov, tool)
		a.RestoreRevealedTools([]string{"browser"})
		out, err := a.Run(context.Background(), input)
		if err != nil || out != "login page open" {
			t.Fatalf("secret task %q = %q, %v; want escape plain navigate", input, out, err)
		}
		if strings.Contains(tool.lastArgs(), "password") || strings.Contains(tool.lastArgs(), "value") {
			t.Errorf("secret task %q executed args = %s, want plain, secret never synthesized", input, tool.lastArgs())
		}
	}
}
