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
