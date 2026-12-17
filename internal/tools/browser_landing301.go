package tools

// r301 lane B: post-action landing evidence for the mutating
// session actions (click/type/scroll).
//
// Before this slice, after an ok:true reply + settle: click
// re-read where the tab landed best-effort and SILENTLY omitted
// the Origin line when the read failed (success text identical
// in shape to a verified landing — hint presented as proof by
// omission), a click landing on a non-public page returned a
// plain Kind=denied refusal even though the click DID land
// (reads as safe-to-retry; blind retry can double-submit), and
// type/scroll never re-read the landing at all, asserting the
// pre-action expect_origin as if current even if page JS
// navigated the tab during settle.
//
// One landing step for all three actions, same terminal
// vocabulary as the pending r299 actunknown leg (evaluate-lost /
// settle-after-ok): the effect did land, so an unreadable or
// non-public landing is terminal-unknown with verified=no and a
// do-not-repeat instruction — never silent success, never plain
// denied. A readable landing is evidence: the landed Origin
// line (origin only, no path/query) for the next action's
// expect_origin binding. The non-public error stays generic:
// the landing URL was never snapshot-approved for disclosure
// (same leak boundary as the pre-action origin check).

import (
	"context"
	"fmt"

	"github.com/irfan/orion/internal/browserargs"
)

// browserPostActionLanding301 re-reads the tab URL once after a
// mutating action replied ok and settled. It returns the
// evidence suffix for the success text (" Origin: <origin>." or
// the about:blank statement), or a terminal-unknown error.
func (t *browserTool) browserPostActionLanding301(ctx context.Context, conn browserSessionConn, action string) (string, error) {
	unknown := func(reason string) (string, error) {
		return "", &ToolError{Tool: t.Name(), Kind: "execution", Err: fmt.Errorf(
			"%s via %s: terminal state: unknown; the effect did land (the page replied ok) but %s; verified=no; do not repeat the %s blindly — snapshot again first to see the current page state",
			action, conn.engine(), reason, action)}
	}
	loc, err := conn.currentURL(ctx)
	if err != nil {
		return unknown("where the tab landed could not be read")
	}
	if err := t.checkReadablePage(ctx, loc); err != nil {
		// Generic on purpose: never echo the non-public
		// landing URL (host/path were not approved for
		// disclosure). Snapshot will refuse it too, so the
		// next step is navigating back to a public page.
		return "", &ToolError{Tool: t.Name(), Kind: "execution", Err: fmt.Errorf(
			"%s via %s: terminal state: unknown; the effect did land (the page replied ok) and the tab landed on a non-public page, which is refused and was not read; verified=no; do not repeat the %s blindly — navigate to a public page first, then snapshot",
			action, conn.engine(), action)}
	}
	if loc == "about:blank" {
		return " Landed on about:blank (no origin).", nil
	}
	origin, err := browserargs.OriginOf(loc)
	if err != nil {
		return unknown("the landed page has no derivable origin")
	}
	// Verified, readable landed tab is the known active tab
	// (fetchguard287.go), whichever action landed it there.
	recordActiveTab287(loc, action)
	return fmt.Sprintf(" Origin: %s.", origin), nil
}
