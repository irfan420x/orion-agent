package tools

// r359 lane A: interstitial evidence for the Chromium CDP
// extract path.
//
// Before: drivePage enabled Page and handled load/dialog/crash/
// auth/fetch events, but Page.interstitialShown had no case.
// When Chromium shows an interstitial (TLS cert error, Safe
// Browsing, etc.) extraction either evaluated the interstitial
// page and shaped its text as the requested content (final-URL
// check passes, HTTP status may be absent) or failed generic
// with no cause named — inviting the model to quote a cert
// warning as page content or blind-retry.
//
// Now: a main-session Page.interstitialShown is recorded as
// evidence drained into the result header (and the extraction-
// evaluate error), so the text is labelled as possibly the
// interstitial, not the requested content. Shown-then-hidden
// gets weaker honest wording. The interstitial is reported,
// never bypassed: no click-through is ever attempted. The event
// carries no params, so no browser-supplied string is echoed.
// Child-session (popup) interstitials are ignored — they do not
// taint the main extract. Evidence-only: an event dropped under
// handler-overflow flood owes no verdict and no poison (nothing
// is paused), leaving today's behaviour. Residuals: the nav
// errorText early-return may race the event (evidence lost
// there); an interstitial shown after extraction is unseen;
// live Chromium firing is UNVERIFIED (fake-CDP proof only).

import "sync"

// cdpInterstitial359 records interstitial state for one
// drivePage call. Zero value is ready.
type cdpInterstitial359 struct {
	mu      sync.Mutex
	shownF  bool
	hiddenF bool
}

// shown records a main-session interstitialShown. Returns false
// for child sessions and repeat events (first shown wins, never
// blocks the event handler).
func (r *cdpInterstitial359) shown(sessionID string) bool {
	if sessionID != "" {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.shownF {
		return false
	}
	r.shownF = true
	return true
}

// hidden records a main-session interstitialHidden after a
// shown; hidden alone (or from a child) changes nothing.
func (r *cdpInterstitial359) hidden(sessionID string) {
	if sessionID != "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.shownF {
		r.hiddenF = true
	}
}

// drain returns the evidence line, or "" on the innocent path
// (header stays byte-identical).
func (r *cdpInterstitial359) drain() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	switch {
	case r.shownF && r.hiddenF:
		return "(a browser interstitial — e.g. a TLS certificate or Safe Browsing warning — was shown during load and later hidden; verify the text below is the requested content)"
	case r.shownF:
		return "(browser interstitial shown — e.g. a TLS certificate or Safe Browsing warning; the text below may be the interstitial page, not the requested content, and it was not bypassed)"
	default:
		return ""
	}
}
