package tools

// r368 lane A: main-frame re-navigation evidence for the
// Chromium CDP extract path, closing the Page.frameNavigated
// residual (zero handling on main 2382a3bb).
//
// Before: drivePage enabled Page and handled load/dialog/
// crash/auth/fetch/interstitial/log/windowOpen events, but
// Page.frameNavigated had no case. A page navigating the main
// frame again after the initial commit (meta refresh, JS
// location assign/replace, auto-submit form) during load/settle
// changes what extraction reads — possibly a still-loading or
// different document — with zero evidence; the result shaped as
// plain success for the requested URL. The final-URL check
// (r346) re-reads where it landed but cannot say the document
// changed mid-extraction.
//
// Now: main-session, main-frame (no parentId) frameNavigated
// events are counted inline on the reader goroutine
// (onEventSync, interstitialorder366 parity: cheap mutex +
// count, wire order, never overflow-dropped; async case kept
// as fallback shape if sync wiring is dropped). Evidence
// drains beside windowOpen364b into the result header and the
// extraction-evaluate error, only when count >= 2 — the
// initial commit is innocent and byte-identical. Evidence-
// only: no poison (nothing of ours is blocked, no verdict is
// owed), no new enable (Page.enable already on). Child frames
// and child sessions are ignored (an iframe navigating does
// not taint the main extract). Frame url/id/name/origin are
// never decoded or echoed (go-security-audit: URLs may carry
// tokens, ids are not evidence); only our own count is shown.
// Malformed params record nothing: frameNavigated fires for
// every frame, so an unreadable event cannot be attributed to
// the main frame (unlike windowOpen, where the event itself
// is the evidence).
//
// Residuals: a same-document history navigation
// (pushState/hash) fires navigatedWithinDocument, not this
// event — unseen, same-origin, landing301 re-reads the URL;
// a re-navigation after the drain is unseen (all legs,
// pre-existing); whether Chromium fires frameNavigated for
// every meta-refresh/JS redirect shape is live-proof
// territory — wording claims observation only (hint !=
// proof); live Chromium proof UNVERIFIED (unit/pin proof).

import (
	"encoding/json"
	"fmt"
	"sync"
)

// cdpFrameNav368 counts main-frame Page.frameNavigated events
// for one drivePage call. Zero value ready.
type cdpFrameNav368 struct {
	mu    sync.Mutex
	count int
}

// record counts one Page.frameNavigated event. Returns false
// for child sessions, child frames and malformed params.
func (r *cdpFrameNav368) record(sessionID string, params json.RawMessage) bool {
	if sessionID != "" {
		return false
	}
	var p struct {
		Frame *struct {
			ParentID string `json:"parentId"`
			// id/url/name/securityOrigin deliberately not
			// decoded: never echoed.
		} `json:"frame"`
	}
	if json.Unmarshal(params, &p) != nil || p.Frame == nil || p.Frame.ParentID != "" {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.count++
	return true
}

// drain returns re-navigation evidence, or "" when only the
// initial navigation was observed (innocent path).
func (r *cdpFrameNav368) drain() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	switch {
	case r.count < 2:
		return ""
	case r.count == 2:
		return " Navigation: the page navigated the main frame again during extraction (redirect, refresh or script navigation); the text below may be from the later document, not the requested page."
	default:
		return fmt.Sprintf(" Navigation: the page navigated the main frame %d times during extraction (redirects, refreshes or script navigations); the text below may be from the last document, not the requested page.", r.count)
	}
}
