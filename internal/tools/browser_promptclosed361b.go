package tools

// r361 lane B: BiDi dialog-accepted evidence leg, closing the
// userPromptClosed residual (zero handling on main 2fbad935).
//
// Before: browsingContext.userPromptClosed was subscribed
// nowhere. handleUserPrompt319 always dismisses (accept=false,
// never auto-accept) and records "dismissed" — but if the owner
// or another client ACCEPTS a confirm/prompt/beforeunload in
// the browser window before/while that dismiss lands, nothing
// recorded it: the result could claim dismissed while the
// confirmed action actually proceeded (destructive confirm
// approved, prompt submitted, navigation allowed), false
// evidence inviting wrong next steps. Same evidence class
// dialog319/ctxdestroyed357b/logentry358 closed for dialogs,
// tab death and page errors. (historyUpdated was the other
// candidate: weaker — SPA history updates are same-origin and
// landing301 re-reads the landed URL, so origin evidence is
// not stale.)
//
// Now: every session action best-effort subscribes
// browsingContext.userPromptClosed (recorded in
// subscribedEvents before the call so teardown unsubscribes
// exactly what may exist; failure is recorded evidence, never
// a regressed dialog/SSRF leg). Only an unambiguous acceptance
// is evidence: confirm/prompt/beforeunload with accepted=true
// cannot be Orion's (we only send accept=false). Silent by
// design: accepted=false (ours vs owner's dismiss is
// indistinguishable and already evidenced by the opened leg;
// recording it would duplicate and evict the 5-slot evidence
// cap) and alert (accept has no effect, always acknowledged,
// so its accepted flag is ambiguous — never attribute it).
// Another tab's closure is dropped, never echoed. Evidence-
// only: no poison (a closed dialog blocks nothing, no verdict
// is owed); overflow claims no verdict. Innocent path (no
// dialog, or only Orion's dismissals) is byte-identical apart
// from one subscribe call. Context id and userText are never
// decoded/echoed (go-security-audit: prompt input may be a
// secret; opaque ids are not evidence).
//
// Residuals: an owner-accepted alert is invisible (ambiguous
// flag, above); a dialog accepted before connect or after the
// evidence drain is unseen (all legs, pre-existing);
// overflow-dropped evidence is lost under flood (roauth344b
// parity); whether Firefox reports accepted=true exactly for
// owner acceptance in this setup is live-proof territory —
// wording claims observation only (hint != proof); live
// Firefox proof UNVERIFIED.

import (
	"context"
	"encoding/json"
	"fmt"
)

// bidiPromptClosedEvent361b is the single source for subscribe,
// handler branch and teardown (via recorded subscribedEvents).
const bidiPromptClosedEvent361b = "browsingContext.userPromptClosed"

// subscribeBiDiPromptClosed361b is the single dialog-accepted
// subscribe leg for both intercept and read-only actions, so
// the two can never drift. Best-effort by design (r329/r344b/
// r350b/r357b/r358): failure degrades to recorded evidence,
// not a failed action.
func subscribeBiDiPromptClosed361b(ctx context.Context, conn *bidiConn, call bidiAuthCall329) {
	conn.subscribedEvents = append(conn.subscribedEvents, bidiPromptClosedEvent361b)
	if err := call(ctx, "session.subscribe", map[string]any{
		"events": []string{bidiPromptClosedEvent361b},
	}); err != nil {
		conn.recordDialog319(" Dialog: dialog-acceptance observation unavailable on this browser (subscribe failed); if a dialog is accepted in the browser window during this action it would not be reported here.")
	}
}

// handleBiDiPromptClosed361b renders one
// browsingContext.userPromptClosed event as sanitized evidence,
// or ok=false when it is not unambiguous new evidence
// (accepted=false, alert, or another tab). Malformed params
// yield generic evidence, never a poison — no verdict is owed
// on this leg.
func handleBiDiPromptClosed361b(params json.RawMessage, ownContext string) (string, bool) {
	var p struct {
		Context  string `json:"context"`
		Accepted bool   `json:"accepted"`
		Type     string `json:"type"`
		// userText deliberately not decoded: never echoed.
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return " Dialog: a dialog closed during this action but its details were unreadable; snapshot before assuming it was dismissed.", true
	}
	if !p.Accepted || p.Type == "alert" {
		return "", false
	}
	if p.Context != "" && ownContext != "" && p.Context != ownContext {
		return "", false
	}
	kind := sanitizeSessionField(p.Type, 32)
	if kind == "" {
		kind = "unknown"
	}
	return fmt.Sprintf(" Dialog: %s was ACCEPTED during this action — Orion never accepts dialogs (it dismisses them), so the acceptance came from the browser window or another client and the confirmed action may have proceeded; snapshot before assuming it was declined.", kind), true
}
