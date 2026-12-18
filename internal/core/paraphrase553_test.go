package core

// r553 lane A paraphrase553: Vega paraphrase529 7e0b96ef
// probe-proven residuals 1-2 — shows/showed/brought-me-to
// + results page, show/showing + bare results, Banglish
// results page giye dekho (no -e), results page e giye
// jan, results page theke jan, hyphenated
// results-page-e giye dekho, login kore felun missed
// chainIntent459, same false-Verified homepage class.
// Weak verbs stay title-gated; predicate only withholds
// the deterministic final.

import (
	"context"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/model"
)

func TestParaphrase553ChainIntent(t *testing.T) {
	for _, input := range []string{
		"shows the results page title",
		"showed me the results, tell me the title",
		"brought me to the results page, title bolo",
		"showing the results and the title",
		"open the results page and tell me its title",
		"results page e ki ache bolo",
		"results page janina",
		"login page ta dekho",
	} {
		if chainIntent459(input) {
			t.Errorf("chainIntent459(%q) = true, want open-only innocent", input)
		}
	}
	for _, input := range []string{
		"open duckduckgo.com in the browser, shows the results page",
		"open duckduckgo.com, showed the results page now",
		"brought me to the results page",
		"brought-me-to the results page",
		"show the results now",
		"showing the results now",
		"open duckduckgo.com, results page giye dekho",
		"open duckduckgo.com, results page e giye jan",
		"open duckduckgo.com, results page theke jan",
		"open duckduckgo.com, results-page-e giye dekho",
		"open the site in the browser, login kore felun",
	} {
		if !chainIntent459(input) {
			t.Errorf("chainIntent459(%q) = false, want chain intent", input)
		}
	}
}

func TestParaphrase553NoHomepageFinal(t *testing.T) {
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
		"open duckduckgo.com in the browser, shows the results page")
	if err == nil && strings.HasPrefix(out, "Verified from the live tab:") {
		t.Fatalf("out = %q, want no deterministic homepage-title final", out)
	}
	if err == nil && out != "results page not reached" {
		t.Fatalf("out = %q err = %v, want model final preserved", out, err)
	}
}
