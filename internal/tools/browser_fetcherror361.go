package tools

// r361 lane A: BiDi main-document load-failure evidence leg,
// closing the network.fetchError residual (zero handling on
// main 2fbad935; the CDP twin loadfail358b already exists).
//
// Before: network.fetchError was subscribed nowhere. A
// main-document network failure in a Firefox session action
// (DNS, TLS, connection reset/refused, a redirect hop) fired
// fetchError and often no load completion: navigate errored
// generically or the wait burned to timeout, and extraction/
// snapshot ran on the browser error page, its text shaping
// like a slow page's content with zero evidence the document
// itself failed at the network layer.
//
// Now: every session action best-effort subscribes
// network.fetchError (recorded in subscribedEvents before the
// call so teardown unsubscribes exactly what may exist;
// failure is recorded evidence, never a regressed dialog/SSRF
// leg). Only own-context navigation fetchErrors are recorded
// (spec: navigation is non-null only for a document navigation
// request, null for subresources): subresource failures are
// noise (loadfail358b Document-only parity), another tab's
// failure is not this action's evidence, and a null/worker
// context is unattributable. First wins under recordDialog319's
// 5-slot cap — a failed document ends the navigation, later
// ones are knock-on noise, and a flood cannot evict
// dialog/auth evidence. Evidence-only: no poison (nothing of
// ours is blocked, no verdict is owed); overflow claims no
// verdict and does not poison. Innocent path (document loads)
// is byte-identical apart from one subscribe call.
//
// errorText is browser-supplied: sanitized and capped like the
// CDP twin. The request URL (path/query/userinfo may carry
// secrets), request/navigation/context ids and headers are
// never echoed (go-security-audit: opaque ids are not
// evidence). An aborted load is worded canceled, never as
// failure (hint != proof — this also covers aborts our own
// SSRF failRequest caused). Malformed params are dropped:
// they cannot prove a document failed (loadfail358b parity).
//
// Residuals: a failure before connect or after the evidence
// drain is unseen (all legs, pre-existing); overflow-dropped
// evidence is lost under flood (roauth344b parity); whether
// Firefox emits fetchError with a navigation id for every
// error-page navigation is live-proof territory — wording
// claims observation only; live Firefox proof UNVERIFIED.

import (
	"context"
	"encoding/json"
	"strings"
)

// bidiFetchErrorEvent361 is the single source for subscribe,
// handler branch and teardown (via recorded subscribedEvents).
const bidiFetchErrorEvent361 = "network.fetchError"

// subscribeBiDiFetchError361 is the single load-failure
// subscribe leg for both intercept and read-only actions, so
// the two can never drift. Best-effort by design (r329/r344b/
// r350b/r357b/r358): failure degrades to recorded evidence,
// not a failed action.
func subscribeBiDiFetchError361(ctx context.Context, conn *bidiConn, call bidiAuthCall329) {
	conn.subscribedEvents = append(conn.subscribedEvents, bidiFetchErrorEvent361)
	if err := call(ctx, "session.subscribe", map[string]any{
		"events": []string{bidiFetchErrorEvent361},
	}); err != nil {
		conn.recordDialog319(" Load failed: load-failure observation unavailable on this browser (subscribe failed); a main-document network failure during this action would explain a browser error page without further evidence.")
	}
}

// handleBiDiFetchError361 renders one network.fetchError event
// as sanitized evidence, or ok=false when the event is not
// this action's main-document failure (subresource, another
// tab, null context, or malformed params).
func handleBiDiFetchError361(params json.RawMessage, ownContext string) (string, bool) {
	var p struct {
		Context    string `json:"context"`
		ErrorText  string `json:"errorText"`
		Navigation string `json:"navigation"`
	}
	if json.Unmarshal(params, &p) != nil {
		return "", false
	}
	if p.Navigation == "" || p.Context == "" ||
		(ownContext != "" && p.Context != ownContext) {
		return "", false
	}
	detail := ""
	if shaped := sanitizeSessionField(p.ErrorText, 200); shaped != "" {
		detail = " (" + shaped + ")"
	}
	if strings.Contains(strings.ToUpper(p.ErrorText), "ABORTED") {
		return " Load canceled: the main document load was canceled" + detail +
			"; the text below may be incomplete or the browser error page, not the site's content.", true
	}
	return " Load failed: the main document failed to load" + detail +
		"; the text below may be the browser error page, not the site's content.", true
}

// recordFetchError361 records the first main-document
// fetchError evidence; later ones are dropped so the leg
// holds exactly one slot of recordDialog319's 5-slot cap.
func (c *bidiConn) recordFetchError361(evidence string) {
	c.mu.Lock()
	if c.fetchError361 || len(c.dialogs319) >= 5 {
		c.mu.Unlock()
		return
	}
	c.fetchError361 = true
	c.mu.Unlock()
	c.recordDialog319(evidence)
}
