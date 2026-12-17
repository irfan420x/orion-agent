package tools

// r325 lane A: JS dialog handling for the Chromium CDP extract path.
//
// Before: drivePage enabled the Page domain but its event handler
// switched only Page.loadEventFired / Fetch.requestPaused /
// Target.attachedToTarget, so an alert/confirm/prompt/beforeunload
// raised during load or settle blocked page JS with nobody sending
// Page.handleJavaScriptDialog. The load wait burned the full 20s
// browserNavTimeout, extraction evaluate then hung to the tool ctx
// deadline, and the generic error carried no evidence a dialog
// caused it — inviting a blind retry into the same dialog. r319
// closed this for the Firefox BiDi session; the headless Chromium
// extract leg (first leg of browser auto) stayed open.
//
// Now: Page.javascriptDialogOpening is DISMISSED on the event's own
// session (accept=false: confirm=No, prompt=cancel with no
// promptText, beforeunload=stay, alert=dismissed) — never
// auto-accepted, so a page-chosen destructive confirm is never
// approved by policy — and sanitized evidence (type + capped
// message; defaultPrompt never decoded) is appended to the shaped
// result. Dismiss failure is recorded, not hidden. A dialog event
// arriving while handler capacity is exhausted gets a fire-and-
// forget dismiss via overflowVerdict instead of being dropped with
// the page still blocked. Child page/iframe targets get Page.enable
// in handleAttachedTarget so popup dialogs fire on their session.
// Residuals: a dialog already open before Page.enable fires no
// event; live Chromium proof is named in the r325 status note.

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"
)

type cdpDialogCall325 func(ctx context.Context, sessionID, method string, params map[string]any) error

// handleCDPDialog325 dismisses one Page.javascriptDialogOpening
// event and returns its evidence line. Malformed params still
// dismiss (a dialog we cannot parse still blocks the page); the
// evidence then says type unknown.
func handleCDPDialog325(ctx context.Context, sessionID string, params json.RawMessage, call cdpDialogCall325) string {
	var p struct {
		Type    string `json:"type"`
		Message string `json:"message"`
		// defaultPrompt deliberately not decoded: never echoed.
	}
	_ = json.Unmarshal(params, &p)
	kind := sanitizeSessionField(p.Type, 32)
	if kind == "" {
		kind = "unknown"
	}
	msg := sanitizeSessionField(p.Message, 200)
	callCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	err := call(callCtx, sessionID, "Page.handleJavaScriptDialog", map[string]any{
		"accept": false,
	})
	if err != nil {
		return fmt.Sprintf(" Dialog: %s %q dismiss failed (%s); the dialog may still block the page.",
			kind, msg, sanitizeSessionField(err.Error(), 200))
	}
	return fmt.Sprintf(" Dialog: %s %q dismissed (never auto-accepted).", kind, msg)
}

// cdpDialogRecorder325 caps retained evidence lines: a
// dialog-spamming page must not grow the result unboundedly;
// overflow is counted, not silent (same shape as r319).
type cdpDialogRecorder325 struct {
	mu    sync.Mutex
	lines []string
}

func (r *cdpDialogRecorder325) record(evidence string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.lines) >= 5 {
		r.lines[4] = " Dialog: further dialogs dismissed (evidence capped)."
		return
	}
	r.lines = append(r.lines, evidence)
}

func (r *cdpDialogRecorder325) drain() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := strings.Join(r.lines, "")
	r.lines = nil
	return out
}
