package core

// r529 lane A paraphrase529: Vega paraphrase522 19f44429
// probe-proven residuals 1-2 — showing/bringing/visits/visited
// + results page, Banglish results-page-e-giye-dekho, bare
// results-page-jan, login kore din/den/felo, login kore-dao
// missed chainIntent459, same false-Verified homepage class.
// Weak verbs stay title-gated; predicate only withholds the
// deterministic final.

import (
	"context"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/model"
)

func TestParaphrase529ChainIntent(t *testing.T) {
	for _, input := range []string{
		"showing the results page title",
		"bringing me to the results page, tell me its title",
		"visited the results page, title bolo",
		"visits the results page and tell me the title",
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
		"open duckduckgo.com in the browser, showing the results page",
		"bringing the results page now",
		"bringing me to the results page",
		"visits the results page now",
		"visited the results page now",
		"open duckduckgo.com, results page e giye dekho",
		"open duckduckgo.com, results page jan",
		"open the site in the browser and login kore din",
		"open the site in the browser, login kore den",
		"open the site in the browser, login kore felo",
		"open the site in the browser, login kore-dao",
	} {
		if !chainIntent459(input) {
			t.Errorf("chainIntent459(%q) = false, want chain intent", input)
		}
	}
}

func TestParaphrase529NoHomepageFinal(t *testing.T) {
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
		"open duckduckgo.com in the browser, showing the results page")
	if err == nil && strings.HasPrefix(out, "Verified from the live tab:") {
		t.Fatalf("out = %q, want no deterministic homepage-title final", out)
	}
	if err == nil && out != "results page not reached" {
		t.Fatalf("out = %q err = %v, want model final preserved", out, err)
	}
}
