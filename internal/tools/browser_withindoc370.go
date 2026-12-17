package tools

// r370 lane A: main-frame same-document navigation evidence for
// the Chromium CDP extract path, closing the
// Page.navigatedWithinDocument residual named in
// browser_framenavigated368.go (zero handling on main edff1f8d).
//
// Before: drivePage enabled Page and counted main-frame
// frameNavigated re-navigations (r368), but a same-document
// history navigation (SPA pushState/replaceState, hash change)
// fires navigatedWithinDocument, not frameNavigated, and had no
// case. A page changing route during load/settle changes what
// extraction reads — possibly a later route's document — with
// zero evidence; the result shaped as plain success for the
// requested URL. The final-URL check (r346) re-reads where it
// landed but cannot say the route changed mid-extraction.
//
// Now: main-session events whose frameId equals the
// Page.navigate frameId are counted inline on the reader
// goroutine (onEventSync, framenavigated368 parity: cheap mutex
// + count, wire order, never overflow-dropped; async case kept
// as fallback shape if sync wiring is dropped). Events arriving
// before Page.navigate returns are buffered per frameId (capped
// distinct ids, so a frame-spamming page cannot grow the map)
// and only the main frame's are adopted by setMainFrame — an
// iframe's pushState never counts, and there is no race hole
// between handler registration and navigate returning. Evidence
// drains beside frameNav368 into the result header and the
// extraction-evaluate error, from count >= 1 (the initial
// commit fires frameNavigated, not this event; innocent path
// byte-identical). Evidence-only: no poison (nothing of ours is
// blocked, no verdict is owed), no new enable (Page.enable
// already on). Frame url/navigationType are never decoded and
// the frameId is used only for internal attribution, never
// echoed (go-security-audit: URLs may carry tokens, ids are not
// evidence); only our own count is shown. Malformed params and
// missing frameId record nothing: the event cannot be
// attributed to the main frame (framenavigated368 parity).
//
// Residuals: a same-document navigation after the drain is
// unseen (all legs, pre-existing); buffered events for more
// than the distinct-id cap before navigate returns are dropped
// (bounded-memory tradeoff, main frame normally first); whether
// Chromium fires navigatedWithinDocument for every pushState/
// hash shape is live-proof territory — wording claims
// observation only (hint != proof); live Chromium proof
// UNVERIFIED (unit/pin proof).

import (
	"encoding/json"
	"fmt"
	"sync"
)

// withinDoc370PendingCap bounds distinct frameIds buffered
// before Page.navigate returns the main frameId.
const withinDoc370PendingCap = 16

// cdpWithinDoc370 counts main-frame Page.navigatedWithinDocument
// events for one drivePage call. Zero value ready.
type cdpWithinDoc370 struct {
	mu      sync.Mutex
	mainID  string
	count   int
	pending map[string]int
}

// setMainFrame adopts buffered events for the main frameId
// returned by Page.navigate. Empty id adopts nothing.
func (r *cdpWithinDoc370) setMainFrame(frameID string) {
	if frameID == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.mainID = frameID
	r.count += r.pending[frameID]
	r.pending = nil
}

// record counts one Page.navigatedWithinDocument event, or
// buffers it until setMainFrame attributes it. Returns false
// for child sessions, other frames and malformed params.
func (r *cdpWithinDoc370) record(sessionID string, params json.RawMessage) bool {
	if sessionID != "" {
		return false
	}
	var p struct {
		FrameID string `json:"frameId"`
		// url/navigationType deliberately not decoded:
		// never echoed.
	}
	if json.Unmarshal(params, &p) != nil || p.FrameID == "" {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.mainID != "" {
		if p.FrameID != r.mainID {
			return false
		}
		if r.count < 1000000 {
			r.count++
		}
		return true
	}
	if r.pending == nil {
		r.pending = map[string]int{}
	}
	if _, ok := r.pending[p.FrameID]; !ok && len(r.pending) >= withinDoc370PendingCap {
		return false
	}
	if r.pending[p.FrameID] < 1000000 {
		r.pending[p.FrameID]++
	}
	return true
}

// drain returns same-document navigation evidence, or "" when
// none was observed on the main frame (innocent path).
func (r *cdpWithinDoc370) drain() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	switch {
	case r.count < 1:
		return ""
	case r.count == 1:
		return " Navigation: the page changed route within the same document during extraction (history or hash navigation); the text below may be from the later route, not the requested page."
	default:
		return fmt.Sprintf(" Navigation: the page changed route within the same document %d times during extraction (history or hash navigations); the text below may be from the last route, not the requested page.", r.count)
	}
}
