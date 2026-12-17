package tools

// r350 lane B: BiDi file-picker evidence leg, closing the
// silent-success residual named in browser_session.go ("page
// script can still open the file picker from any click
// handler; the agent cannot choose a file in it").
//
// Before: input.fileDialogOpened was subscribed nowhere.
// Direct/label file-input clicks are refused, but a click
// handler calling input.click() opened the native picker and
// the action returned plain success with zero evidence; the
// modal picker then blocked the page, so the next snapshot/
// evaluate hung to a generic timeout and the model could
// repeat the click, stacking pickers. Same class dialog319 /
// roauth344b closed for JS dialogs / auth, on the one
// remaining modal surface.
//
// Now: every session action best-effort subscribes
// input.fileDialogOpened (recorded in subscribedEvents before
// the call so teardown unsubscribes exactly what may exist;
// failure is recorded evidence, never a regressed dialog/SSRF
// leg — a Firefox without the event keeps every action
// working). The leg is evidence-only: BiDi has no close-picker
// command Orion may use and input.setFiles would be choosing
// files, refused by design, so the evidence tells the operator
// to close/select in the picker and the model not to repeat
// the click. No poison (nothing of ours is blocked, no verdict
// is owed, the tab is never blanked); overflow claims no
// verdict. Innocent path (no picker) is byte-identical.
// Residuals: a picker already open before connect fires no
// event (all actions, pre-existing); overflow-dropped picker
// evidence is lost under flood (roauth344b parity); whether
// Firefox emits the event for script-opened pickers is
// live-proof territory — wording claims observation only
// (hint != proof); live Firefox proof UNVERIFIED.

import (
	"context"
	"encoding/json"
)

// bidiFileDialogEvent350b is the single source for subscribe,
// handler branch and teardown (via recorded subscribedEvents).
const bidiFileDialogEvent350b = "input.fileDialogOpened"

// subscribeBiDiFileDialog350b is the single file-picker
// subscribe leg for both intercept and read-only actions, so
// the two can never drift. Best-effort by design (r329/r344b):
// failure degrades to recorded evidence, not a failed action.
func subscribeBiDiFileDialog350b(ctx context.Context, conn *bidiConn, call bidiAuthCall329) {
	conn.subscribedEvents = append(conn.subscribedEvents, bidiFileDialogEvent350b)
	if err := call(ctx, "session.subscribe", map[string]any{
		"events": []string{bidiFileDialogEvent350b},
	}); err != nil {
		conn.recordDialog319(" File picker: file-picker observation unavailable on this browser (subscribe failed); a click may open a picker without further evidence.")
	}
}

// handleBiDiFileDialog350b renders one input.fileDialogOpened
// event as sanitized evidence: own-tab vs another tab (the
// subscribe is unscoped like the dialog leg, so a picker in
// another tab during the action window is also observed and
// must not be attributed to the acted-on tab) and single vs
// multiple selection. Element ids and any path are never
// echoed (go-security-audit: opaque ids are not evidence).
// Malformed params yield generic evidence, never a poison —
// no verdict is owed on this leg.
func handleBiDiFileDialog350b(params json.RawMessage, ownContext string) string {
	var p struct {
		Context  string `json:"context"`
		Multiple bool   `json:"multiple"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return " File picker: a native file picker opened during this action but its details were unreadable; Orion cannot choose files, so it stays open blocking the page until the operator closes or selects in it — do not repeat the click."
	}
	where := "in this tab"
	if p.Context != "" && ownContext != "" && p.Context != ownContext {
		where = "in another tab"
	}
	kind := "single-file"
	if p.Multiple {
		kind = "multiple-file"
	}
	return " File picker: a native " + kind + " picker opened " + where +
		" during this action; Orion cannot choose files, so it stays open blocking the page until the operator closes or selects in it — do not repeat the click."
}
