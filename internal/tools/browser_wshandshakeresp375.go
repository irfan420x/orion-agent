package tools

// r375 lane A: refused-WebSocket-upgrade evidence for the
// Chromium CDP extract path, closing the
// Network.webSocketHandshakeResponseReceived residual (zero
// handling on main 7b306902).
//
// Before: drivePage best-effort Network.enable was already on,
// so the handshake-response event fired on the main session,
// but nothing handled it. websocket365b (pending) evidences
// only socket creation and wsframeerr371b (pending) only frame
// errors after a socket exists. A page whose WebSocket upgrade
// is refused (HTTP 401/403/500 instead of 101 Switching
// Protocols — auth wall, bot wall, dead live backend) never
// gets its live channel: extracted content may be stale,
// fallback or empty, yet the result shaped as plain success
// with zero evidence the live leg was refused.
//
// Now: a main-session handshake response with a non-101 status
// is recorded as evidence drained beside windowOpen364b into
// the result header (and the extraction-evaluate error).
// Evidence-only: no poison (nothing of ours is blocked, no
// verdict is owed — overflow drops it, overflowVerdict
// unchanged), no new enable (Network.enable is already on),
// child-session refusals are ignored (windowOpen364b parity),
// first refusal wins. Only response.status (a bare int) is
// decoded; requestId/headers/headersText/statusText are never
// decoded or echoed (headers may carry cookies/tokens,
// go-security-audit). 101 is innocent and byte-identical;
// malformed/missing/out-of-range status records nothing
// (hint != proof). Async case only, not onEventSync: no
// ordering need, exactly-one assignment preserved.
// Residuals: live Chromium firing UNVERIFIED (unit/pin proof
// only); a refusal after extraction is unseen; BiDi session
// leg is a separate residual.

import (
	"encoding/json"
	"fmt"
	"sync"
)

// cdpWSHandshakeResp375 records the first main-session
// refused WebSocket upgrade for one drivePage call. Zero
// value ready.
type cdpWSHandshakeResp375 struct {
	mu       sync.Mutex
	evidence string
}

// record shapes one webSocketHandshakeResponseReceived event.
// Returns false for child sessions, 101 success, malformed or
// out-of-range status, and repeat refusals (first wins, never
// blocks the event handler).
func (r *cdpWSHandshakeResp375) record(sessionID string, params json.RawMessage) bool {
	if sessionID != "" {
		return false
	}
	var p struct {
		Response struct {
			Status int `json:"status"`
			// headers/headersText/statusText deliberately
			// not decoded: never echoed.
		} `json:"response"`
		// requestId/timestamp deliberately not decoded.
	}
	if json.Unmarshal(params, &p) != nil {
		return false
	}
	status := p.Response.Status
	if status == 101 || status < 100 || status > 599 {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.evidence != "" {
		return false
	}
	r.evidence = fmt.Sprintf(" WebSocket: the page's live connection upgrade was refused (HTTP %d, not 101); live-updated content may be missing or stale in the text below.", status)
	return true
}

// drain returns the evidence line, or "" on the innocent path
// (header stays byte-identical).
func (r *cdpWSHandshakeResp375) drain() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.evidence
}
