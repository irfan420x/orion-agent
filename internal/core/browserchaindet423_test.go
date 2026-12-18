package core

// r423 lane A chaindet423: Atlas 96eccab8 live fail — costtrim420
// deployed c51391dc, plain navigate refused -> navigate -> repeat
// deduped -> ceiling 27538, type/click/title NOT done. Refusal
// proves armed+plain-key, so extraction was empty (exact prompt
// UNVERIFIED): the whole-input secret substring guard ("token"
// matches budget "tokens", "password" anywhere) and colon/gerund/
// quoted-only/submit/Bengali-search phrasings extract zero.
// Deterministic legs from owner input regardless of model choice.
// Seam: Agent.Run with the r409 scripted provider + stub.

import (
	"context"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/model"
)

func TestChainDet423PhrasingsSynthesized(t *testing.T) {
	cases := []struct {
		name  string
		input string
	}{
		{"tokens-budget", "open duckduckgo.com in the browser, type orion agent and click Search, tell me the results title, keep it under 25000 tokens"},
		{"password-mention-not-typed", "this needs no password: open duckduckgo.com in the browser, type orion agent and click Search, tell me the results title"},
		{"colon", "open duckduckgo.com in the browser, type: orion agent, click: Search, tell me the results title"},
		{"gerund", "open duckduckgo.com in the browser, after typing orion agent and clicking Search, tell me the results title"},
		{"quoted-only", `open duckduckgo.com in the browser, put "orion agent" in the search box and press Search, tell me the results title`},
		{"submit-search-box", "open duckduckgo.com in the browser, type orion agent in the search box and submit, tell me the results title"},
		{"bengali-search", "ব্রাউজারে duckduckgo.com খুলে orion agent সার্চ করে টাইটেল বলো"},
		{"bengali-field", "ব্রাউজারে duckduckgo.com খুলে সার্চ বক্সে orion agent লিখে Search বাটনে ক্লিক করে টাইটেল বলো"},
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

// Typed secrets still never synthesize: otp in typed-value context
// falls back to refusal+escape plain navigate.
func TestChainDet423SecretStillNotSynthesized(t *testing.T) {
	tool := &chainSynthStub409{}
	prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if call <= 2 {
			r := toolCallResponse("cd-s", "browser", `{"action":"navigate","url":"https://example.com/verify"}`)
			r.Usage = model.Usage{PromptTokens: 4000, TotalTokens: 4000}
			return r, nil
		}
		r := textResponse("verify page open")
		r.Usage = model.Usage{PromptTokens: 4000, TotalTokens: 4000}
		return r, nil
	}}
	a, _, _ := budgetTestAgent(t, prov, tool)
	a.RestoreRevealedTools([]string{"browser"})
	out, err := a.Run(context.Background(), "open example.com in the browser, enter the otp 123456 and click Verify")
	if err != nil || out != "verify page open" {
		t.Fatalf("secret task = %q, %v; want escape plain navigate", out, err)
	}
	if strings.Contains(tool.lastArgs(), "123456") || strings.Contains(tool.lastArgs(), "value") {
		t.Errorf("executed args = %s, want plain, secret never synthesized", tool.lastArgs())
	}
}
