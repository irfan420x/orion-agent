package core

// r480 lane A detfinal480: Vega detfinal459 FIX-NEEDED
// 9e7b9865 — ordinary paraphrases (tap the button, Bengali
// বাটনে চাপ দাও / roman button ta chap dao, log me in /
// sign in, scroll down) missed chainIntent459, so the
// homepage Title was still delivered as the deterministic
// Verified final with the action never done (toolcalls=1).
// Fix is predicate-only widening of chainIntent459: the
// predicate only ever withholds the deterministic final,
// never refuses, never synthesizes a leg, never types
// credentials. Bare "login page" verify innocents stay
// false (groq456 open-only detfinal preserved).

import (
	"context"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/model"
)

func TestDetfinal480ChainIntentParaphrases(t *testing.T) {
	for _, input := range []string{
		"open https://console.groq.com/login in the browser and verify the login page loaded",
		"open duckduckgo.com in the browser and tell me the page title",
		"browser e example.com khule title bolo",
		"read the homepage and tell me the title",
	} {
		if chainIntent459(input) {
			t.Errorf("chainIntent459(%q) = true, want open-only innocent", input)
		}
	}
	for _, input := range []string{
		"open duckduckgo.com in the browser, tap the button, tell me the title",
		"open duckduckgo.com in the browser, বাটনে চাপ দাও, tell me the title",
		"open duckduckgo.com in the browser, button ta chap dao, tell me the title",
		"open the site in the browser and log me in, tell me the title",
		"open the site in the browser and sign in, tell me the title",
		"open duckduckgo.com in the browser, scroll down, tell me the title",
	} {
		if !chainIntent459(input) {
			t.Errorf("chainIntent459(%q) = false, want chain intent", input)
		}
	}
}

// E2E pin (Vega probe shape): model only plain-navigates;
// on tap/chap paraphrase turns the homepage title must NOT
// be delivered as the deterministic Verified final.
func TestDetfinal480TapChapNoHomepageFinal(t *testing.T) {
	for _, tc := range []struct{ name, input string }{
		{"tap", "open duckduckgo.com in the browser, tap the button, tell me the title"},
		{"chap-dao", "open duckduckgo.com in the browser, বাটনে চাপ দাও, tell me the title"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tool := &detfinalStub459{}
			prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
				if call >= 6 || len(req.Tools) == 0 {
					return final432("tap not done", 8000), nil
				}
				return step432("c", `{"action":"navigate","url":"https://duckduckgo.com/"}`, 8000), nil
			}}
			a, _, _ := budgetTestAgent(t, prov, tool)
			a.RestoreRevealedTools([]string{"browser"})
			out, err := a.Run(context.Background(), tc.input)
			if err == nil && strings.HasPrefix(out, "Verified from the live tab:") {
				t.Fatalf("out = %q, want no deterministic homepage-title final on tap/chap turn", out)
			}
			if err == nil && out != "tap not done" {
				t.Fatalf("out = %q err = %v, want model final preserved", out, err)
			}
		})
	}
}
