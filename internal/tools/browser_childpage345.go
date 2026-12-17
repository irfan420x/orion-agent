package tools

// r345 lane A: child Page.enable fail-closed on the extract path,
// closing the documented residual in browser_childresume336b.go.
//
// Before: handleAttachedTarget discarded the result of child
// Page.enable (`_, _ =`, r325) and resumed the child anyway,
// while its sibling Fetch.enable and resume legs both failed
// closed (poison + Target.closeTarget). A refused Page.enable
// (session dying, target crashed between attach and enable)
// meant a popup/OOPIF JS dialog fired no
// Page.javascriptDialogOpening on its session, drivePage never
// dismissed it, and the main page stalled to nav timeout with
// partial text and zero cause — the silent-hang class of
// contfail328b/download334/childresume336b, in disjoint code.
//
// Now: page/iframe Page.enable refusal takes the same
// fail-closed leg — poison (teardown must not release
// interception unseen), close the child when its id is known,
// and do not resume it. Workers/other types have no Page
// domain: no call, resume as today. Innocent path is the
// identical single Page.enable call, no extra RPC. No URL or
// page content is read or reported (go-security-audit).
// Residuals: no user-visible evidence line (needs drivePage
// drain plumbing, cdpevidence335b area); a dialog already open
// before attach fires no event; live Chromium proof UNVERIFIED.

import "context"

// enableChildPage345 reports whether the child may be resumed.
func enableChildPage345(ctx context.Context, sessionCall cdpSessionCall336b, call cdpCall336b, poison func(), sessionID, targetID, targetType string) bool {
	if targetType != "page" && targetType != "iframe" {
		return true
	}
	if err := sessionCall(ctx, sessionID, "Page.enable", map[string]any{}); err != nil {
		poison()
		if targetID != "" {
			_ = call(ctx, "Target.closeTarget", map[string]any{"targetId": targetID})
		}
		return false
	}
	return true
}
