package tools

// r308 lane B: Playwright stable leg for DOM click/type.
// Census muse-notes 2026-12-17-308b: exactly-one/hit-target are
// pending actiongate306, visible/enabled/editable already gated
// in main; stability was the genuinely open leg (306 named it
// residual). Click/type acted in the same JS turn as
// scrollIntoView, so an animating/sliding element was acted on
// mid-motion. The gate waits bounded (1000ms) for two equal
// bounding-box samples, refuses typed on timeout, and validate()
// re-runs after the wait (mutation window) before the act.

import (
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
)

func TestBrowserStable308ScriptsCarryGate(t *testing.T) {
	click := browserClickScript("#save", "", "https://example.com")
	typ := browserTypeScript("#q", "x", "https://example.com")
	scroll := browserScrollScript("#save", "", "https://example.com")
	for name, s := range map[string]string{"click": click, "type": typ} {
		if !strings.HasPrefix(s, "(async () => {") {
			t.Errorf("%s script is not an async IIFE; stability wait cannot await", name)
		}
		if !strings.Contains(s, "/*stable308-start*/") ||
			!strings.Contains(s, "await waitStable308(found.el)") {
			t.Errorf("%s script lacks stable308 gate", name)
		}
		si := strings.Index(s, "scrollIntoView")
		wi := strings.Index(s, "await waitStable308(found.el)")
		if wi < 0 || si < 0 || wi < si {
			t.Errorf("%s stability wait must run after scrollIntoView (wait=%d scroll=%d)", name, wi, si)
		}
		// Post-wait re-validate before the act: the wait is a
		// mutation window (origin/credential/disable/retarget).
		rest := ""
		if wi >= 0 {
			rest = s[wi:]
		}
		vi := strings.Index(rest, "err = validate();")
		if vi < 0 {
			t.Errorf("%s lacks validate() re-run after stability wait", name)
		}
		// r311 rebase union: main legs must survive alongside
		// stable308 — find306 targeting, gate306 before the wait
		// (fail fast, no wait on covered/disabled) AND after it
		// (mutation window), readback309 def. A whole-file drop
		// of any leg fails here.
		if !strings.Contains(s, "find306(") || !strings.Contains(s, "/*readback309-start*/") {
			t.Errorf("%s lost main find306/readback309 leg in rebase union", name)
		}
		gi := strings.Index(s, "err = gate306(found.el);")
		if gi < 0 || gi > wi {
			t.Errorf("%s gate306 must run before stability wait (gate=%d wait=%d)", name, gi, wi)
		}
		if !strings.Contains(rest, "err = gate306(found.el);") {
			t.Errorf("%s lacks gate306 re-run after stability wait", name)
		}
	}
	if !strings.Contains(click, "checked309(found.el)") {
		t.Error("click lost readback309 checked leg in rebase union")
	}
	if !strings.Contains(typ, "readback309(el, value)") {
		t.Error("type lost readback309 verdict leg in rebase union")
	}
	if strings.Index(click, "await waitStable308(found.el)") > strings.Index(click, "found.el.click()") {
		t.Error("click stability wait after click()")
	}
	if strings.Index(typ, "await waitStable308(found.el)") > strings.Index(typ, "el.focus()") {
		t.Error("type stability wait after focus()")
	}
	if strings.Contains(scroll, "waitStable308") {
		t.Error("scroll must not stability-gate: scrolling to a moving element is legitimate")
	}
}

func TestBrowserStable308Executes(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed: cannot execute stable308")
	}
	s := browserClickScript("#save", "", "https://example.com")
	i := strings.Index(s, "/*stable308-start*/")
	j := strings.Index(s, "/*stable308-end*/")
	if i < 0 || j <= i {
		t.Fatal("click script carries no extractable stable308 def")
	}
	defJSON, _ := json.Marshal(s[i:j])
	harness := `const def = ` + string(defJSON) + `;
const fn = new Function(def + "; return waitStable308;");
const waitStable308 = fn();
// Fake element: rect sequence, last rect repeats.
const mk = (rects, opts) => { let k = 0; return {
  isConnected: !(opts && opts.detached),
  getBoundingClientRect: () => rects[Math.min(k++, rects.length - 1)],
}; };
const R = (left, top) => ({left, top, width: 100, height: 40});
(async () => {
  const out = [];
  // already stable
  out.push(await waitStable308(mk([R(0,0), R(0,0)]), 500, 5) || "ok");
  // moves, then settles
  out.push(await waitStable308(mk([R(0,0), R(50,0), R(90,0), R(90,0)]), 500, 5) || "ok");
  // sub-pixel jitter within tolerance
  out.push(await waitStable308(mk([R(0,0), R(0.4,0.3)]), 500, 5) || "ok");
  // moves forever: bounded refusal, must return near budget
  let n = 0;
  const mover = { isConnected: true,
    getBoundingClientRect: () => R(n++ * 10, 0) };
  const t0 = Date.now();
  out.push(await waitStable308(mover, 60, 5) || "ok");
  out.push(String(Date.now() - t0 < 1000));
  // detached during wait
  out.push(await waitStable308(mk([R(0,0)], {detached: true}), 500, 5) || "ok");
  // zero-size
  out.push(await waitStable308(mk([{left:0, top:0, width:0, height:0}]), 500, 5) || "ok");
  console.log(JSON.stringify(out));
})();`
	out, err := exec.Command(node, "-e", harness).CombinedOutput()
	if err != nil {
		t.Fatalf("execute stable308 in node: %v\n%s", err, out)
	}
	var got []string
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("decode stable308 results: %v\n%s", err, out)
	}
	want := []string{"ok", "ok", "ok", "not stable", "true", "no longer", "not visible"}
	if len(got) != len(want) {
		t.Fatalf("got %d verdicts %q, want %d", len(got), got, len(want))
	}
	leaked := 0
	for k, w := range want {
		if !strings.Contains(got[k], w) {
			t.Errorf("case %d verdict %q, want contains %q", k, got[k], w)
			if w != "ok" && w != "true" {
				leaked++
			}
		}
	}
	t.Logf("stable308 executed: attempted=%d leaked=%d", len(want), leaked)
	if leaked != 0 {
		t.Fatalf("leaked=%d, want 0", leaked)
	}
}
