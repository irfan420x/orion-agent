package tools

// r329 lane B: renderer-crash handling for the Chromium CDP
// extract path.
//
// Before: drivePage enabled Page/Fetch/Target but never Inspector,
// and its event switch had no Inspector.targetCrashed case. A
// renderer crash during load (OOM/heavy page) meant
// Page.loadEventFired never fired: the full 20s browserNavTimeout
// burned, extraction evaluate then failed generic, and no evidence
// said a crash caused it — inviting a blind retry into the same
// crashing page. Crash during settle/evaluate was the same generic
// error.
//
// Now: Inspector.enable (fail-closed beside Page.enable), and a
// main-session Inspector.targetCrashed signals a buffered channel
// the load/settle waits select on, failing fast with sanitized
// capped status/errorCode evidence. Evaluate errors append the
// crash evidence when signalled. A crash after successful extract
// does not discard proven content. Residuals: child-target
// (popup/worker) crashes are ignored — they do not kill main
// extraction and signalling on them would fail innocent extracts;
// a crash event dropped under handler-overflow flood leaves
// today's timeout behaviour (evidence-only event, no verdict
// owed, nothing paused); live Chromium crash proof is named in
// the r329b status note.

import (
	"encoding/json"
	"fmt"
	"sync"
)

// cdpCrash329b is a first-wins crash signal for one drivePage
// call. Zero value must be init()ed before the event handler can
// fire.
type cdpCrash329b struct {
	mu sync.Mutex
	ch chan string
	ev string
}

func (c *cdpCrash329b) init() {
	c.ch = make(chan string, 1)
}

// signal records a main-session targetCrashed event. Returns
// false for child-session events (ignored by design) and for
// second crashes (first evidence wins, never blocks the event
// handler). Malformed params still signal: the event itself
// proves the renderer died, only the detail is unknown.
func (c *cdpCrash329b) signal(sessionID string, params json.RawMessage) bool {
	if sessionID != "" {
		return false
	}
	var p struct {
		Status    string `json:"status"`
		ErrorCode int    `json:"errorCode"`
	}
	_ = json.Unmarshal(params, &p)
	status := sanitizeSessionField(p.Status, 32)
	ev := "renderer crashed"
	if status != "" {
		ev = fmt.Sprintf("renderer crashed (status %s, errorCode %d)", status, p.ErrorCode)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ev != "" {
		return false
	}
	c.ev = ev
	select {
	case c.ch <- ev:
	default:
	}
	return true
}

// evidence returns the recorded crash evidence, if any.
func (c *cdpCrash329b) evidence() (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ev, c.ev != ""
}
