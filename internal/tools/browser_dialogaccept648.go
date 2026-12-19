package tools

// r648 lane A: owner-armed one-shot JS confirm accept (Atlas
// benchmark 4df03ca7 gap #2 — Spotify-cancel class).
//
// Before: every native dialog was dismissed accept=false with
// no accept path (BiDi handleUserPrompt319, overflow
// overflowVerdict326b, CDP handleCDPDialog325), so a
// confirm()-gated cancel could never complete: click Cancel ->
// confirm dismissed (=No) -> still subscribed, retry identical.
//
// Now: action=accept_dialog (expect_origin + text = the dialog
// message from the dismissed-dialog evidence line) is its own
// approval-card call — the card names the origin and the exact
// dialog text — and arms ONE accept bound to (chat, origin,
// text, 2-minute expiry) on the shared tool instance. The next
// click / chained-navigate click on that origin in that chat
// consumes the arm into its session conn; the BiDi handler
// accepts only the first dialog iff type==confirm AND the
// sanitized message contains the armed text. Alert, prompt,
// beforeunload, mismatch and every later dialog dismiss exactly
// as r319; a mismatched confirm spends the arm (fail closed,
// no fishing); non-confirm dialogs do not spend it. No arm =
// byte-identical r319 dismiss path.
//
// Grant interplay (r647): accept_dialog is not click/type/
// chained-navigate, so the same-origin grant can neither cover
// nor be created by it, in either promotion order — the dialog
// accept is always separately card-approved with its text
// shown, never silently accepted under a grant.
//
// Residuals, named: CDP extract and handler-overflow paths stay
// dismiss-only (fail closed; an overflowed armed confirm
// dismisses and the flow retries); the arm is consumed when the
// click action connects, so a tab-moved refusal spends it;
// dialog text is matched as a sanitized substring, so the model
// should copy the evidence text whole. The arm core is pure
// (no OS/browser wiring) — Windows-ready; only the BiDi handler
// seam is platform wiring.

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/irfan/orion/internal/browserargs"
)

const dialogAccept648TTL = 2 * time.Minute

// dialogAcceptArm648 is one owner-approved confirm accept.
type dialogAcceptArm648 struct {
	chatID  int64
	origin  string
	text    string
	expires time.Time
	mu      sync.Mutex
	spent   bool
}

func newDialogAcceptArm648(chatID int64, origin, text string, now time.Time) *dialogAcceptArm648 {
	return &dialogAcceptArm648{chatID: chatID, origin: origin, text: text,
		expires: now.Add(dialogAccept648TTL)}
}

// decide648 reports whether this dialog may be accepted. Only
// a confirm can spend the arm, and the first confirm spends it
// whether it matches or not.
func (a *dialogAcceptArm648) decide648(kind, msg string, now time.Time) bool {
	if a == nil || kind != "confirm" {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.spent {
		return false
	}
	a.spent = true
	if now.After(a.expires) {
		return false
	}
	return a.text != "" && strings.Contains(msg, a.text)
}

// armDialogAccept648 installs (replacing) the pending arm.
func (t *browserTool) armDialogAccept648(chatID int64, origin, text string, now time.Time) {
	t.dialogAccept648Mu.Lock()
	defer t.dialogAccept648Mu.Unlock()
	t.dialogAccept648 = newDialogAcceptArm648(chatID, origin, text, now)
}

// consumeDialogAccept648 hands the arm to a click action bound
// to the same chat+origin; wrong binding leaves it pending,
// expiry clears it.
func (t *browserTool) consumeDialogAccept648(chatID int64, origin string, now time.Time) *dialogAcceptArm648 {
	t.dialogAccept648Mu.Lock()
	defer t.dialogAccept648Mu.Unlock()
	arm := t.dialogAccept648
	if arm == nil {
		return nil
	}
	if now.After(arm.expires) {
		t.dialogAccept648 = nil
		return nil
	}
	if arm.chatID != chatID || arm.origin != origin {
		return nil
	}
	t.dialogAccept648 = nil
	return arm
}

// dialogAcceptOrigin648 is the origin a click-bearing action
// binds to ("" for actions that cannot trigger the armed
// confirm: snapshot/type/scroll/plain navigate never consume).
func dialogAcceptOrigin648(a browserargs.Args) string {
	switch {
	case a.Action == "click" || a.Action == "chain":
		return a.ExpectOrigin
	case a.NavigateChain379b():
		if _, _, ok := a.ChainClick379b(); ok {
			if origin, err := browserargs.OriginOf(strings.TrimSpace(a.URL)); err == nil {
				return origin
			}
		}
	}
	return ""
}

// handleUserPrompt648 is handleUserPrompt319 plus the armed
// accept: identical dismiss path unless decide648 approves.
func handleUserPrompt648(ctx context.Context, ownContext string, params json.RawMessage, call userPromptCall319, arm *dialogAcceptArm648, now time.Time) string {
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
	accept := arm.decide648(kind, msg, now)
	callCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	err := call(callCtx, "browsingContext.handleUserPrompt", map[string]any{
		"context": target, "accept": accept,
	})
	if err != nil {
		verb := "dismiss"
		if accept {
			verb = "accept"
		}
		return fmt.Sprintf(" Dialog: %s %q %s failed (%s); the dialog may still block the page — snapshot again or dismiss it in the browser window.",
			kind, msg, verb, sanitizeSessionField(err.Error(), 200))
	}
	if accept {
		return fmt.Sprintf(" Dialog: %s %q accepted (owner-approved accept_dialog, one-shot).", kind, msg)
	}
	if arm != nil && kind == "confirm" {
		return fmt.Sprintf(" Dialog: %s %q dismissed (armed accept did not match or was spent; never auto-accepted).", kind, msg)
	}
	return fmt.Sprintf(" Dialog: %s %q dismissed (never auto-accepted).", kind, msg)
}
