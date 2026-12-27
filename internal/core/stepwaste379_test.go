package core

import (
	"context"
	"testing"
)

func TestStepWaste379NonBrowserTurnUnchanged(t *testing.T) {
	a := deferralTestAgent(t)
	if _, err := a.Run(context.Background(), "what is 17*23+5?"); err != nil {
		t.Fatal(err)
	}
	if defNameSet(a.toolDefinitions())["browser"] {
		t.Fatal("non-browser turn must not pre-reveal browser")
	}
}

func TestStepWaste379IntentTable(t *testing.T) {
	yes := []string{
		"open duckduckgo and type dhaka, click search",
		"navigate to https://example.com and snapshot",
		"browser e youtube kholo, search box e type koro",
		"ব্রাউজারে ওয়েবসাইট খুলে ক্লিক করো",
		"click the submit button on the website",
		"type hello into the search box on google.com",
	}
	no := []string{
		"what is the weather in dhaka today?",
		"search the web for news",
		"open the file report.txt",
		"type a poem about rain",
		"click sounds in this song?",
	}
	for _, s := range yes {
		if !browserIntent379(s) {
			t.Errorf("want browser intent: %q", s)
		}
	}
	for _, s := range no {
		if browserIntent379(s) {
			t.Errorf("want no browser intent: %q", s)
		}
	}
}
