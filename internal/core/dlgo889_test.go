package core

import (
	"testing"
)

// r889 dlgo889: open/show Downloads armed dlopen865, but
// go-to forms ("downloads folder e jao", "go to
// downloads", "ডাউনলোডস ফোল্ডারে যাও") armed nothing, so
// the Bengali-first Downloads ask started with launch/
// ground/input deferred and no ground proof steer.
func TestDlGo889IntentTable(t *testing.T) {
	yes := []string{
		"downloads folder e jao",
		"downloads e niye jao",
		"download folder e jao",
		"go to downloads",
		"go to the downloads folder",
		"take me to downloads",
		"ডাউনলোডস ফোল্ডারে যাও",
		"ডাউনলোড ফোল্ডারে নিয়ে যাও",
		"downloads folder kholo",
	}
	no := []string{
		"downloads folder e jao na",
		"ডাউনলোডস ফোল্ডারে যাও না",
		"don't go to downloads",
		"do not go to downloads",
		"go to the download page",
		"downloads page e jao",
		"downloads kivabe jabo?",
		"how do i go to downloads?",
		"downloads folder bondho koro",
		"gan ta download koro",
		"what is in my downloads folder?",
		"screen e jao",
	}
	for _, s := range yes {
		if !dlOpenIntent865(s) {
			t.Errorf("want downloads-go intent: %q", s)
		}
	}
	for _, s := range no {
		if dlOpenIntent865(s) {
			t.Errorf("want no downloads-go intent: %q", s)
		}
	}
	// Gap pin: pre-existing intents miss the go-to form.
	if appLaunchIntent582("downloads folder e jao") ||
		winStateIntent587("downloads folder e jao") ||
		computerUseIntent561("downloads folder e jao") {
		t.Error("pre-existing intent unexpectedly owns downloads-go")
	}
}
