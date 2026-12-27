package core

import (
	"context"
	"testing"
)

// r900 dark900: dark-mode / night-light toggle asks ("dark
// mode on koro", "night light chalu koro") armed no
// pre-reveal intent at main 834f8e43 — dark/night-light
// appear in no pre-reveal intent (night is weather663
// part-of-day only), bright894 needs a brightness noun,
// applaunch582/appinput588 need a named app, winclose585/
// winstate587 have no dark noun, computerUseIntent561
// needs desktop/app/screen ctx, mediacontrol581 needs a
// media noun — so step 1 offered neither ground, input
// nor launch and the turn started with tool_search/skill/
// shell detours (gsettings guessing risk). How-to,
// negations, statements, weather-night and media shapes
// keep today's path.
func TestDark900IntentTable(t *testing.T) {
	yes := []string{
		"dark mode on koro",
		"dark mode off koro",
		"night light chalu koro",
		"night light bondho koro",
		"turn on dark mode",
		"turn off night light",
		"enable dark mode",
		"disable night light",
		"light mode on koro",
		"ডার্ক মোড চালু করো",
		"নাইট লাইট বন্ধ করো",
	}
	no := []string{
		"how do i turn on dark mode?",
		"dark mode kivabe on korbo?",
		"don't turn on dark mode",
		"dark mode on koro na",
		"ডার্ক মোড চালু করো না",
		"dark mode on ache",
		"dark mode bhalo lage",
		"aj rate brishti hobe ki",
		"night e gan chalao",
		"brightness baraw",
		"dark mode settings kholo",
		"screenshot nao",
		"calculator kholo",
	}
	for _, s := range yes {
		if !darkIntent900(s) {
			t.Errorf("want dark intent: %q", s)
		}
	}
	for _, s := range no {
		if darkIntent900(s) {
			t.Errorf("want no dark intent: %q", s)
		}
	}
}

// The yes shapes must fall through every neighbour intent, so
// exactly one steer rides; brightness stays bright894-owned.
func TestDark900DisjointFromNeighbours(t *testing.T) {
	for _, s := range []string{
		"dark mode on koro",
		"night light chalu koro",
		"turn on dark mode",
		"ডার্ক মোড চালু করো",
	} {
		if !darkIntent900(s) {
			t.Errorf("want dark intent: %q", s)
		}
		if appLaunchIntent582(s) || appInputIntent588(s) ||
			winCloseIntent585(s) || winStateIntent587(s) ||
			mediaPlayIntent580(s) || mediaControlIntent581(s) ||
			browserIntent379(s) || computerUseIntent561(s) ||
			brightnessIntent894(s) {
			t.Errorf("dark phrase %q must fall through neighbours: launch=%v input=%v close=%v state=%v play=%v control=%v browser=%v computer=%v bright=%v",
				s, appLaunchIntent582(s), appInputIntent588(s),
				winCloseIntent585(s), winStateIntent587(s),
				mediaPlayIntent580(s), mediaControlIntent581(s),
				browserIntent379(s), computerUseIntent561(s),
				brightnessIntent894(s))
		}
	}
	if darkIntent900("brightness baraw") || !brightnessIntent894("brightness baraw") {
		t.Error("brightness must stay bright894 owned")
	}
}

func TestDark900NonDarkTurnUnchanged(t *testing.T) {
	a := deferralTestAgent(t)
	if _, err := a.Run(context.Background(), "who sang this song?"); err != nil {
		t.Fatal(err)
	}
	defs := defNameSet(a.toolDefinitions())
	for _, name := range []string{"launch", "ground", "input"} {
		if defs[name] {
			t.Fatalf("non-dark turn must not pre-reveal %s", name)
		}
	}
}
