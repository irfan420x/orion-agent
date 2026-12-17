package tools

// r326 lane B: dialog leg for read-only session actions
// (snapshot/scroll), closing the residual named in
// browser_dialog319.go. Root cause: dialog subscription was
// coupled to the SSRF network-intercept leg, so actions that
// correctly skip interception also skipped userPromptOpened —
// a dialog raised during snapshot/scroll evaluate blocked page
// JS to the 30s session timeout with a generic error and no
// evidence, the exact failure r319 closed for navigate/click/
// type. The legs are now decoupled: every session action
// subscribes the dialog event; only intercept actions subscribe
// the network event and add the intercept. Teardown unsubscribes
// exactly what was subscribed, and the intercept teardown
// (barrier/blank/neutralise) runs only when an intercept leg
// actually exists — a read-only snapshot must never blank the
// operator's tab. Residuals: a dialog already open before
// connect fires no event (all actions, pre-existing); overflow-
// dismissed dialogs carry no evidence line (below); subscribe
// is unscoped like the r319 intercept leg, so a dialog in
// another tab during the action window is also dismissed
// (accept=false, the safe direction, never approved); live
// Firefox proof UNVERIFIED.

import "encoding/json"

// browserDialogOnlyEvents326b is the subscribe/unsubscribe list
// for non-intercept actions: dialog dismissal only, no network
// event, no intercept — SSRF posture for read-only actions is
// unchanged (readable-page checks still gate what is read).
var browserDialogOnlyEvents326b = []string{
	"browsingContext.userPromptOpened",
}

// browserSubscribeEvents326b is the single subscribe list per
// leg, so teardown (which unsubscribes the recorded list) can
// never drift from setup.
func browserSubscribeEvents326b(intercept bool) []string {
	if intercept {
		return browserInterceptEvents319
	}
	return browserDialogOnlyEvents326b
}

// overflowVerdict326b handles events arriving while handler
// capacity is exhausted. A userPromptOpened dropped here would
// leave the dialog open blocking the page (and, pre-326b, the
// poison path could neutralise the tab at teardown): dismiss it
// fire-and-forget, never auto-accept, malformed params fall back
// to the session's own context like handleUserPrompt319. No
// evidence line is recorded on this path — bounded goroutines
// are the point of overflow handling, and the dismissal itself
// is the verdict. Every other method delegates to
// overflowVerdict (network/Fetch legs unchanged).
func (c *bidiConn) overflowVerdict326b(method string, params json.RawMessage) (string, any, bool) {
	if method == bidiFileDialogEvent350b {
		// r350b: evidence-only leg blocked nothing — no verdict
		// is owed and there is no close-picker command to send;
		// overflow evidence is lost (browser_filedialog350b.go).
		return "", nil, false
	}
	if method == bidiAuthEvent329 && !c.interceptLeg {
		// r344b: read-only leg blocked nothing — no verdict is
		// owed and a fire-and-forget cancel could steal another
		// client's challenge (browser_roauth344b.go).
		return "", nil, false
	}
	if method != "browsingContext.userPromptOpened" {
		return overflowVerdict(method, params)
	}
	var p struct {
		Context string `json:"context"`
	}
	_ = json.Unmarshal(params, &p)
	target := p.Context
	if target == "" {
		target = c.contextID
	}
	if target == "" {
		return "", nil, false
	}
	return "browsingContext.handleUserPrompt", map[string]any{
		"context": target, "accept": false,
	}, true
}
