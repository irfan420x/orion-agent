package tools

// r364 lane B: popup-attempt evidence for the Chromium CDP
// extract path, closing the Page.windowOpen residual (zero
// handling on main b2786d06; Lane A r364 evalwire364 is the
// disjoint BiDi evaluate leg).
//
// Before: drivePage enabled Page and handled load/dialog/
// crash/auth/fetch/interstitial/log events, but
// Page.windowOpen had no case. A page script calling
// window.open() during load/settle (popunder/ad/redirect-gate
// pattern) attempted a new window with zero evidence in the
// result: the child target was SSRF-guarded via
// attachedToTarget, but the shaped extract read as plain
// success on the original page, so the model could not tell
// the page tried to send the reader elsewhere — and a popup
// stealing focus/timers can change what rendered. The BiDi
// session twin (popup tab creation) is ctxcreated362b
// (pending); the CDP extract leg had no twin.
//
// Now: a main-session Page.windowOpen is recorded as evidence
// drained beside loadfail/cdplog evidence into the result
// header (and the extraction-evaluate error), labelled as a
// popup attempt that was not followed. Evidence-only: no
// poison (nothing of ours is blocked, no verdict is owed —
// overflow drops it, overflowVerdict unchanged), no new
// enable/subscribe (Page.enable is already on), child-session
// attempts are ignored (interstitial359 parity: a popup
// opening its own popup does not taint the main extract),
// first attempt wins. url/windowName/windowFeatures are
// never decoded or echoed (popup URLs may carry tokens,
// go-security-audit); userGesture only shapes the wording.
// Innocent path (no popup attempt) is byte-identical.
// r367: the drivePage wiring below was dropped by the r365
// redirectorder stale-base promotion (2ed8e0d4) and restored
// verbatim; pin now requires both drain sites + a fakeCDP
// extract-evidence test so the next drop fails loudly.
// Residuals: whether Chromium fires windowOpen for a
// popup-blocker-blocked attempt is live-proof territory —
// wording claims an observed attempt only (hint != proof);
// a popup opened after extraction is unseen; live Chromium
// proof UNVERIFIED (fake-CDP/unit proof only).

import (
	"encoding/json"
	"sync"
)

// cdpWindowOpen364b records the first main-session
// Page.windowOpen for one drivePage call. Zero value ready.
type cdpWindowOpen364b struct {
	mu       sync.Mutex
	evidence string
}

// record shapes one Page.windowOpen event. Returns false for
// child sessions and repeat events (first attempt wins, never
// blocks the event handler). Malformed params still record
// generic evidence: the event itself proves the attempt, only
// the gesture wording is lost.
func (r *cdpWindowOpen364b) record(sessionID string, params json.RawMessage) bool {
	if sessionID != "" {
		return false
	}
	var p struct {
		UserGesture bool `json:"userGesture"`
		// url/windowName/windowFeatures deliberately not
		// decoded: never echoed.
	}
	gesture := json.Unmarshal(params, &p) == nil && p.UserGesture
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.evidence != "" {
		return false
	}
	if gesture {
		r.evidence = " Popup: the page attempted to open a new window during extraction; it was not followed and the text below is from the original page."
	} else {
		r.evidence = " Popup: the page attempted to open a new window during extraction (script-initiated, no user gesture); it was not followed and the text below is from the original page."
	}
	return true
}

// drain returns the evidence line, or "" on the innocent path
// (header stays byte-identical).
func (r *cdpWindowOpen364b) drain() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.evidence
}
