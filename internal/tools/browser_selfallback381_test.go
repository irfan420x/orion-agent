package tools

// r381 lane A: selector tag fallback (Atlas c62b498d live DDG
// fail: type input[name=q] no match, homepage search box is
// textarea[name=q]). find306 zero-match on a simple tag[attr]
// selector retries the attribute part alone, exactly-one only;
// every downstream guard (origin/password/editable/escape/
// gate306) still runs on the fallback element unchanged.

import (
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
)

func TestBrowserSelFallback381Executes(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed: cannot execute selfallback381")
	}
	s := browserTypeScript("input[name=q]", "x", "https://duckduckgo.com")
	i := strings.Index(s, "/*actiongate306-start*/")
	j := strings.Index(s, "/*actiongate306-end*/")
	if i < 0 || j <= i {
		t.Fatal("type script carries no extractable actiongate306 def")
	}
	// Downstream guards still sit after find306 in the type
	// script, so a fallback element cannot skip them.
	fi := strings.Index(s, "find306(")
	if fi < 0 || strings.Index(s, "passwordGuard(found.el)") < fi ||
		strings.Index(s, "gate306(found.el)") < fi {
		t.Fatal("password/gate legs must run after find306 on fallback element")
	}
	defJSON, _ := json.Marshal(s[i:j])
	harness := `const def = ` + string(defJSON) + `;
const mk = (name, match) => ({name, match, nodeType: 1,
  matches: sel => match.includes(sel),
  contains: () => false,
  getBoundingClientRect: () => ({left: 0, top: 0, width: 100, height: 40})});
let page = [];
globalThis.document = {
  documentElement: {},
  createTreeWalker: () => { let k = 0; return { nextNode: () => page[k++] || null }; },
  elementFromPoint: () => null,
};
globalThis.NodeFilter = { SHOW_ELEMENT: 1 };
// find stub mimics real find() selector branch.
const find = (selector, text) => {
  const el = page.find(e => e.match.includes(selector));
  return el ? {el} : {error: "no element matches selector " + selector};
};
const labeledControl = el => el.control || null;
const fn = new Function("document", "NodeFilter",
  def + "; return makeGate306(find, labeledControl);");
const { find306 } = fn(document, NodeFilter);
const out = [];
const verdict = r => r.error ? "err:" + r.error : "el:" + r.el.name;
// 1 DDG: textarea[name=q] only, guessed input[name=q]
page = [mk("textarea-q", ["textarea[name=q]", "[name=q]"])];
out.push(verdict(find306("input[name=q]", "")));
// 2 exact match present + another [name=q]: exact path wins,
//    no fallback ambiguity refusal
page = [mk("input-q", ["input[name=q]", "[name=q]"]),
        mk("textarea-q", ["textarea[name=q]", "[name=q]"])];
out.push(verdict(find306("input[name=q]", "")));
// 3 ambiguity: two any-tag [name=q], zero exact -> refuse
page = [mk("textarea-q", ["[name=q]"]), mk("hidden-q", ["[name=q]"])];
out.push(verdict(find306("input[name=q]", "")));
// 4 zero fallback matches -> original error unchanged
page = [mk("other", ["[name=other]"])];
out.push(verdict(find306("input[name=q]", "")));
// 5 non-simple selector (combinator) -> no fallback
page = [mk("textarea-q", ["textarea[name=q]", "[name=q]"])];
out.push(verdict(find306("form input[name=q]", "")));
// 6 non-simple selector (class+attr) -> no fallback
out.push(verdict(find306("input.q[name=q]", "")));
// 7 quoted attribute value falls back too
page = [mk("textarea-q", ['[name="q"]'])];
out.push(verdict(find306('input[name="q"]', "")));
// 8 click family: button[type=submit] guessed as input[...]
page = [mk("button-submit", ["button[type=submit]", "[type=submit]"])];
out.push(verdict(find306("input[type=submit]", "")));
// 9 bare attribute selector zero-match: no tag to drop, original error
page = [];
out.push(verdict(find306("[name=q]", "")));
console.log(JSON.stringify(out));`
	out, err := exec.Command(node, "-e", harness).CombinedOutput()
	if err != nil {
		t.Fatalf("execute selfallback381 in node: %v\n%s", err, out)
	}
	var got []string
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("decode fallback results: %v\n%s", err, out)
	}
	want := []string{
		"el:textarea-q",
		"el:input-q",
		"err:2+ elements match selector [name=q]",
		"err:no element matches selector input[name=q]",
		"err:no element matches selector form input[name=q]",
		"err:no element matches selector input.q[name=q]",
		"el:textarea-q",
		"el:button-submit",
		"err:no element matches selector [name=q]",
	}
	if len(got) != len(want) {
		t.Fatalf("got %d verdicts %q, want %d", len(got), got, len(want))
	}
	for k, w := range want {
		if !strings.Contains(got[k], w) {
			t.Errorf("case %d verdict %q, want contains %q", k, got[k], w)
		}
	}
}
