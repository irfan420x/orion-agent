package core

import (
	"context"
	"testing"
)

func TestComputerUse561IntentTable(t *testing.T) {
	yes := []string{
		"desktop e calculator app kholo",
		"open the settings app and click wifi",
		"window ta te scroll koro",
		"ডেস্কটপে অ্যাপ খুলে ক্লিক করো",
		"screen e click kore type koro",
		"launch chromium and type dhaka weather",
	}
	no := []string{
		"what is 17*23+5?",
		"open the file report.txt and type a summary",
		"click sounds in this song?",
		"type a poem about rain",
		"explain how a mouse works",
		"search the web for news",
	}
	for _, s := range yes {
		if !computerUseIntent561(s) {
			t.Errorf("want computer-use intent: %q", s)
		}
	}
	for _, s := range no {
		if computerUseIntent561(s) {
			t.Errorf("want no computer-use intent: %q", s)
		}
	}
}

func TestComputerUse561NonDesktopTurnUnchanged(t *testing.T) {
	a := deferralTestAgent(t)
	if _, err := a.Run(context.Background(), "what is 17*23+5?"); err != nil {
		t.Fatal(err)
	}
	defs := defNameSet(a.toolDefinitions())
	for _, name := range []string{"input", "ground", "launch"} {
		if defs[name] {
			t.Fatalf("non-desktop turn must not pre-reveal %s", name)
		}
	}
}
