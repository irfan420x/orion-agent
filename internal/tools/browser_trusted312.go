package tools

// r312 lane B: trusted BiDi pointer click (Vega P0-2, note
// 920c7d43; root cause muse-notes/browser-trusted312b-rootcause.md).
//
// Root cause: session click was found.el.click() inside
// script.evaluate — an untrusted synthetic event (isTrusted=false,
// no hover/press/release), so hover menus, mousedown handlers,
// canvas/drag widgets and isTrusted-checking sites diverge from
// the main user. human307 named this residual explicitly.
//
// Shape: probe-then-act. The probe script is the existing click
// script with only its final act replaced: the full guard stack
// (origin, find306 exactly-one, passwordGuard, stale297 identity,
// escape/target, scroll, validate, gate306 hit-target,
// waitStable308, re-validate, re-gate) runs unchanged and returns
// the element centre + viewport instead of clicking. Go validates
// the coords, then dispatches ONE BiDi input.performActions
// pointer sequence (move/down/up) — browser-trusted events.
// Optional-interface seam: conns without performPointerClick312
// keep the legacy DOM click. Probe ok but coords unusable falls
// back to the legacy DOM script, which re-validates fully —
// nothing has been dispatched yet, so exactly one activation
// still happens. After dispatch there is NO fallback and NO
// retry: any performActions error is terminal-unknown (the press
// may have landed), same vocabulary as landing301.
//
// Residuals: probe->dispatch is a mutation window the same-turn
// DOM invariant cannot survive trusted input (mitigated by
// immediate dispatch + gate306 hit-target at the probe centre +
// landing301 Origin evidence, not eliminated); centre-point only;
// trusted TYPE is still the DOM setter (next slice); checked
// readback after a trusted click is best-effort by #id selector.

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strings"

	"github.com/irfan/orion/internal/accessmode"
	"github.com/irfan/orion/internal/browserargs"
)

// browserTrustedClicker312 is the optional conn seam for trusted
// pointer input (tabs311 optional-interface precedent).
type browserTrustedClicker312 interface {
	performPointerClick312(ctx context.Context, x, y, vw, vh float64) error
}

// browserClickResult312 is the click/probe page reply.
type browserClickResult312 struct {
	OK       bool    `json:"ok"`
	Error    string  `json:"error"`
	Tag      string  `json:"tag"`
	Text     string  `json:"text"`
	Selector string  `json:"selector"`
	Checked  *bool   `json:"checked"`
	Probe    bool    `json:"trustedProbe312"`
	X        float64 `json:"x"`
	Y        float64 `json:"y"`
	VW       float64 `json:"vw"`
	VH       float64 `json:"vh"`
}

// coordsValid312 reports whether probe coords are dispatchable:
// finite, viewport known, centre inside it. gate306 already
// proved elementFromPoint(centre) hits the element, so a real
// probe reply passes; anything else is a malformed reply and
// must not be dispatched blind.
func (r browserClickResult312) coordsValid312() bool {
	for _, v := range []float64{r.X, r.Y, r.VW, r.VH} {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return false
		}
	}
	return r.VW > 0 && r.VH > 0 && r.X >= 0 && r.Y >= 0 && r.X <= r.VW && r.Y <= r.VH
}

// performPointerClick312 dispatches one trusted pointer press at
// viewport coords on the chosen context via BiDi, with a separate
// pre-press identity check after the paced approach. Motion is
// human-like since r563: move with duration, hover pause,
// down, press-hold pause, up (browser_humanpace563.go).
func (c *bidiConn) performPointerClick312(ctx context.Context, x, y, vw, vh float64) error {
	actions := humanPointerActions563(x, y, vw, vh, nextHumanPace563())
	down := 0
	for down < len(actions) && actions[down]["type"] != "pointerDown" {
		down++
	}
	if down == 0 || down == len(actions) {
		return fmt.Errorf("invalid pointer sequence")
	}
	perform := func(sequence []map[string]any) error {
		_, err := c.client.call(ctx, "input.performActions", map[string]any{
			"context": c.contextID, "actions": []map[string]any{{
				"type": "pointer", "id": "orion-pointer", "parameters": map[string]any{"pointerType": "mouse"}, "actions": sequence,
			}}})
		return err
	}
	if err := perform(actions[:down]); err != nil {
		return err
	}
	ok, err := c.evaluate(ctx, "/*orion-pre-press*/ globalThis.orionCheckPress?.() ? 'ready' : 'changed'")
	if err != nil || ok != "ready" {
		return fmt.Errorf("target changed after hover or check unavailable, press withheld")
	}
	return perform(actions[down:])
}

