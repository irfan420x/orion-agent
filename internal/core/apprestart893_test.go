package core

import (
	"strings"
	"testing"
)

// r893 apprestart893: named-app restart/reopen follow-ups
// armed nothing at main e79afaaf — applaunch582 verbs lack
// restart/reopen/relaunch (word-boundary open does not match
// reopen) and its blanket bondho/close exclusion kills the
// close-then-reopen shape; winclose585 excludes kholo,
// appinput588/winstate587/computerUse561/media/browser
// intents have no named-app restart class. Step 1 offered
// neither launch nor ground/input, so a one-action restart
// was tool_search/shell kill+relaunch detours by
// construction.
func TestAppRestart893IntentTable(t *testing.T) {
	yes := []string{
		"calculator ta restart koro",
		"terminal restart koro",
		"reopen notepad",
		"settings relaunch koro",
		"vs code restart koro",
		"files ta reopen koro",
		"terminal ta bondho kore abar kholo",
		"calculator ta close kore abar open koro",
		"close the terminal and open it again",
		"ক্যালকুলেটরটা রিস্টার্ট করো",
		"টার্মিনাল বন্ধ করে আবার খোলো",
	}
	no := []string{
		"restart koro",
		"laptop restart koro",
		"computer ta restart koro",
		"gan ta restart koro",
		"song ta restart koro",
		"firefox restart koro",
		"calculator restart koro na",
		"don't restart the calculator",
		"how do i restart calculator?",
		"calculator kivabe restart korbo?",
		"calculator bondho koro",
		"restart the download",
		"টার্মিনাল রিস্টার্ট করো না",
	}
	for _, s := range yes {
		if !appLaunchIntent582(s) {
			t.Errorf("want app-restart intent: %q", s)
		}
	}
	for _, s := range no {
		if appLaunchIntent582(s) {
			t.Errorf("want no app-restart intent: %q", s)
		}
	}
	// Regression: plain launch shapes keep arming.
	for _, s := range []string{"calculator kholo", "open the terminal"} {
		if !appLaunchIntent582(s) {
			t.Errorf("want app-launch intent (regression): %q", s)
		}
	}
}

// The steer must name the restart sequence (grounded close
// first, then launch, never shell kill) so a restart turn
// does not just launch a second copy or pkill the app.
func TestAppRestart893SteerNamesRestart(t *testing.T) {
	for _, want := range []string{"restart", "close button", "kill"} {
		if !strings.Contains(appLaunchFirstActionSteer582, want) {
			t.Errorf("steer missing %q: %q", want, appLaunchFirstActionSteer582)
		}
	}
}
