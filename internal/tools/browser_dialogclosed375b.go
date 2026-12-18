package tools

// r375 lane B: JS dialog close-outcome evidence for the Chromium
// CDP extract path, closing the Page.javascriptDialogClosed
// residual (zero handling on main 7b306902).
//
// Before: drivePage dismissed Page.javascriptDialogOpening
// (r325, never auto-accepted) and recorded "dismissed" when the
// Page.handleJavaScriptDialog call succeeded, but
// Page.javascriptDialogClosed — the browser's own confirmation of
// how a dialog actually closed — had no case. A dialog closed as
// ACCEPTED (page script, race, or any path other than our
// dismiss) was invisible: a confirm/prompt/beforeunload approved
// during extraction can change page state or allow navigation,
// yet the result shaped as plain success. The r325 line claims
// our dismiss call succeeded, not what the browser finally did.
//
// Now: main-session javascriptDialogClosed events are counted
// inline on the reader goroutine (onEventSync, frameNav368
// parity: cheap mutex + counts, wire order, never
// overflow-dropped; async case kept as fallback shape if sync
// wiring is dropped), split by the result boolean only.
// Evidence drains beside withinDoc370 into the result header and
// the extraction-evaluate error, only when a close was observed
// — no dialog closed is innocent and byte-identical.
// Evidence-only: no poison (nothing of ours is blocked, no
// verdict is owed), no new enable (Page.enable already on).
// Child sessions are ignored (sibling parity; r325 already
// records child dialog openings on their own session).
// userInput is never decoded: prompt input is page/user data
// and must never be echoed. Malformed or result-less params
// record nothing: result is decoded via pointer so a missing
// field cannot masquerade as dismissed.
//
// Residuals: dialogs closing before Page.enable or after the
// drain are unseen (all legs, pre-existing); child-session
// closes are not counted; wording claims observation only
// (hint != proof of who accepted); live Chromium proof
// UNVERIFIED (unit/pin proof).

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"
)

// cdpDialogClosed375b counts Page.javascriptDialogClosed
// outcomes for one drivePage call. Zero value ready.
type cdpDialogClosed375b struct {
	mu        sync.Mutex
	accepted  int
	dismissed int
}

// record counts one Page.javascriptDialogClosed event. Returns
// false for child sessions and malformed/result-less params.
func (r *cdpDialogClosed375b) record(sessionID string, params json.RawMessage) bool {
	if sessionID != "" {
		return false
	}
	var p struct {
		Result *bool `json:"result"`
		// userInput deliberately not decoded: never echoed.
	}
	if json.Unmarshal(params, &p) != nil || p.Result == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if *p.Result {
		r.accepted++
	} else {
		r.dismissed++
	}
	return true
}

// drain returns dialog close-outcome evidence, or "" when no
// dialog close was observed (innocent path).
func (r *cdpDialogClosed375b) drain() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var parts []string
	if r.accepted == 1 {
		parts = append(parts, "a dialog closed as accepted (not dismissed by Orion; page state may have changed)")
	} else if r.accepted > 1 {
		parts = append(parts, fmt.Sprintf("%d dialogs closed as accepted (not dismissed by Orion; page state may have changed)", r.accepted))
	}
	if r.dismissed == 1 {
		parts = append(parts, "a dialog closed as dismissed")
	} else if r.dismissed > 1 {
		parts = append(parts, fmt.Sprintf("%d dialogs closed as dismissed", r.dismissed))
	}
	if len(parts) == 0 {
		return ""
	}
	return " DialogClosed: " + strings.Join(parts, "; ") + " during extraction."
}
