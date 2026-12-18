package core

// r522 lane A paraphrase522: Vega paraphrase493 e7991b53
// probe-proven residuals — show (no me), bring (no up),
// bring-me-to, visiting + results page, Banglish
// results-page-e-jan/jaben, login-korben, login-kore-dao
// missed chainIntent459, same false-Verified homepage class.
// Weak verbs stay title-gated; predicate only withholds the
// deterministic final.

import (
	"context"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/model"
)

func TestParaphrase522ChainIntent(t *testing.T) {
	for _, input := range []string{
		"show the results page title",
		"bring the results page title bolo",
		"visiting the results page, tell me its title",
		"bring me to the results page and tell me the title",
		"open the results page and tell me its title",
		"results page e ki ache bolo",
	} {
		if chainIntent459(input) {
			t.Errorf("chainIntent459(%q) = true, want open-only innocent", input)
		}
	}
	for _, input := range []string{
		"open duckduckgo.com in the browser and show the results page",
		"bring the results page",
		"bring me to the results page",
		"visiting the results page now",
		"open duckduckgo.com, results page e jan",
		"open duckduckgo.com, results page-e jaben",
		"open the site in the browser and login korben",
		"open the site in the browser, login kore dao",
	} {
		if !chainIntent459(input) {
			t.Errorf("chainIntent459(%q) = false, want chain intent", input)
		}
	}
}

func TestParaphrase522NoHomepageFinal(t *testing.T) {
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
		"open duckduckgo.com in the browser and show the results page")
	if err == nil && strings.HasPrefix(out, "Verified from the live tab:") {
		t.Fatalf("out = %q, want no deterministic homepage-title final", out)
	}
	if err == nil && out != "results page not reached" {
		t.Fatalf("out = %q err = %v, want model final preserved", out, err)
	}
}
