package tools

// r387 lane A: teardown blanked the owner's live tab after a
// successful click (Atlas 85230fa0: type+click PASS, post-click
// snapshot about:blank, title FAIL). Root cause: two over-broad
// legs — handleBiDiEvent marked a context hostile (failedCtx,
// blanked before removeIntercept) for ANY guard refusal, and
// neutralise unconditionally added the chosen context to its
// targets. One benign subresource refusal on a public page
// (extension scheme, DNS-resolution failure, embedded
// credentials) doomed the whole tab even though its fail verdict
// landed cleanly; a hostile child/other tab blanked the owner's
// tab too.
//
// Fix: hostile only on a proven non-public target
// (errNonPublicBrowserTarget) or verdict-slot flood (caller
// unchanged); other refusals still fail that request closed
// in-browser. Neutralise blanks exactly the hostile/blocked set;
// the chosen tab is blanked only when it is in that set, or the
// set is empty (unknown-context poison — fail-closed unchanged).
// Preserved: proven private attempt by the chosen tab blanks
// before removal; poison/unproven verdict blanks blocked
// contexts; removeIntercept failure feeds neutralise (r337b).

import "errors"

// hostileRefusal387 reports whether a guard refusal proves a
// non-public target attempt, the only refusal class that marks
// its context for teardown blanking.
func hostileRefusal387(err error) bool {
	return errors.Is(err, errNonPublicBrowserTarget)
}

// neutraliseTargets387 is the exact blank set: the recorded
// hostile/blocked contexts, or the chosen context alone when
// none was recorded (unknown-context poison, fail-closed).
func neutraliseTargets387(chosen string, extra map[string]bool) []string {
	if len(extra) == 0 {
		return []string{chosen}
	}
	ids := make([]string, 0, len(extra))
	for id := range extra {
		ids = append(ids, id)
	}
	return ids
}
