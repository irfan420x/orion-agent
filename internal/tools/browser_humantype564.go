package tools

// r564 humantype564: paced trusted type (Atlas r562 verdict
// fa86a616 pacing/human timing ON, claim d2ff7298).
//
// Root cause: trusted TYPE was still the DOM setter
// (browser_trusted312.go residual) — browserTypeScriptBound297
// set the whole value instantly via the native prototype
// setter plus synthetic input/change events (isTrusted=false,
// no keydown/keyup, no per-character input, zero typing
// cadence) on the owner's real logged-in Firefox profile,
// while the click leg is paced trusted input since
// humanpace563.
//
// Shape: probe-then-act mirroring click312. The type script
// in probe mode runs the full guard stack unchanged (origin,
// find306, passwordGuard, stale297, editable/disabled/
// readonly/type refusals, scroll, gate306, waitStable308,
// re-validate, re-gate), then focus+select-all and returns
// eligibility instead of setting the value. Go dispatches
// ONE BiDi input.performActions key sequence — per character
// keyDown, jittered hold, keyUp, jittered inter-key pause —
// browser-trusted events at human cadence. A readback
// evaluate (same guard stack, readback309 verdict only, the
// value never echoed) verifies what landed.
//
// Bounds: pre-dispatch legacy DOM fallback with full
// re-validation (exactly one fill) when the conn has no
// trusted-typer seam, the value is empty / over 80 chars /
// non-printable-ASCII (Bengali script, newline, tab keep the
// legacy setter unchanged), or the probe finds the element
// ineligible (select, non-text input types, focus/select
// failure). After dispatch there is NO fallback and NO
// retry: any performActions error is terminal-unknown
// (partial text may have landed), same vocabulary as
// click312/landing301.
//
// Scope guards (Atlas verdict): owner session only, behind
// the existing probe/guard stack. No bulk/abuse mode, no
// captcha handling, no credential surface (passwordGuard
// refusals unchanged), no typo-delete theatre.
//
// Residuals: probe->dispatch is a focus/mutation window
// (mitigated by immediate dispatch + activeElement check in
// the probe, not eliminated); shifted characters rely on
// the browser mapping the key value; ASCII bound means
// non-ASCII queries still use the instant setter.

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"

	"github.com/irfan/orion/internal/accessmode"
)

// browserTrustedTyper564 is the optional conn seam for
// trusted key input (trusted312 optional-interface precedent).
type browserTrustedTyper564 interface {
	performKeyType564(ctx context.Context, value string) error
}

// browserTypeResult564 is the type/probe/readback page reply.
type browserTypeResult564 struct {
	OK       bool   `json:"ok"`
	Error    string `json:"error"`
	Tag      string `json:"tag"`
	Selector string `json:"selector"`
	Verified *bool  `json:"verified"`
	Held     int    `json:"held"`
	Expected int    `json:"expected"`
	Probe    bool   `json:"trustedProbe564"`
}

// Type-script final-act modes (browserTypeAct564).
const (
	typeActLegacy564 = iota
	typeActProbe564
	typeActReadback564
)

// humanTypeEligible564 bounds the trusted key leg: 1-80
// printable ASCII chars (space through tilde). Anything else
// keeps the legacy DOM setter, decided before any probe.
func humanTypeEligible564(value string) bool {
	if len(value) == 0 || len(value) > 80 {
		return false
	}
	for i := 0; i < len(value); i++ {
		if value[i] < 0x20 || value[i] > 0x7e {
			return false
		}
	}
	return true
}

// nextHumanKeyPause564 draws one jittered inter-key pause:
// 45-130ms, 90-190ms after a space (word boundary).
func nextHumanKeyPause564(afterSpace bool) int {
	if afterSpace {
		return 90 + rand.IntN(101)
	}
	return 45 + rand.IntN(86)
}

// nextHumanKeyHold564 draws one jittered key hold: 30-70ms
// between keyDown and keyUp.
func nextHumanKeyHold564() int {
	return 30 + rand.IntN(41)
}

