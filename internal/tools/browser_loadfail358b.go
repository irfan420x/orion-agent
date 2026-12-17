package tools

// r358 lane B: CDP main-document load-failure evidence leg,
// closing the Network.loadingFailed residual (zero handling on
// main 3c3b53df; dead-helper sweep clean — browserClickScript is
// a superseded test-seam wrapper, not dropped wiring).
//
// Before: drivePage enabled Network for passive main-document
// HTTP status (r300/r352b) and handled Network.responseReceived,
// but Network.loadingFailed was handled nowhere. Page.navigate's
// errorText covers only failures known at navigate-reply time. A
// main-document network failure after that (connection reset
// mid-load, TLS failure or DNS failure on a redirect hop) fired
// loadingFailed and often no loadEventFired: the wait burned to
// the load timeout and extraction ran on the browser error page,
// its text shaping like a slow page's content with zero evidence
// the document itself failed at the network layer. Same evidence
// class httpstatus352b closed for HTTP status (a 403 shaping
// like a 200); this is the network-failure twin.
//
// Now: the first main-session Document loadingFailed is recorded
// as sanitized evidence and drained beside dialog evidence into
// the result header (and the extraction-error message). The leg
// is evidence-only: no poison (nothing of ours is blocked, no
// verdict is owed — overflow drops it, overflowpoison338
// unchanged), no new subscribe (Network is already enabled; a
// refused Network.enable degrades to no evidence, exactly like
// the status leg), subresource and child-session failures are
// ignored as noise, and a canceled load is worded as canceled,
// never as failure (hint != proof). Innocent path (document
// loads) is byte-identical. Residuals: a failure before
// Network.enable fires no event (pre-existing); whether Chrome
// fires loadingFailed for every error-page navigation is
// live-proof territory — wording claims observation only; live
// Chromium proof UNVERIFIED.

import (
	"encoding/json"
	"sync"
)

// cdpLoadFail358b records the first main-document
// Network.loadingFailed as evidence. First wins: a failed
// document ends the navigation, later Document failures in the
// same extract are knock-on noise, and the bound keeps hostile
// event floods from growing the evidence.
type cdpLoadFail358b struct {
	mu       sync.Mutex
	evidence string
}

// record shapes one Network.loadingFailed event. Main session
// only (loadsession346b parity: a child popup's failed document
// must not be attributed to the extracted page) and Document
// type only. errorText is browser-supplied: sanitized and
// capped like the navigate errorText (naverr342b). Request ids
// and URLs are never echoed (go-security-audit: opaque ids are
// not evidence, URLs may carry secrets). Malformed params are
// ignored — they cannot prove a Document failed.
func (r *cdpLoadFail358b) record(sessionID string, params json.RawMessage) {
	if sessionID != "" {
		return
	}
	var p struct {
		Type      string `json:"type"`
		ErrorText string `json:"errorText"`
		Canceled  bool   `json:"canceled"`
	}
	if json.Unmarshal(params, &p) != nil || p.Type != "Document" {
		return
	}
	detail := ""
	if shaped := sanitizeSessionField(p.ErrorText, 200); shaped != "" {
		detail = " (" + shaped + ")"
	}
	ev := " Load failed: the main document failed to load" + detail +
		"; the text below may be the browser error page, not the site's content."
	if p.Canceled {
		ev = " Load canceled: the main document load was canceled" + detail +
			"; the text below may be incomplete or the browser error page, not the site's content."
	}
	r.mu.Lock()
	if r.evidence == "" {
		r.evidence = ev
	}
	r.mu.Unlock()
}

// drain returns the recorded evidence, or "" on the innocent
// path (byte-identical result).
func (r *cdpLoadFail358b) drain() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.evidence
}
