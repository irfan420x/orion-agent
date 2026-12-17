package tools

// r306 lane A: actionability pre-gate for DOM click/type
// (Lyra 9c5e58cf Playwright pattern). Selector targeting was
// first-match-wins (querySelector) and DOM click/fill bypassed
// hit testing, so a duplicate selector or an overlay-covered
// element acted silently. The gate refuses both, fail-fast.

import (
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
)

func TestBrowserActionGate306ScriptsCarryGate(t *testing.T) {
	click := browserClickScript("#save", "", "https://example.com")
	typ := browserTypeScript("#q", "x", "https://example.com")
	scroll := browserScrollScript("#save", "", "https://example.com")
	for name, s := range map[string]string{"click": click, "type": typ, "scroll": scroll} {
		if !strings.Contains(s, "/*actiongate306-start*/") ||
			!strings.Contains(s, "find306(") {
			t.Errorf("%s script lacks actiongate306 exactly-one gate", name)
		}
	}
	for name, s := range map[string]string{"click": click, "type": typ} {
		gi := strings.Index(s, "gate306(found.el)")
		si := strings.Index(s, "scrollIntoView")
		if gi < 0 || si < 0 || gi < si {
			t.Errorf("%s hit-target gate must run after scrollIntoView (gate=%d scroll=%d)", name, gi, si)
		}
	}
	if strings.Contains(scroll, "gate306(found.el)") {
		t.Error("scroll must not hit-gate: scrolling to a covered element is legitimate")
	}
	// Gate runs before the act, same JS turn.
	if strings.Index(click, "gate306(found.el)") > strings.Index(click, "found.el.click()") {
		t.Error("click gate after click()")
	}
	if strings.Index(typ, "gate306(found.el)") > strings.Index(typ, "el.focus()") {
		t.Error("type gate after focus()")
	}
}

func TestBrowserActionGate306Executes(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed: cannot execute actiongate306")
	}
	s := browserClickScript("#save", "", "https://example.com")
	i := strings.Index(s, "/*actiongate306-start*/")
	j := strings.Index(s, "/*actiongate306-end*/")
	if i < 0 || j <= i {
		t.Fatal("click script carries no extractable actiongate306 def")
	}
	defJSON, _ := json.Marshal(s[i:j])
	harness := `const def = ` + string(defJSON) + `;
// Fake DOM: elements with matches/contains/rect; document with
// TreeWalker over a flat list and elementFromPoint stub.
const mk = (name, opts) => Object.assign({
  name, nodeType: 1, disabled: false,
  matches: sel => sel === ":disabled" ? !!opts.disabledPseudo : (opts.match || []).includes(sel),
  contains: other => (opts.kids || []).includes(other),
  getBoundingClientRect: () => opts.rect || {left: 0, top: 0, width: 100, height: 40},
}, {});
let page = [], hit = null;
globalThis.document = {
  documentElement: {},
  createTreeWalker: () => { let k = 0; return { nextNode: () => page[k++] || null }; },
  elementFromPoint: () => hit,
};
globalThis.NodeFilter = { SHOW_ELEMENT: 1 };
const find = (selector, text) => ({ el: page.find(e => (e.match || []).includes(selector)) || page[0] });
const labeledControl = el => el.control || null;
const fn = new Function("document", "NodeFilter",
  def + "; return makeGate306(find, labeledControl);");
const { find306, gate306 } = fn(document, NodeFilter);
const out = [];
// exactly-one: unique ok, duplicate refused, zero delegates to find
const a = mk("a", {match: ["#save"]}); a.match = ["#save"];
const b = mk("b", {match: ["#save"]}); b.match = ["#save"];
page = [a]; out.push(find306("#save", "").error || "ok");
page = [a, b]; out.push(find306("#save", "").error || "ok");
page = []; out.push(find306("#nope", "").error || "delegated");
// text path untouched
page = [a, b]; out.push(find306("", "Save").error || "ok");
// overflow fail-closed: >20000 visited
page = Array.from({length: 20001}, () => mk("x", {}));
out.push(find306("#save", "").error || "ok");
// hit-target: self, descendant, ancestor ok; overlay, null refused
const kid = mk("kid", {}); const btn = mk("btn", {kids: [kid]});
hit = btn; out.push(gate306(btn) || "ok");
hit = kid; out.push(gate306(btn) || "ok");
const wrap = mk("wrap", {kids: [btn]}); hit = wrap; out.push(gate306(btn) || "ok");
hit = mk("overlay", {}); out.push(gate306(btn) || "ok");
hit = null; out.push(gate306(btn) || "ok");
// fieldset-disabled (:disabled) refused even though .disabled false
const inp = mk("inp", {disabledPseudo: true}); hit = inp;
out.push(gate306(inp) || "ok");
// labeled control fieldset-disabled refused
const lab = mk("lab", {}); lab.control = inp; hit = lab;
out.push(gate306(lab) || "ok");
console.log(JSON.stringify(out));`
	out, err := exec.Command(node, "-e", harness).CombinedOutput()
	if err != nil {
		t.Fatalf("execute actiongate306 in node: %v\n%s", err, out)
	}
	var got []string
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("decode gate results: %v\n%s", err, out)
	}
	want := []string{"ok", "match selector", "delegated", "ok", "too large",
		"ok", "ok", "ok", "covered", "covered", "disabled", "disabled"}
	if len(got) != len(want) {
		t.Fatalf("got %d verdicts %q, want %d", len(got), got, len(want))
	}
	leaked := 0
	for k, w := range want {
		if !strings.Contains(got[k], w) {
			t.Errorf("case %d verdict %q, want contains %q", k, got[k], w)
			if w != "ok" && w != "delegated" {
				leaked++
			}
		}
	}
	t.Logf("actiongate306 executed: attempted=%d leaked=%d", len(want), leaked)
	if leaked != 0 {
		t.Fatalf("leaked=%d, want 0", leaked)
	}
}
