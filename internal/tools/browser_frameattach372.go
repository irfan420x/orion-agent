package tools

// r372 lane A: embedded-frame attach evidence for the
// Chromium CDP extract path, closing the Page.frameAttached
// residual (zero handling on main a8b3090d).
//
// Before: drivePage enabled Page and handled load/dialog/
// crash/auth/fetch/interstitial/log/windowOpen/frameNavigated/
// navigatedWithinDocument events, but Page.frameAttached had
// no case. Extraction reads the main document only, so a page
// attaching embedded frames during load/settle (login/payment
// embeds, third-party widgets, phishing iframes) shaped as
// plain success with zero evidence that embedded frame
// content exists and was not extracted.
//
// Now: main-session frameAttached events carrying a
// parentFrameId (embedded frame; a main-frame attach has no
// parent and stays innocent) are counted inline on the reader
// goroutine (onEventSync, framenavigated368 parity: cheap
// mutex + count, wire order, never overflow-dropped; async
// case kept as fallback shape if sync wiring is dropped).
// Evidence drains beside frameNav368/withinDoc370 into the
// result header and the extraction-evaluate error, only when
// count >= 1 — no embedded frames is innocent and
// byte-identical. Evidence-only: no poison (nothing of ours
// is blocked, no verdict is owed), no new enable (Page.enable
// already on). Child sessions are ignored. frameId is never
// decoded; parentFrameId is decoded only as presence, its
// value never echoed (ids are not evidence). Malformed
// params record nothing: an unreadable event cannot be
// attributed to an embedded frame.
//
// Residuals: frames attached before Page.enable or after the
// drain are unseen (all legs, pre-existing); same-origin
// iframe text the extractor happens to inline is still
// reported as not extracted (wording claims observation
// only, hint != proof); live Chromium proof UNVERIFIED
// (unit/pin proof).

import (
	"encoding/json"
	"fmt"
	"sync"
)

// cdpFrameAttach372 counts embedded Page.frameAttached
// events for one drivePage call. Zero value ready.
type cdpFrameAttach372 struct {
	mu    sync.Mutex
	count int
}

// record counts one Page.frameAttached event. Returns false
// for child sessions, main-frame attaches and malformed
// params.
func (r *cdpFrameAttach372) record(sessionID string, params json.RawMessage) bool {
	if sessionID != "" {
		return false
	}
	var p struct {
		ParentFrameID string `json:"parentFrameId"`
		// frameId deliberately not decoded: never echoed.
	}
	if json.Unmarshal(params, &p) != nil || p.ParentFrameID == "" {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.count++
	return true
}

// drain returns embedded-frame evidence, or "" when no
// embedded frame was observed (innocent path).
func (r *cdpFrameAttach372) drain() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	switch {
	case r.count < 1:
		return ""
	case r.count == 1:
		return " Frames: the page attached an embedded frame during extraction; embedded frame content is not included in the text below."
	default:
		return fmt.Sprintf(" Frames: the page attached %d embedded frames during extraction; embedded frame content is not included in the text below.", r.count)
	}
}
