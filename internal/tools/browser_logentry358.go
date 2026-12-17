package tools

// r358 lane A: BiDi page-error evidence leg, closing the
// log.entryAdded residual (zero handling on main 3c3b53df).
//
// Before: log.entryAdded was subscribed nowhere. A page JS
// exception or console.error during a session action — often
// the exact reason a page renders blank/broken or a click does
// nothing — produced zero evidence: the result read as generic
// failure or silent success, inviting a blind retry. Same
// evidence class dialog319/roauth344b/filedialog350b/
// ctxdestroyed357b closed for dialogs, auth, pickers, tab death.
//
// Now: every session action best-effort subscribes
// log.entryAdded (recorded in subscribedEvents before the call
// so teardown unsubscribes exactly what may exist; failure is
// recorded evidence, never a regressed dialog/SSRF leg).
// Evidence-only: no poison (nothing of ours is blocked, no
// verdict is owed); overflow claims no verdict and does not
// poison. Innocent path (no page errors) is byte-identical
// apart from one subscribe call.
//
// Log entries differ from the sibling legs: a page can spam
// console.error, and console text is page content. Guards:
// only level=error is recorded (info/debug/warn are noise and
// token burn); an entry whose source context is another tab is
// dropped, never echoed (the subscribe is unscoped like the
// dialog leg, but another tab's console text is not this
// action's evidence); a 3-slot budget (2 error lines + 1 capped
// notice) inside recordDialog319's 5-slot cap keeps room for
// dialog/auth/download evidence. Text is sanitizeSessionField'd
// (200 runes); context/realm ids, stackTrace and args are never
// echoed (go-security-audit: opaque ids and unbounded page
// structures are not evidence).
//
// Residuals: warn-level entries not recorded; errors before
// connect or after the evidence drain are unseen (all legs,
// pre-existing); overflow-dropped evidence is lost under flood
// (roauth344b parity); a secret the page itself logs in error
// text is echoed capped/sanitized, same class as dialog
// messages and evaluate exception text already surfaced; the
// CDP twin (Log.entryAdded/Runtime.exceptionThrown) is a
// follow-up; whether Firefox emits type=javascript for uncaught
// exceptions in this setup is live-proof territory — wording
// claims observation only (hint != proof); live Firefox proof
// UNVERIFIED.

import (
	"context"
	"encoding/json"
	"fmt"
)

// bidiLogEntryEvent358 is the single source for subscribe,
// handler branch and teardown (via recorded subscribedEvents).
const bidiLogEntryEvent358 = "log.entryAdded"

// subscribeBiDiLogEntry358 is the single page-error subscribe
// leg for both intercept and read-only actions, so the two can
// never drift. Best-effort by design (r329/r344b/r350b/r357b):
// failure degrades to recorded evidence, not a failed action.
func subscribeBiDiLogEntry358(ctx context.Context, conn *bidiConn, call bidiAuthCall329) {
	conn.subscribedEvents = append(conn.subscribedEvents, bidiLogEntryEvent358)
	if err := call(ctx, "session.subscribe", map[string]any{
		"events": []string{bidiLogEntryEvent358},
	}); err != nil {
		conn.recordDialog319(" Page error: page-error observation unavailable on this browser (subscribe failed); a page JS error during this action would explain a blank/broken page without further evidence.")
	}
}

// handleBiDiLogEntry358 renders one log.entryAdded event as
// sanitized evidence, or ok=false when the entry is not this
// action's evidence (non-error level, or another tab's entry).
// Malformed params yield generic evidence, never a poison — no
// verdict is owed on this leg.
func handleBiDiLogEntry358(params json.RawMessage, ownContext string) (string, bool) {
	var p struct {
		Level  string `json:"level"`
		Type   string `json:"type"`
		Text   string `json:"text"`
		Source struct {
			Context string `json:"context"`
		} `json:"source"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return " Page error: a page error was reported during this action but its details were unreadable; if the page looks blank/broken, snapshot first instead of retrying blindly.", true
	}
	if p.Level != "error" {
		return "", false
	}
	if p.Source.Context != "" && ownContext != "" && p.Source.Context != ownContext {
		return "", false
	}
	kind := sanitizeSessionField(p.Type, 32)
	if kind == "" {
		kind = "console"
	}
	text := sanitizeSessionField(p.Text, 200)
	if text == "" {
		return fmt.Sprintf(" Page error: %s error with no message during this action; if the page looks blank/broken, this may explain it — snapshot before retrying.", kind), true
	}
	return fmt.Sprintf(" Page error: %s %q during this action; if the page looks blank/broken, this may explain it — snapshot before retrying.", kind, text), true
}

// recordLogEntry358 appends page-error evidence under a 3-slot
// budget (2 error lines + 1 capped notice) so a console.error
// flood cannot evict dialog/auth/download evidence from
// recordDialog319's 5-slot cap or mislabel itself as dialogs.
func (c *bidiConn) recordLogEntry358(evidence string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.logEntries358 >= 3 || len(c.dialogs319) >= 5 {
		return
	}
	if c.logEntries358 == 2 {
		evidence = " Page error: further page errors not shown (evidence capped); the first errors above are the evidence."
	}
	c.dialogs319 = append(c.dialogs319, evidence)
	c.logEntries358++
}