// humanKeyActions564 builds the paced key action sequence
// for value: per character keyDown, hold pause, keyUp, and
// an inter-key pause between characters (none after the
// last). Pause/hold sources are injected for tests.
func humanKeyActions564(value string, pause func(afterSpace bool) int, hold func() int) []map[string]any {
	actions := make([]map[string]any, 0, len(value)*4)
	for i := 0; i < len(value); i++ {
		ch := value[i : i+1]
		actions = append(actions,
			map[string]any{"type": "keyDown", "value": ch},
			map[string]any{"type": "pause", "duration": hold()},
			map[string]any{"type": "keyUp", "value": ch},
		)
		if i < len(value)-1 {
			actions = append(actions,
				map[string]any{"type": "pause", "duration": pause(ch == " ")})
		}
	}
	return actions
}

// Dispatch one complete key at a time. Recheck the original element in
// the isolated realm before sending any more text after page callbacks.
func (c *bidiConn) performKeyType564(ctx context.Context, value string) error {
	sequence := humanKeyActions564(value, nextHumanKeyPause564, nextHumanKeyHold564)
	for len(sequence) > 0 {
		ok, err := c.evaluate(ctx, "/*orion-pre-key*/ globalThis.orionCheckFocus?.() ? 'ready' : 'changed'")
		if err != nil || ok != "ready" {
			return fmt.Errorf("field focus lost or check unavailable, remaining input withheld")
		}
		n := 1
		for n < len(sequence) && sequence[n]["type"] != "keyDown" {
			n++
		}
		_, err = c.client.call(ctx, "input.performActions", map[string]any{
			"context": c.contextID, "actions": []map[string]any{{
				"type": "key", "id": "orion-keyboard", "actions": sequence[:n],
			}}})
		if err != nil {
			return err
		}
		sequence = sequence[n:]
	}
	return nil
}

// browserType564 runs one session type: trusted paced keys
// when the conn supports it, the value is in bounds and the
// probe returns an eligible focused element; legacy DOM
// otherwise (pre-dispatch only). Returns the page reply and
// whether trusted input was used.
func (t *browserTool) browserType564(ctx context.Context, conn browserSessionConn, selector, value, expectOrigin string, identity *browserElementIdentity297) (browserTypeResult564, bool, error) {
	legacy := func() (browserTypeResult564, bool, error) {
		raw, err := conn.evaluate(ctx, browserTypeScriptBound297(t.deps.AccessMode, selector, value, expectOrigin, identity))
		if err != nil {
			return browserTypeResult564{}, false, t.sessionError("execution", "type via %s: %v", conn.engine(), err)
		}
		var res browserTypeResult564
		if err := json.Unmarshal([]byte(raw), &res); err != nil {
			return browserTypeResult564{}, false, t.sessionError("execution", "type: undecodable page reply")
		}
		if !res.OK {
			return browserTypeResult564{}, false, t.sessionError("denied", "type refused: %s", sanitizeSessionField(res.Error, 300))
		}
		return res, false, nil
	}
	tt, ok := conn.(browserTrustedTyper564)
	if !ok || !humanTypeEligible564(value) {
		return legacy()
	}
	raw, err := conn.evaluate(ctx, browserTypeProbeScript564(t.deps.AccessMode, selector, expectOrigin, identity))
	if err != nil {
		// Probe transport failure: nothing dispatched (probe
		// only scrolls/focuses), plain execution error, safe
		// to snapshot/retry.
		return browserTypeResult564{}, false, t.sessionError("execution", "type via %s: %v", conn.engine(), err)
	}
	var res browserTypeResult564
	if err := json.Unmarshal([]byte(raw), &res); err != nil {
		return browserTypeResult564{}, false, t.sessionError("execution", "type: undecodable page reply")
	}
	if !res.OK {
		return browserTypeResult564{}, false, t.sessionError("denied", "type refused: %s", sanitizeSessionField(res.Error, 300))
	}
	if !res.Probe {
		// Ineligible element: nothing dispatched yet, the
		// legacy DOM script re-validates the full guard stack
		// before its single fill.
		return legacy()
	}
	if err := tt.performKeyType564(ctx, value); err != nil {
		// Dispatched-or-not is unprovable from here: terminal
		// unknown, never a DOM fallback (double fill) and
		// never plain failure (reads as safe-to-retry).
		return browserTypeResult564{}, true, &ToolError{Tool: t.Name(), Kind: "execution", Err: fmt.Errorf(
			"type via %s: terminal state: unknown; trusted input dispatch failed or its reply was lost (%v) and partial text may have landed; verified=no; do not repeat the type blindly — snapshot again first to see the current page state",
			conn.engine(), err)}
	}
	// Best-effort readback verdict; any failure omits the
	// verdict, never blocks the landed type's evidence. The
	// typed value is compared in-page and never echoed.
	if raw, err := conn.evaluate(ctx, browserTypeReadbackScript564(t.deps.AccessMode, selector, value, expectOrigin, identity)); err == nil {
		var rb browserTypeResult564
		if json.Unmarshal([]byte(raw), &rb) == nil && rb.OK {
			res.Verified, res.Held, res.Expected = rb.Verified, rb.Held, rb.Expected
		}
	}
	return res, true, nil
}

