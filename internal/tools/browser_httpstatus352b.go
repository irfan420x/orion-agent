package tools

// r352 lane B browser-httpstatus352b: restore of the dropped
// httpstatus300 leg (f777aba4, holdrebase303, union306b
// gate-ready 0edf600e, never promoted — verified absent from
// main aa631c4a). Passive main-document HTTP status capture for
// the headless extract leg. Page.navigate's errorText covers
// network failure only, so an HTTP 401/403/429/5xx
// bot-wall/auth/rate-limit page used to shape exactly like a
// 200 and stop the auto ladder at "headless extract worked" —
// defeating the fallback the ladder exists for.
// Network.responseReceived is observation only: nothing is
// paused, continued or failed here, and the Fetch SSRF
// interception is untouched. Overflow drops the event with no
// verdict owed (nothing of ours is blocked).
//
// Adaptations vs f777aba4: (1) awaitStatus300 race fix named in
// the union306b status note — it returned the first non-zero
// status, so a redirect 301 whose final-hop handler lagged beat
// the final 403/200; it now keeps polling while the recorded
// status is a 3xx hop. (2) drivePage records main-session
// events only (sessionID == "", like loadsession346b), so a
// child popup Document can never pollute the status.

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"time"
)

// mainDocStatus300 records the last Document response status
// per frame. Redirect chains emit one Document response per
// hop, so last-per-frame is the final status; subframe
// Documents land under their own frameId and never overwrite
// the main frame's.
type mainDocStatus300 struct {
	mu      sync.Mutex
	byFrame map[string]int
}

func (s *mainDocStatus300) record(params json.RawMessage) {
	var p struct {
		FrameID  string `json:"frameId"`
		Type     string `json:"type"`
		Response struct {
			Status int `json:"status"`
		} `json:"response"`
	}
	if json.Unmarshal(params, &p) != nil || p.Type != "Document" ||
		p.FrameID == "" || p.Response.Status < 100 || p.Response.Status > 599 {
		return
	}
	s.mu.Lock()
	if s.byFrame == nil {
		s.byFrame = map[string]int{}
	}
	s.byFrame[p.FrameID] = p.Response.Status
	s.mu.Unlock()
}

// status returns the recorded status for frameID (the
// Page.navigate reply frame). Unknown frame with exactly one
// frame seen falls back to that one; anything ambiguous is 0
// (unknown — printed as nothing, never guessed).
func (s *mainDocStatus300) status(frameID string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if st, ok := s.byFrame[frameID]; ok {
		return st
	}
	if frameID == "" && len(s.byFrame) == 1 {
		for _, st := range s.byFrame {
			return st
		}
	}
	return 0
}

// awaitStatus300 closes the late-final-hop race: since r365
// the record runs inline on the reader in wire order, but a
// final-hop responseReceived can still arrive after load and
// evaluate. For
// http/https navigations, poll briefly (bounded, ctx-aware)
// while no status is recorded yet OR the recorded status is a
// 3xx redirect hop whose final-hop handler may still lag
// (r352b: returning the hop missed redirect-to-403 auto
// fallthrough); data:/about: have no Document response and
// never wait. A genuine final 3xx returns after the bound.
func (s *mainDocStatus300) awaitStatus300(ctx context.Context, frameID, rawURL string) int {
	lower := strings.ToLower(rawURL)
	if !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://") {
		return s.status(frameID)
	}
	deadline := time.Now().Add(200 * time.Millisecond)
	for {
		st := s.status(frameID)
		if st != 0 && (st < 300 || st >= 400) {
			return st
		}
		if !time.Now().Before(deadline) {
			return st
		}
		select {
		case <-ctx.Done():
			return s.status(frameID)
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// headlessStatusFallsThrough300 reports whether a headless
// extract HTTP status means the auto ladder should keep going:
// 401/403 (auth/bot wall — the logged-in session or a real
// window may pass), 429 (rate limited headless), 5xx (server
// error page, not content). 404/410 and 2xx/3xx are terminal:
// the page is gone or served, another mode reads the same.
func headlessStatusFallsThrough300(status int) bool {
	return status == 401 || status == 403 || status == 429 || status >= 500
}
