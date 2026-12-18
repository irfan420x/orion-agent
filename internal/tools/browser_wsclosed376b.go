package tools

// r376 lane B: abnormally-closed-WebSocket evidence for the
// Chromium CDP extract path, closing the
// Network.webSocketClosed residual (zero handling on main
// ae03fb81).
//
// Before: drivePage best-effort Network.enable was already on,
// so the close event fired on the main session, but nothing
// handled it. websocket365b (pending) evidences only socket
// creation, wsframeerr371b (pending) only frame errors, and
// wshandshakeresp375 only a refused upgrade. A page whose live
// WebSocket dies abnormally mid-extract (1006 abnormal closure,
// 1011 server error, 1008 policy, 1012/1013 restart/try-again
// — live backend dropped, auth expired, bot wall kicked the
// socket) never gets its live updates: extracted content may
// be stale, fallback or empty, yet the result shaped as plain
// success with zero evidence the live leg died.
//
// Now: a main-session abnormal close is recorded as evidence
// drained beside wsHandshakeResp375 into the result header
// (and the extraction-evaluate error). Evidence-only: no
// poison (nothing of ours is blocked, no verdict is owed —
// overflow drops it, overflowVerdict unchanged), no new enable
// (Network.enable is already on), child-session closes are
// ignored (wshandshakeresp375 parity), first abnormal close
// wins. Only code (a bare int) is decoded; reason/requestId/
// timestamp are never decoded or echoed (reason is
// server-controlled text, go-security-audit). Normal 1000/1001
// is innocent and byte-identical; malformed/missing/
// out-of-range code records nothing (hint != proof). Async
// case only, not onEventSync: no ordering need, exactly-one
// assignment preserved.
// Residuals: live Chromium firing UNVERIFIED (unit/pin proof
// only); a close after extraction is unseen; BiDi session leg
// is a separate residual.

import (
	"encoding/json"
	"fmt"
	"sync"
)

// cdpWSClosed376b records the first main-session abnormal
// WebSocket close for one drivePage call. Zero value ready.
type cdpWSClosed376b struct {
	mu       sync.Mutex
	evidence string
}

// record shapes one webSocketClosed event. Returns false for
// child sessions, normal 1000/1001 closes, malformed or
// out-of-range codes, and repeat abnormal closes (first wins,
// never blocks the event handler).
func (r *cdpWSClosed376b) record(sessionID string, params json.RawMessage) bool {
	if sessionID != "" {
		return false
	}
	var p struct {
		Code int `json:"code"`
		// reason/requestId/timestamp deliberately not decoded:
		// never echoed.
	}
	if json.Unmarshal(params, &p) != nil {
		return false
	}
	code := p.Code
	if code == 1000 || code == 1001 || code < 1000 || code > 4999 {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.evidence != "" {
		return false
	}
	r.evidence = fmt.Sprintf(" WebSocket: the page's live connection closed abnormally (code %d); live-updated content may be missing or stale in the text below.", code)
	return true
}

// drain returns the evidence line, or "" on the innocent path
// (header stays byte-identical).
func (r *cdpWSClosed376b) drain() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.evidence
}
