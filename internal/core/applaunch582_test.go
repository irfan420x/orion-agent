package core

import (
	"context"
	"testing"
)

// r582 applaunch582: named-app launch turns fell through
// browserIntent379 (no browser/webCtx), computerUseIntent561
// (ctx needs app/window/screen/desktop/laptop/firefox/
// chromium/chrome), mediaPlayIntent580 and shot549, so step 1
// offered neither launch nor ground/input and the first steps
// were tool_search/skill/shell detours.
func TestAppLaunch582IntentTable(t *testing.T) {
	yes := []string{
		"calculator kholo",
		"terminal kholo",
		"settings kholo",
		"files kholo",
		"open calculator",
		"open the terminal",
		"launch vs code",
		"notepad khule dao",
		"ক্যালকুলেটর খোলো",
		"টার্মিনাল খোলো",
		"calendar ta chalu koro",
	}
	no := []string{
		"kholo",
		"open it",
		"how do i open calculator?",
		"calculator kivabe khulbo?",
		"download calculator app",
		"install terminal",
		"calculator bondho koro",
		"what is 17*23+5?",
		"ekta bangla gan chalao",
		"firefox kholo",
		"open youtube",
		"laptop e calculator app ta kholo, tarpor screen e click kore type koro",
	}
	for _, s := range yes {
		if !appLaunchIntent582(s) {
			t.Errorf("want app-launch intent: %q", s)
		}
	}
	for _, s := range no {
		if appLaunchIntent582(s) {
			t.Errorf("want no app-launch intent: %q", s)
		}
	}
}

func TestAppLaunch582NonAppTurnUnchanged(t *testing.T) {
	a := deferralTestAgent(t)
	if _, err := a.Run(context.Background(), "who sang this song?"); err != nil {
		t.Fatal(err)
	}
	defs := defNameSet(a.toolDefinitions())
	for _, name := range []string{"launch", "ground", "input"} {
		if defs[name] {
			t.Fatalf("non-app turn must not pre-reveal %s", name)
		}
	}
}
