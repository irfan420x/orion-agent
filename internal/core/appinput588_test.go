package core

import (
	"context"
	"testing"
)

// r588 appinput588: named-app interact turns fell through
// applaunch582 (launch verbs only, excludes click/type/scroll/
// press), computerUseIntent561 (ctx needs app/window/screen/
// desktop/laptop/browser words, not a bare named app),
// winclose585, browser379, mediaplay580/mediacontrol581 and
// shot549, so step 1 offered neither launch, ground nor input
// and the first steps were tool_search/skill/shell detours
// (shell typing = xdotool into the wrong window risk).
func TestAppInput588IntentTable(t *testing.T) {
	yes := []string{
		"notepad e hello lekho",
		"calculator e 5 jog 5 click koro",
		"settings e scroll koro niche",
		"terminal e ls type koro",
		"vs code e ctrl+s press koro",
		"notepad kholo, hello lekho",
		"type hello in notepad",
		"click the equals button in calculator",
		"scroll down in settings",
		"নোটপ্যাডে হ্যালো লেখো",
		"ক্যালকুলেটরে ক্লিক করো",
		"সেটিংসে স্ক্রল করো",
	}
	no := []string{
		"lekho",
		"click koro",
		"calculator kholo",
		"calculator bondho koro",
		"calculator ta maximize koro",
		"settings ta samne ano",
		"firefox e hello type koro",
		"browser e click koro",
		"youtube e gan chalao",
		"gan ta pause koro",
		"how do i type in notepad?",
		"notepad kivabe use korbo, lekho kivabe?",
		"download notepad app",
		"what is 17*23+5?",
		"screenshot nao",
		"prototype calculator",
		"laptop e calculator app ta kholo, tarpor screen e click kore type koro",
	}
	for _, s := range yes {
		if !appInputIntent588(s) {
			t.Errorf("want app-input intent: %q", s)
		}
	}
	for _, s := range no {
		if appInputIntent588(s) {
			t.Errorf("want no app-input intent: %q", s)
		}
	}
}

// The new intent must stay disjoint from the steers that own
// neighbouring turns, so exactly one steer rides and the
// winstate587 union (r589, winstate587 in main 647ce3fe)
// stays disjoint: state turns are winstate-owned.
func TestAppInput588DisjointFromNeighbours(t *testing.T) {
	for _, s := range []string{
		"notepad e hello lekho",
		"calculator e 5 jog 5 click koro",
		"settings e scroll koro niche",
		"terminal e ls type koro",
	} {
		if !appInputIntent588(s) {
			t.Errorf("want app-input intent: %q", s)
		}
		if appLaunchIntent582(s) || winCloseIntent585(s) || winStateIntent587(s) ||
			mediaPlayIntent580(s) || mediaControlIntent581(s) ||
			browserIntent379(s) || computerUseIntent561(s) {
			t.Errorf("app-input phrase %q must fall through neighbours today: launch=%v close=%v play=%v control=%v browser=%v computer=%v",
				s, appLaunchIntent582(s), winCloseIntent585(s),
				mediaPlayIntent580(s), mediaControlIntent581(s),
				browserIntent379(s), computerUseIntent561(s))
		}
	}
}

func TestAppInput588DisjointFromWinState587(t *testing.T) {
	for _, s := range []string{
		"calculator ta maximize koro",
		"settings ta samne ano",
		"terminal ta fullscreen koro",
	} {
		if appInputIntent588(s) || !winStateIntent587(s) {
			t.Errorf("state phrase %q: appinput=%v winstate=%v, want false/true",
				s, appInputIntent588(s), winStateIntent587(s))
		}
	}
}

func TestAppInput588NonInteractTurnUnchanged(t *testing.T) {
	a := deferralTestAgent(t)
	if _, err := a.Run(context.Background(), "who sang this song?"); err != nil {
		t.Fatal(err)
	}
	defs := defNameSet(a.toolDefinitions())
	for _, name := range []string{"launch", "ground", "input"} {
		if defs[name] {
			t.Fatalf("non-interact turn must not pre-reveal %s", name)
		}
	}
}
