package tools

// r360 lane A: CDP page-log evidence leg, closing the
// Log.entryAdded residual (zero handling on main 1402d514;
// deferred candidate named by logentry358/except359b).
//
// Before: drivePage enabled Page/Inspector/Network/Fetch but
// never Log.enable, so a console.error or browser log error
// (network/security/rendering source) during CDP extract —
// often exactly why a page renders blank/broken — produced
// zero evidence. except359b (pending) covers uncaught
// exceptions only; logentry358 is the BiDi twin.
//
// This slice also restores the logentry358 browser_session.go
// wiring dropped by its promotion to main 1402d514 (Atlas
// build-broken3: logEntries358 undefined, subscribe/handler
// production zero-caller). Restored verbatim, hunk-level.
//
// Now: Log.enable best-effort beside Network.enable (passive
// evidence; refusal degrades to no evidence, never a failed
// extract — the Fetch guard stays the fail-closed leg),
// main-session error-level entries recorded under a 3-slot
// budget (2 lines + 1 capped notice, logentry358 parity) and
// drained beside dialog/loadfail evidence into the result
// header and the extraction-error message. Evidence-only: no
// poison (nothing of ours is blocked, no verdict is owed —
// overflow drops it, overflowpoison338 unchanged). Child-
// session and non-error entries are ignored (noise/token
// burn). Innocent path (no log error) is byte-identical apart
// from one enable call. Residuals: an uncaught exception may
// also surface here beside except359b (distinct wording,
// capped — duplicate possible, never unbounded); entries
// before Log.enable or after the drain are unseen (all legs,
// pre-existing); a secret the page itself logs is echoed
// capped/sanitized, same class as dialog/evaluate text;
// live Chromium proof UNVERIFIED — wording claims observation
// only (hint != proof).

import (
	"encoding/json"
	"strings"
	"sync"
)

// cdpLog360 records main-session Log.entryAdded error evidence
// under a 3-slot budget so a console.error flood cannot flood
// the result or the token budget.
type cdpLog360 struct {
	mu    sync.Mutex
	lines []string
}

// record shapes one Log.entryAdded event. Main session only
// (loadsession346b parity), level=error only (logentry358
// parity). Source and text are browser-supplied: sanitized and
// capped like every sibling browser string. URL, stackTrace,
// args, networkRequestId and line number are never echoed
// (go-security-audit: URLs may carry secrets, ids and stacks
// are not evidence). Malformed params yield generic evidence,
// never a poison — no verdict is owed on this leg.
func (r *cdpLog360) record(sessionID string, params json.RawMessage) {
	if sessionID != "" {
		return
	}
	var p struct {
		Entry struct {
			Source string `json:"source"`
			Level  string `json:"level"`
			Text   string `json:"text"`
			// url/stackTrace/args/ids deliberately not decoded.
		} `json:"entry"`
	}
	ev := ""
	if json.Unmarshal(params, &p) != nil {
		ev = " Page log error: a page log error was reported during extraction but its details were unreadable; if the page looks blank/broken, this may explain it."
	} else {
		if p.Entry.Level != "error" {
			return
		}
		source := sanitizeSessionField(p.Entry.Source, 32)
		if source == "" {
			source = "console"
		}
		text := sanitizeSessionField(p.Entry.Text, 200)
		if text == "" {
			ev = " Page log error: " + source + " error with no message during extraction; if the page looks blank/broken, this may explain it."
		} else {
			ev = " Page log error: " + source + " " + text + " during extraction; if the page looks blank/broken, this may explain it."
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.lines) >= 3 {
		return
	}
	if len(r.lines) == 2 {
		ev = " Page log error: further page log errors not shown (evidence capped); the first errors above are the evidence."
	}
	r.lines = append(r.lines, ev)
}

// drain returns the recorded evidence, or "" on the innocent
// path (byte-identical result).
func (r *cdpLog360) drain() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return strings.Join(r.lines, "")
}
