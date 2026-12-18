package core

// r459 lane A detfinal459: Atlas 841d5135 homepage retest
// 16755tok title only, result NOT done (exact prompt/trace
// UNVERIFIED). Code-verified class: r456 groq456 widened
// detfinal454 to simple-flow turns with !armedUndone434(),
// but armedUndone434 requires extracted legs — so a
// type/click turn whose intent never extracted (armed-but-
// empty secret refusal / paraphrase miss, or unarmed
// paraphrase after r455 chainArm441 narrowing) reads as
// open-only "no legs pending" and the homepage Title is
// delivered as the clean Verified final, grants suppressed,
// type/click/result never done. Fix: deterministic
// simple-flow final + grant suppression only when the input
// carries no type/click/search intent at all (groq456
// open-only case, covered by groq456_test.go); chainDone
// delivery unchanged.

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/permissions"
)

type detfinalStub459 struct {
	mu    sync.Mutex
	calls int
}

func (*detfinalStub459) Name() string        { return "browser" }
func (*detfinalStub459) Description() string { return "browser stub" }
func (*detfinalStub459) RiskClass() permissions.Class {
	return permissions.ClassDestructive
}
func (*detfinalStub459) Definition() model.ToolDefinition {
	return model.ToolDefinition{Name: "browser", Description: "browser stub", Parameters: map[string]any{"type": "object"}}
}
func (b *detfinalStub459) Execute(_ context.Context, _ json.RawMessage) (string, error) {
	b.mu.Lock()
	b.calls++
	b.mu.Unlock()
	return "Browser session (firefox): navigated to https://duckduckgo.com/\n" +
		"Page: https://duckduckgo.com/\n" +
		"Title: DuckDuckGo - Protection. Privacy. Peace of mind.\n\n[withheld: page text]", nil
}

// The model only ever plain-navigates (homepage title in
// hand, type/click never emitted). On a type/click-intent
// turn the homepage title must NOT be delivered as the
// deterministic Verified final; the reserve/provider path
// (here the model's own honest final) governs instead.
func TestDetfinal459TypeClickIntentNoHomepageFinal(t *testing.T) {
	for _, tc := range []struct{ name, input string }{
		// Armed, extraction empty by secret refusal.
		{"armed-but-empty", "open duckduckgo.com in the browser, type my password and click Search, tell me the results title"},
		// Unarmed paraphrase: bare box/title context removed
		// by r455 chainArm441, no browser/site word.
		{"unarmed-paraphrase", "put orion agent in the box and press enter, report the title"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tool := &detfinalStub459{}
			prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
				if call >= 6 || len(req.Tools) == 0 {
					return final432("type/click not done", 8000), nil
				}
				return step432("c", `{"action":"navigate","url":"https://duckduckgo.com/"}`, 8000), nil
			}}
			a, _, _ := budgetTestAgent(t, prov, tool)
			a.RestoreRevealedTools([]string{"browser"})
			out, err := a.Run(context.Background(), tc.input)
			if err == nil && strings.HasPrefix(out, "Verified from the live tab:") {
				t.Fatalf("out = %q, want no deterministic homepage-title final on type/click-intent turn", out)
			}
			if err == nil && out != "type/click not done" {
				t.Fatalf("out = %q err = %v, want model final preserved", out, err)
			}
		})
	}
}

// Predicate seam: open/read/verify/title-report inputs carry
// no chain intent (groq456 detfinal preserved); every
// type/click/search form does, armed or not.
func TestDetfinal459ChainIntentPredicate(t *testing.T) {
	for _, input := range []string{
		"open https://console.groq.com/login in the browser and verify the login page loaded",
		"open duckduckgo.com in the browser and tell me the page title",
		"browser e example.com khule title bolo",
	} {
		if chainIntent459(input) {
			t.Errorf("chainIntent459(%q) = true, want open-only innocent", input)
		}
	}
	for _, input := range []string{
		"open duckduckgo.com in the browser, type orion agent and click Search, tell me the results title",
		"open duckduckgo.com in the browser, type my password and click Search, tell me the results title",
		"put orion agent in the box and press enter, report the title",
		"browser e duckduckgo.com khule orion agent likhe title bolo",
		"search orion agent on duckduckgo and tell me the title",
	} {
		if !chainIntent459(input) {
			t.Errorf("chainIntent459(%q) = false, want chain intent", input)
		}
	}
}