// browserClick312 runs one session click: trusted when the conn
// supports it and the probe returns dispatchable coords, legacy
// DOM otherwise (pre-dispatch only). Returns the page reply and
// whether trusted input was used.
func (t *browserTool) browserClick312(ctx context.Context, conn browserSessionConn, a browserargs.Args, identity *browserElementIdentity297) (browserClickResult312, bool, error) {
	legacy := func() (browserClickResult312, bool, error) {
		raw, err := conn.evaluate(ctx, browserClickScriptBound297(t.deps.AccessMode, a.Selector, a.Text, a.ExpectOrigin, identity))
		if err != nil {
			return browserClickResult312{}, false, t.sessionError("execution", "click via %s: %v", conn.engine(), err)
		}
		var res browserClickResult312
		if err := json.Unmarshal([]byte(raw), &res); err != nil {
			return browserClickResult312{}, false, t.sessionError("execution", "click: undecodable page reply")
		}
		if !res.OK {
			return browserClickResult312{}, false, t.sessionError("denied", "click refused: %s", sanitizeSessionField(res.Error, 300))
		}
		return res, false, nil
	}
	tc, ok := conn.(browserTrustedClicker312)
	if !ok {
		return legacy()
	}
	raw, err := conn.evaluate(ctx, browserClickProbeScript312(t.deps.AccessMode, a.Selector, a.Text, a.ExpectOrigin, identity))
	if err != nil {
		// Probe transport failure: nothing dispatched (probe only
		// scrolls), safe to retry. r680: sentinel lets the chain
		// resume remaining legs without UNKNOWN verification.
		return browserClickResult312{}, false, &ToolError{Tool: t.Name(), Kind: "execution", Err: fmt.Errorf(
			"click via %s: %v; click NOT performed (%w)", conn.engine(), err, errBrowserClickNotDispatched680)}
	}
	var res browserClickResult312
	if err := json.Unmarshal([]byte(raw), &res); err != nil {
		// Undecodable PROBE reply: still nothing dispatched.
		return browserClickResult312{}, false, &ToolError{Tool: t.Name(), Kind: "execution", Err: fmt.Errorf(
			"click: undecodable page reply; click NOT performed (%w)", errBrowserClickNotDispatched680)}
	}
	if !res.OK {
		return browserClickResult312{}, false, t.sessionError("denied", "click refused: %s", sanitizeSessionField(res.Error, 300))
	}
	if !res.Probe || !res.coordsValid312() {
		// Nothing dispatched yet: legacy DOM script re-validates
		// the full guard stack before its single activation.
		return legacy()
	}
	if err := tc.performPointerClick312(ctx, res.X, res.Y, res.VW, res.VH); err != nil {
		// Dispatched-or-not is unprovable from here: terminal
		// unknown, never a DOM fallback (double activation) and
		// never plain failure (reads as safe-to-retry).
		return browserClickResult312{}, true, &ToolError{Tool: t.Name(), Kind: "execution", Err: fmt.Errorf(
			"click via %s: terminal state: unknown; trusted input dispatch failed or its reply was lost (%v) and the press may have landed; verified=no; do not repeat the click blindly — snapshot again first to see the current page state",
			conn.engine(), err)}
	}
	res.Checked = t.browserCheckedReadback312(ctx, conn, res.Selector)
	return res, true, nil
}

// browserCheckedReadback312 best-effort reads toggle state after
// a trusted click (r309 leg). Only #id selectors are re-queried
// (a tag selector could match a different element); any failure
// omits the verdict, never blocks the landed click's evidence.
func (t *browserTool) browserCheckedReadback312(ctx context.Context, conn browserSessionConn, selector string) *bool {
	if !strings.HasPrefix(selector, "#") {
		return nil
	}
	script := `/*trusted312-checked*/ (() => { try {
  const el = document.querySelector(` + jsLiteral(selector) + `);
  if (!el) return JSON.stringify({});
  const type = (el.getAttribute && el.getAttribute("type") || "").toLowerCase();
  if (type === "checkbox" || type === "radio")
    return JSON.stringify({checked: !!el.checked});
} catch (e) {} return JSON.stringify({}); })()`
	raw, err := conn.evaluate(ctx, script)
	if err != nil {
		return nil
	}
	var res struct {
		Checked *bool `json:"checked"`
	}
	if json.Unmarshal([]byte(raw), &res) != nil {
		return nil
	}
	return res.Checked
}

// browserClickProbeScript312 is the click script in probe mode:
// full guard stack, coords out, no DOM click.
func browserClickProbeScript312(mode accessmode.Mode, selector, text, expectOrigin string, identity *browserElementIdentity297) string {
	return browserClickScriptBound297Mode312(mode, selector, text, expectOrigin, identity, true)
}

// browserClickAct312 is the click script's final act: legacy DOM
// click + r309 checked readback, or (probe) centre coords for
// trusted dispatch. Legacy text is byte-identical to pre-r312.
func browserClickAct312(probe bool) string {
	if probe {
		return `  /*trusted312-probe*/ const r312 = found.el.getBoundingClientRect();
  // Keep the node in the isolated BiDi realm. Never re-resolve by text.
  const before312 = JSON.stringify(describe(found.el)), url312 = location.href;
  globalThis.orionCheckPress = () => {
    delete globalThis.orionCheckPress;
    if (location.href !== url312 || !found.el.isConnected || validate() || gate306(found.el) ||
        JSON.stringify(describe(found.el)) !== before312) return false;
    const after = found.el.getBoundingClientRect();
    const x = r312.left + r312.width / 2, y = r312.top + r312.height / 2;
    const top = document.elementFromPoint(x,y);
    return (top === found.el || found.el.contains(top)) &&
      Math.hypot(after.left+after.width/2-x,after.top+after.height/2-y) < 0.5;
  };
  return JSON.stringify(Object.assign(describe(found.el), {
    trustedProbe312: true,
    x: r312.left + r312.width / 2, y: r312.top + r312.height / 2,
    vw: window.innerWidth, vh: window.innerHeight}));`
	}
	return `  found.el.click();
  // r309: post-click toggle state read back in the same turn
  // (a reverting handler must not read as a landed toggle).
  return JSON.stringify(Object.assign(describe(found.el), checked309(found.el)));`
}
