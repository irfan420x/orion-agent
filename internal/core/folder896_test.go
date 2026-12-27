package core

import (
	"strings"
	"testing"
)

// r896 folder896: standard-folder open beyond Downloads.
// "documents folder kholo" / "pictures folder dekhao" /
// "home folder kholo" armed no pre-reveal intent at main
// e79afaaf: dlopen865 noun is downloads-only, applaunch582
// has no documents/pictures/home-folder noun,
// computeruse561 needs app/window/screen ctx. The launch
// tool already resolves a bare standard-folder name under
// home, so the same launch-kind=file + ground-proof steer
// applies; without arming, step 1 is tool_search/shell
// detours and the final can claim the folder open with no
// window/path evidence (the dlopen865 failure class).
func TestFolder896IntentTable(t *testing.T) {
	yes := []string{
		"documents folder kholo",
		"open the documents folder",
		"documents kholo",
		"pictures folder dekhao",
		"open pictures",
		"home folder kholo",
		"open my home folder",
		"documents folder e jao",
		"ডকুমেন্টস ফোল্ডার খোলো",
		"পিকচার্স ফোল্ডারটা খুলে দাও",
		"হোম ফোল্ডার খোলো",
		// Downloads leg stays armed (r865/r881/r889).
		"downloads folder kholo",
	}
	no := []string{
		"how do i open the documents folder?",
		"documents folder kivabe khulbo?",
		"documents folder bondho koro",
		"pictures folder e gan kholo",
		"documents page kholo",
		"home page kholo",
		"open the home page",
		"home kholo",
		"documents folder kholo na",
		"don't open the documents folder",
		"calculator kholo",
		"what is in my documents folder?",
		"music folder kholo",
		"open the document",
		"picture ta dekhao",
	}
	for _, s := range yes {
		if !dlOpenIntent865(s) {
			t.Errorf("want folder-open intent: %q", s)
		}
	}
	for _, s := range no {
		if dlOpenIntent865(s) {
			t.Errorf("want no folder-open intent: %q", s)
		}
	}
	// Gap pin: sibling intents really do miss it.
	for _, s := range []string{"documents folder kholo", "pictures folder dekhao", "home folder kholo"} {
		if appLaunchIntent582(s) || winStateIntent587(s) ||
			computerUseIntent561(s) || winCloseIntent585(s) ||
			appInputIntent588(s) || browserIntent379(s) {
			t.Errorf("sibling intent unexpectedly owns folder-open: %q", s)
		}
	}
	// Steer picker: Downloads byte-identical, other folders
	// named, never steered to Downloads.
	if got := dlOpenSteer896("downloads folder kholo"); got != dlOpenFirstActionSteer865 {
		t.Errorf("downloads steer changed: %q", got)
	}
	for input, want := range map[string]string{
		"documents folder kholo": "Documents",
		"pictures folder dekhao": "Pictures",
		"home folder kholo":      "Home",
	} {
		got := dlOpenSteer896(input)
		if !strings.Contains(got, want) || strings.Contains(got, "Downloads folder as target") {
			t.Errorf("steer for %q must name %s, got %q", input, want, got)
		}
		if !strings.Contains(got, "ground") || !strings.Contains(got, "do not tool_search") {
			t.Errorf("steer for %q must keep ground proof, got %q", input, got)
		}
	}
}
