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
