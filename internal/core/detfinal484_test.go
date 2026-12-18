package core

// r484 lane A detfinal484: Vega detfinal480 PASS-with-
// residual 91042bbb — "go to the results page" missed
// chainIntent459 (predicate=false), so the homepage Title
// was delivered as the deterministic Verified final with
// the navigation never done (toolcalls=1); Banglish
// "login koro" likewise false. Fix is predicate-only
// widening: the predicate only ever withholds the
// deterministic final, never refuses, never synthesizes a
// leg, never types credentials. Open-only innocents
// (open + title, login-page verify, open the results page
// and tell its title) stay false.

import (
	"context"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/model"
)

func TestDetfinal484ChainIntentResultsPage(t *testing.T) {
	for _, input := range []string{
		"open duckduckgo.com in the browser and tell me the page title",
		"open https://console.groq.com/login in the browser and verify the login page loaded",
		"read the homepage and tell me the title",
		"open the results page in the browser and tell me its title",
		"what does the results page mean",
	} {
		if chainIntent459(input) {
			t.Errorf("chainIntent459(%q) = true, want open-only innocent", input)
		}
	}
	for _, input := range []string{
		"open duckduckgo.com in the browser, go to the results page, tell me the title",
		"search duckduckgo and take me to the results page",
		"open the site in the browser and login koro, tell me the title",
		"open the site in the browser, লগইন করো, tell me the title",
	} {
		if !chainIntent459(input) {
			t.Errorf("chainIntent459(%q) = false, want chain intent", input)
		}
	}
}

// E2E pin (Vega probe shape): model only plain-navigates;
// on a go-to-results-page turn the homepage title must NOT
// be delivered as the deterministic Verified final.
func TestDetfinal484ResultsPageNoHomepageFinal(t *testing.T) {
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
		"open duckduckgo.com in the browser, go to the results page, tell me the title")
	if err == nil && strings.HasPrefix(out, "Verified from the live tab:") {
		t.Fatalf("out = %q, want no deterministic homepage-title final on results-page turn", out)
	}
	if err == nil && out != "results page not reached" {
		t.Fatalf("out = %q err = %v, want model final preserved", out, err)
	}
}
