package tools

// r374 lane B: still-loading frame evidence for the Chromium
// CDP extract path, closing the Page.frameStartedLoading /
// Page.frameStoppedLoading residual (zero handling on main
// 356f9230 and on pending tips framedetach373b,
// withindocwire373, netwire372b).
//
// Before: drivePage enabled Page and signalled main load on
// Page.loadEventFired, settled, then extracted. A frame that
// started loading and had not stopped by extraction time —
// an embedded frame still loading after main load, or a
// main-frame re-navigation started during settle — meant the
// extracted text could be incomplete or still changing, yet
// the result shaped as plain success. frameattach372 says
// embedded frames exist and are not included; loadTimedOut
// covers only the main loadEventFired wait. Nothing said
// loading never finished.
//
// Now: main-session frameStartedLoading/frameStoppedLoading
// events are paired inline on the reader goroutine
// (onEventSync, frameattach372 parity: cheap mutex + map,
// wire order, never overflow-dropped; async cases kept as
// the fallback shape if sync wiring is dropped). Evidence
// drains beside frameAttach372 into the result header and
// the extraction-evaluate error, only when at least one
// frame is still loading at drain time — all-stopped / none
// is innocent and byte-identical. Evidence-only: no poison
// (nothing of ours is blocked, no verdict is owed), no new
// enable (Page.enable already on). Child sessions are
// ignored. frameId is held only as an internal map key for
// start/stop pairing (capped, so a frame flood cannot grow
// it without bound) and is never echoed (ids are not
// evidence). Malformed or id-less params record nothing;
// stop-without-start is a no-op; re-start is idempotent.
//
// Residuals: frames started before Page.enable or after the
// drain are unseen (all legs, pre-existing); a frame kept
// loading by long-polling/ads is reported still loading
// (wording claims observation only, hint != proof); live
// Chromium proof UNVERIFIED (unit/pin proof).

import (
	"encoding/json"
	"fmt"
	"sync"
)

// frameLoad374bCap bounds distinct still-loading frames
// tracked; beyond it new starts are not paired (evidence
// already fires from the tracked set).
const frameLoad374bCap = 128

// cdpFrameLoad374b tracks frames that started loading and
// have not stopped, for one drivePage call. Zero value
// ready.
type cdpFrameLoad374b struct {
	mu      sync.Mutex
	loading map[string]bool
}

// frameID374b extracts the pairing id, or "" when the event
// is a child session or params are malformed/id-less.
func frameID374b(sessionID string, params json.RawMessage) string {
	if sessionID != "" {
		return ""
	}
	var p struct {
		FrameID string `json:"frameId"`
	}
	if json.Unmarshal(params, &p) != nil {
		return ""
	}
	return p.FrameID
}

// started records one Page.frameStartedLoading event.
func (r *cdpFrameLoad374b) started(sessionID string, params json.RawMessage) bool {
	id := frameID374b(sessionID, params)
	if id == "" {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.loading == nil {
		r.loading = map[string]bool{}
	}
	if !r.loading[id] && len(r.loading) >= frameLoad374bCap {
		return false
	}
	r.loading[id] = true
	return true
}

// stopped records one Page.frameStoppedLoading event.
// Returns false when the frame was not tracked.
func (r *cdpFrameLoad374b) stopped(sessionID string, params json.RawMessage) bool {
	id := frameID374b(sessionID, params)
	if id == "" {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.loading[id] {
		return false
	}
	delete(r.loading, id)
	return true
}

// drain returns still-loading evidence, or "" when every
// started frame has stopped (innocent path).
func (r *cdpFrameLoad374b) drain() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	switch n := len(r.loading); {
	case n < 1:
		return ""
	case n == 1:
		return " Loading: a frame was still loading when the text was extracted; the page may be incomplete or still changing."
	default:
		return fmt.Sprintf(" Loading: %d frames were still loading when the text was extracted; the page may be incomplete or still changing.", n)
	}
}
