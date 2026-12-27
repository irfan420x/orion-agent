package core

import (
	"testing"
)

// r865 dlopen865: "Downloads folder kholo" fell through
// applaunch582 ("download" exclusion, no downloads noun),
// winstate587 (download+kholo excluded) and computeruse561
// (no app/window/screen ctx), so launch/ground/input stayed
// deferred and the Downloads proof task started with
// tool_search/shell detours and no window/path evidence.
func TestDlOpen865IntentTable(t *testing.T) {
	yes := []string{
		"downloads folder kholo",
		"open downloads",
		"show downloads",
		"show the downloads folder",
		"open the downloads folder",
		"download folder ta kholo",
		"ডাউনলোডস ফোল্ডার খোলো",
		"ডাউনলোড ফোল্ডারটা খুলে দাও",
	}
	no := []string{
		"gan ta download koro",
		"download this song",
		"downloads folder e gan kholo",
		"how do i open downloads?",
		"how to show downloads?",
		"how to download a file?",
		"downloads kivabe khulbo?",
		"downloads folder bondho koro",
		"open youtube",
		"calculator kholo",
		"what is in my downloads folder?",
	}
	for _, s := range yes {
		if !dlOpenIntent865(s) {
			t.Errorf("want downloads-open intent: %q", s)
		}
	}
	for _, s := range no {
		if dlOpenIntent865(s) {
			t.Errorf("want no downloads-open intent: %q", s)
		}
	}
	// Gap pin: the pre-existing intents really do miss it.
	if appLaunchIntent582("downloads folder kholo") ||
		winStateIntent587("downloads folder kholo") ||
		computerUseIntent561("downloads folder kholo") {
		t.Error("pre-existing intent unexpectedly owns downloads-open")
	}
}
