package core

// r493 lane A paraphrase493: Vega union485 PASS-with-
// residual f6e93034 — show/bring-up/visit results-page,
// Banglish results-page-e-jao, login-koren and log-in-koro
// missed chainIntent459 (predicate=false), same false-
// Verified homepage-title class as detfinal480/484. Fix is
// predicate-only widening: the predicate only ever withholds
// the deterministic final, never refuses, never synthesizes
// a leg, never types credentials. Weak/open-like verbs
// (show/bring/visit) count only with no title-report ask in
// the turn, so title-report innocents stay false.

import (
	"context"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/model"
)

func TestParaphrase493ChainIntent(t *testing.T) {
	for _, input := range []string{
		"show me the results page title",
		"visit the results page and tell me its title",
		"bring up the results page and tell me the page title",
		"open the log-in page and tell me its title",
		"what does the results page mean",
		"results page e ki ache bolo",
	} {
		if chainIntent459(input) {
			t.Errorf("chainIntent459(%q) = true, want open-only innocent", input)
		}
	}
	for _, input := range []string{
		"open duckduckgo.com in the browser and show me the results page",
		"bring up the results page",
		"visit the results page",
		"open duckduckgo.com, results page e jao",
		"open the site in the browser and login koren",
		"open the site in the browser, log-in koro, tell me the title",
	} {
		if !chainIntent459(input) {
			t.Errorf("chainIntent459(%q) = false, want chain intent", input)
		}
	}
}

// E2E pin (Vega probe shape): model only plain-navigates;
// on a show-me-results-page turn the homepage title must
// NOT be delivered as the deterministic Verified final.
func TestParaphrase493NoHomepageFinal(t *testing.T) {
	tool := &detfinalStub459{}
	prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if call >= 6 || len(req.Tools) == 0 {
			return final432("results page not reached", 8000), nil
		}
		return step432("c", `{"action":"navigate","url":"https://duckduckgo.com/"}`, 8000), nil
	}}
	a, _, _ := budgetTestAgent(t, prov, tool)
	a.RestoreRevealedTools([]string{"browser"})
	out, err := a.Run(context.Background(),
		"open duckduckgo.com in the browser and show me the results page")
	if err == nil && strings.HasPrefix(out, "Verified from the live tab:") {
		t.Fatalf("out = %q, want no deterministic homepage-title final on show-results-page turn", out)
	}
	if err == nil && out != "results page not reached" {
		t.Fatalf("out = %q err = %v, want model final preserved", out, err)
	}
}
