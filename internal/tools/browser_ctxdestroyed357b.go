package tools

// r357 lane B: BiDi tab-destroyed evidence leg, closing the
// contextDestroyed residual (zero handling on main 71704c89).
//
// Before: browsingContext.contextDestroyed was subscribed
// nowhere. If the acted-on tab closed or crashed mid-action
// (operator closes it, page script window.close(), renderer
// death), the in-flight evaluate/click failed with a generic
// BiDi error or burned its timeout, with zero evidence the tab
// itself died — inviting a blind retry into a dead tab. The CDP
// leg solved its twin in r329b (Inspector.targetCrashed
// fail-fast evidence); BiDi had no twin. Same evidence class
// dialog319/roauth344b/filedialog350b closed for dialogs, auth
// and file pickers.
//
// Now: every session action best-effort subscribes
// browsingContext.contextDestroyed (recorded in subscribedEvents
// before the call so teardown unsubscribes exactly what may
// exist; failure is recorded evidence, never a regressed
// dialog/SSRF leg — a Firefox without the event keeps every
// action working). The leg is evidence-only: no poison (nothing
// of ours is blocked, no verdict is owed, the browser is never
// blanked for it); overflow claims no verdict. Innocent path
// (tab survives) is byte-identical apart from one subscribe
// call. Residuals: a tab destroyed before connect fires no
// event (pre-existing); overflow-dropped evidence is lost under
// flood (roauth344b parity); this leg does not fail the
// in-flight call fast — evidence drains into the action result
// beside dialog evidence, a fail-fast channel is a follow-up;
// whether Firefox emits the event for renderer-crash tab death
// is live-proof territory — wording claims observation only
// (hint != proof); live Firefox proof UNVERIFIED.

import (
	"context"
	"encoding/json"
)

// bidiCtxDestroyedEvent357b is the single source for subscribe,
// handler branch and teardown (via recorded subscribedEvents).
const bidiCtxDestroyedEvent357b = "browsingContext.contextDestroyed"

// subscribeBiDiCtxDestroyed357b is the single tab-destroyed
// subscribe leg for both intercept and read-only actions, so
// the two can never drift. Best-effort by design (r329/r344b/
// r350b): failure degrades to recorded evidence, not a failed
// action.
func subscribeBiDiCtxDestroyed357b(ctx context.Context, conn *bidiConn, call bidiAuthCall329) {
	conn.subscribedEvents = append(conn.subscribedEvents, bidiCtxDestroyedEvent357b)
	if err := call(ctx, "session.subscribe", map[string]any{
		"events": []string{bidiCtxDestroyedEvent357b},
	}); err != nil {
		conn.recordDialog319(" Tab closed: tab-close observation unavailable on this browser (subscribe failed); if the tab closes during this action it would fail without further evidence.")
	}
}

// handleBiDiCtxDestroyed357b renders one
// browsingContext.contextDestroyed event as sanitized evidence:
// own-tab vs another tab (the subscribe is unscoped like the
// dialog leg, so a tab closing elsewhere during the action
// window is also observed and must not be attributed to the
// acted-on tab). Context ids are never echoed
// (go-security-audit: opaque ids are not evidence). Malformed
// params yield generic evidence, never a poison — no verdict is
// owed on this leg.
func handleBiDiCtxDestroyed357b(params json.RawMessage, ownContext string) string {
	var p struct {
		Context string `json:"context"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return " Tab closed: a tab was closed or crashed during this action but its details were unreadable; if the action failed, do not retry it blindly — snapshot first to see what tab is in front."
	}
	where := "this tab"
	if p.Context != "" && ownContext != "" && p.Context != ownContext {
		where = "another tab"
	}
	return " Tab closed: " + where + " was closed or crashed during this action; if the action failed, do not retry it blindly — snapshot first to see what tab is in front."
}
