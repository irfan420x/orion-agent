package tools

import "testing"

// r546 (Atlas 21:46 order, leg 2): intercept verdict-delivery
// failure must not blank the owner's tab when the only unproven
// verdict was for a guard-approved public request. Teardown
// neutralise targets exactly the contexts with an unproven
// non-public/unknown verdict; empty set (unknown-context poison)
// still blanks the chosen tab fail-closed (r387 preserved).
func TestShot546NeutraliseTargetsUnprovenOnly(t *testing.T) {
	// Approved-public verdict failure: no unproven contexts, but
	// poison came from a KNOWN public request — caller passes
	// knownPublicOnly=true, nothing is blanked.
	if got := neutraliseTargets546("owner", nil, true); len(got) != 0 {
		t.Errorf("public-only poison targets = %v, want none", got)
	}
	// Unknown-context poison: chosen tab blanked fail-closed.
	if got := neutraliseTargets546("owner", nil, false); len(got) != 1 || got[0] != "owner" {
		t.Errorf("unknown poison targets = %v, want [owner]", got)
	}
	// Unproven non-public in a child context: only that context.
	got := neutraliseTargets546("owner", map[string]bool{"child": true}, false)
	if len(got) != 1 || got[0] != "child" {
		t.Errorf("child unproven targets = %v, want [child]", got)
	}
	// Unproven in owner context itself: owner blanked.
	got = neutraliseTargets546("owner", map[string]bool{"owner": true}, true)
	if len(got) != 1 || got[0] != "owner" {
		t.Errorf("owner unproven targets = %v, want [owner]", got)
	}
}
