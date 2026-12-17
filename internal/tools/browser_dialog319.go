package tools

// r319: JS dialog handling for the Firefox BiDi session.
//
// Before: connectBiDi subscribed only network.beforeRequestSent and
// handleBiDiEvent ignored every other method, so an alert/confirm/
// prompt/beforeunload raised during navigate/click/type blocked
// page JS, hung the in-flight evaluate to the 30s session timeout,
// and produced a generic timeout/unknown verdict with no evidence a
// dialog caused it (inviting blind retries).
//
// Now: browsingContext.userPromptOpened is subscribed alongside the
// network event on intercept actions; the prompt is DISMISSED
// (accept=false: confirm=No, prompt=cancel, beforeunload=stay,
// alert=dismissed) — never auto-accepted, so a page-chosen
// destructive confirm is never approved by policy — and sanitized
// evidence (type + capped message; defaultValue never recorded)
// is appended to the action result. Dismiss failure is recorded,
// not hidden. Residuals: a dialog already open before connect
// fires no event; live Firefox proof is UNVERIFIED.
// (Snapshot/scroll subscribed dialog-only in r326b,
// browser_dialog326b.go.)

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// browserInterceptEvents319 is the single subscribe/unsubscribe
// list for intercept actions, so teardown can never drift from
// setup.
var browserInterceptEvents319 = []string{
	"network.beforeRequestSent",
	"browsingContext.userPromptOpened",
}

type userPromptCall319 func(ctx context.Context, method string, params map[string]any) error

// handleUserPrompt319 dismisses one userPromptOpened event and
// returns its evidence line. Malformed params still dismiss the
// session's own context (a dialog we cannot parse still blocks
// the page); the evidence then says type unknown.
func handleUserPrompt319(ctx context.Context, ownContext string, params json.RawMessage, call userPromptCall319) string {
	var p struct {
		Context string `json:"context"`
		Type    string `json:"type"`
		Message string `json:"message"`
		// defaultValue deliberately not decoded: never echoed.
	}
	_ = json.Unmarshal(params, &p)
	target := p.Context
	if target == "" {
		target = ownContext
	}
	kind := sanitizeSessionField(p.Type, 32)
	if kind == "" {
		kind = "unknown"
	}
	msg := sanitizeSessionField(p.Message, 200)
	callCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	err := call(callCtx, "browsingContext.handleUserPrompt", map[string]any{
		"context": target, "accept": false,
	})
	if err != nil {
		return fmt.Sprintf(" Dialog: %s %q dismiss failed (%s); the dialog may still block the page — snapshot again or dismiss it in the browser window.",
			kind, msg, sanitizeSessionField(err.Error(), 200))
	}
	return fmt.Sprintf(" Dialog: %s %q dismissed (never auto-accepted).", kind, msg)
}

func (c *bidiConn) recordDialog319(evidence string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	// Cap retained lines: a dialog-spamming page must not grow
	// the result unboundedly; overflow is counted, not silent.
	if len(c.dialogs319) >= 5 {
		c.dialogs319[4] = " Dialog: further dialogs dismissed (evidence capped)."
		return
	}
	c.dialogs319 = append(c.dialogs319, evidence)
}

// browserDialogEvidence319 drains recorded dialog evidence from a
// session conn (empty for conns without dialog support).
func browserDialogEvidence319(conn browserSessionConn) string {
	d, ok := conn.(interface{ drainDialogs319() string })
	if !ok {
		return ""
	}
	return d.drainDialogs319()
}

// browserDialogDrainWait332 bounds the r332 drain wait. The
// dialog dismiss / auth cancel RPCs time out at 5s, so 6s
// covers a handler that started before the drain; a handler
// stuck past the bound loses its evidence line (disclosed
// residual) rather than hanging the action result. Var so
// tests can shrink it.
var browserDialogDrainWait332 = 6 * time.Second

func (c *bidiConn) drainDialogs319() string {
	// r332: evidence is recorded only after the dismiss/cancel
	// RPC returns, but dismissing unblocks page JS, so the
	// action result can reach this drain before the handler
	// goroutine records — evidence silently lost (r331 326b
	// snapshot FAIL). Wait bounded for in-flight handlers
	// first. Innocent case (none in flight) is immediate and
	// byte-identical; teardown/closing is NOT begun here.
	if c.client != nil {
		c.client.waitInflightEvents332(browserDialogDrainWait332)
	}
	c.mu.Lock()
	out := strings.Join(c.dialogs319, "")
	c.dialogs319 = nil
	c.mu.Unlock()
	// r328b: continue-verdict failure evidence drains at the
	// same seam (every action result already drains here).
	if c.guard != nil {
		out += c.guard.drainContinueFailed328b()
	}
	return out
}
