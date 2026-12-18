package core

import (
	"strings"
	"testing"
)

// r400 Lane A: Atlas 4c621087 live-fail — model navigated twice
// plain instead of one chain navigate+type+click (14125 tokens,
// type/click/title NOT done). The r379 first-action steer taught
// the split ("navigate to the site, then snapshot, type and
// click"), contradicting the ONE-CALL ACT chain in the browser
// tool description. The steer must demand the chain in the FIRST
// call when typing/clicking is needed.
func TestChainSteer400FirstCallChain(t *testing.T) {
	steer := browserFirstActionSteer379
	for _, want := range []string{
		"already available",
		"first tool call",
		"ONE",
		"selector",
		"value",
		"text",
	} {
		if !strings.Contains(steer, want) {
			t.Errorf("steer missing %q: %q", want, steer)
		}
	}
	if strings.Contains(steer, "then snapshot, type") {
		t.Errorf("steer still teaches split navigate-then-snapshot-type: %q", steer)
	}
	// Lean: the steer rides every browser-intent turn; keep it
	// well under the prompt floor it is trying to save.
	if len(steer) > 700 {
		t.Errorf("steer = %d bytes, want <= 700 (lean)", len(steer))
	}
}
