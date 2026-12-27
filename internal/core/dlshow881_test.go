package core

import (
	"testing"
)

// r881 dlshow881: English "show downloads" armed dlopen865,
// but Banglish/Bengali show forms ("downloads folder ta
// dekhao", "ডাউনলোডস ফোল্ডারটা দেখাও") armed nothing, so the
// Bengali-first Downloads ask started with launch/ground/
// input deferred and no ground proof steer.
func TestDlShow881IntentTable(t *testing.T) {
	yes := []string{
		"downloads folder ta dekhao",
		"downloads ta dekhiye dao",
		"download folder dekha dao",
		"ডাউনলোডস ফোল্ডারটা দেখাও",
		"ডাউনলোড ফোল্ডার দেখিয়ে দাও",
		"show downloads",
		"downloads folder kholo",
	}
	no := []string{
		"screen ta dekhao",
		"gan ta dekhao",
		"downloads folder ta dekhao na",
		"downloads kivabe dekhbo?",
		"how do i show downloads?",
		"downloads folder bondho koro",
		"gan ta download koro",
		"what is in my downloads folder?",
	}
	for _, s := range yes {
		if !dlOpenIntent865(s) {
			t.Errorf("want downloads-show intent: %q", s)
		}
	}
	for _, s := range no {
		if dlOpenIntent865(s) {
			t.Errorf("want no downloads-show intent: %q", s)
		}
	}
	// Gap pin: pre-existing intents miss the dekhao form.
	if appLaunchIntent582("downloads folder ta dekhao") ||
		winStateIntent587("downloads folder ta dekhao") ||
		computerUseIntent561("downloads folder ta dekhao") {
		t.Error("pre-existing intent unexpectedly owns downloads-dekhao")
	}
}
