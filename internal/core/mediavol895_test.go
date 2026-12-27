package core

import (
	"testing"
)

// r895 volspell895: volume baraw/komaw spellings armed
// nothing at main e79afaaf (bright894 residual) —
// mediaControlVerb581 carries only barhao/komao, so
// "volume baraw" matched no verb class and step 1 offered
// neither browser/input/ground/launch. Brightness stays
// bright894-owned (media noun still required here);
// negations/how-to/bare baraw keep today's path.
func TestMediaVol895IntentTable(t *testing.T) {
	yes := []string{
		"volume baraw",
		"volume ta komaw",
		"sound baraw",
		"gan er sound komaw",
		"video er volume komaw",
		"volume barhao",
		"volume baraw na",
	}
	no := []string{
		"volume baraw koro na",
		"sound komaw koro na",
		"volume barhao koro na",
		"how do i baraw the volume?",
		"brightness baraw",
		"screen er alo komaw",
		"alo baraw",
		"baraw",
	}
	for _, s := range yes {
		if !mediaControlIntent581(s) {
			t.Errorf("want media-control intent: %q", s)
		}
		if browserIntent379(s) || computerUseIntent561(s) ||
			mediaPlayIntent580(s) || appLaunchIntent582(s) ||
			appInputIntent588(s) || winCloseIntent585(s) ||
			winStateIntent587(s) {
			t.Errorf("volume phrase %q must fall through neighbours", s)
		}
	}
	for _, s := range no {
		if mediaControlIntent581(s) {
			t.Errorf("want no media-control intent: %q", s)
		}
	}
}