// browserTypeProbeScript564 is the type script in probe mode:
// full guard stack, focus+select+eligibility out, no value
// set. The typed value is not embedded in the probe.
func browserTypeProbeScript564(mode accessmode.Mode, selector, expectOrigin string, identity *browserElementIdentity297) string {
	return browserTypeScriptBound297Mode564(mode, selector, "", expectOrigin, identity, typeActProbe564)
}

// browserTypeReadbackScript564 is the type script in readback
// mode: full guard stack, readback309 verdict out, no fill.
func browserTypeReadbackScript564(mode accessmode.Mode, selector, value, expectOrigin string, identity *browserElementIdentity297) string {
	return browserTypeScriptBound297Mode564(mode, selector, value, expectOrigin, identity, typeActReadback564)
}

// browserTypeAct564 is the type script's final act: legacy
// DOM fill (byte-identical to pre-r564), probe
// (focus+select+eligibility, no fill), or readback (verdict
// only, no fill).
func browserTypeAct564(act int, value string) string {
	switch act {
	case typeActProbe564:
		return `  /*humantype564-probe*/ const el564 = found.el;
  const type564 = (el564.getAttribute && el564.getAttribute("type") || "").toLowerCase();
  const eligible564 = !!el564.isContentEditable || el564.tagName === "TEXTAREA" ||
    (el564.tagName === "INPUT" && ["", "text", "search", "url", "tel", "email"].includes(type564));
  const describe564 = {ok: true, tag: el564.tagName.toLowerCase(),
    selector: el564.id ? "#" + esc(el564.id) : el564.tagName.toLowerCase()};
  if (!eligible564) return JSON.stringify(describe564);
  el564.focus();
  try {
    if (el564.isContentEditable) {
      const range564 = document.createRange();
      range564.selectNodeContents(el564);
      const sel564 = window.getSelection();
      sel564.removeAllRanges();
      sel564.addRange(range564);
    } else {
      el564.select();
    }
  } catch (e564) {
    return JSON.stringify(describe564);
  }
  if (document.activeElement !== el564) return JSON.stringify(describe564);
  const url564 = location.href;
  globalThis.orionCheckFocus = () => location.href === url564 &&
    document.activeElement === el564 && el564.isConnected && !validate() && !gate306(el564);
  return JSON.stringify(Object.assign(describe564, {trustedProbe564: true}));`
	case typeActReadback564:
		return `  /*humantype564-readback*/ const el = found.el, value = ` + jsLiteral(value) + `;
  const rb = readback309(el, value);
  return JSON.stringify({ok: true, tag: el.tagName.toLowerCase(),
    selector: el.id ? "#" + esc(el.id) : el.tagName.toLowerCase(),
    verified: rb.verified, held: rb.held, expected: rb.expected});`
	default:
		return `  const el = found.el, value = ` + jsLiteral(value) + `;
  el.focus();
  if (el.isContentEditable) {
    el.textContent = value;
  } else {
    const proto = el.tagName === "TEXTAREA" ? HTMLTextAreaElement.prototype
      : el.tagName === "SELECT" ? HTMLSelectElement.prototype : HTMLInputElement.prototype;
    const setter = Object.getOwnPropertyDescriptor(proto, "value");
    if (setter && setter.set) setter.set.call(el, value); else el.value = value;
  }
  el.dispatchEvent(new Event("input", {bubbles: true}));
  el.dispatchEvent(new Event("change", {bubbles: true}));
  // r309: read the field back in the same turn; only the
  // verdict and lengths leave the page, never the held value.
  const rb = readback309(el, value);
  return JSON.stringify({ok: true, tag: el.tagName.toLowerCase(),
    selector: el.id ? "#" + esc(el.id) : el.tagName.toLowerCase(),
    verified: rb.verified, held: rb.held, expected: rb.expected});`
	}
}

// Compile-time seam check: the BiDi conn is the trusted typer.
var _ browserTrustedTyper564 = (*bidiConn)(nil)
