package tools

// r496 lane A: Vega lean385 FIX-NEEDED a31a03d6 item2 — the
// credential hint (name=user_password / otp_code, type=text)
// was applied to the target only, so a plain username field or
// submit button in a hint-only credential form passed. The
// same probe showed innocent over-refuse: name=card_size,
// name=secret_question and a search placeholder "Search token
// prices" all refused. Fix: sibling legs (form.elements and
// the deep shadow/iframe walker) apply the hint too, and the
// hint itself matches credential token sequences in identifier
// attrs and credential phrases in phrase attrs, so bare
// token/card/secret topics no longer refuse.

import (
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
)

func TestBrowserCredHint496Executes(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed: cannot execute credhint496")
	}
	click := browserClickScript("#x", "", "https://example.com")
	i := strings.Index(click, "/*credscan384-start*/")
	j := strings.Index(click, "/*credscan384-end*/")
	if i < 0 || j <= i {
		t.Fatal("click script carries no extractable credscan384 def")
	}
	defJSON, _ := json.Marshal(click[i:j])
	harness := `const def = ` + string(defJSON) + `;
const esc = id => id;
let labelFor = {};
const document = {
  querySelector: sel => {
    const m = sel.match(/^label\[for=(.+)\]$/);
    return m && labelFor[m[1]] ? {innerText: labelFor[m[1]]} : null;
  },
  createTreeWalker: root => {
    const nodes = (root && root._desc) || [];
    let k = 0;
    return {nextNode: () => (k < nodes.length ? nodes[k++] : null)};
  }
};
const fn = new Function("esc", "document", "NodeFilter",
  def + "; return {passwordGuard};");
const {passwordGuard} = fn(esc, document, {SHOW_ELEMENT: 1});
const el = (tag, attrs, extra) => Object.assign({
  tagName: tag, nodeType: 1, parentElement: null, form: null,
  id: (attrs && attrs.id) || "",
  getAttribute: n => (attrs && attrs[n] !== undefined ? attrs[n] : null),
  hasAttribute: n => !!(attrs && attrs[n] !== undefined),
  closest: sel => null
}, extra || {});
const form = desc => {
  const f = el("FORM", {}, {_desc: desc, elements: desc});
  f.querySelector = () => desc.find(d => d.tagName === "INPUT" &&
    String(d.getAttribute("type") || "").toLowerCase() === "password") || null;
  return f;
};
const inForm = (e, f) => { e.form = f; e.closest = sel => sel === "form" ? f : null; return e; };
const out = [];
// --- pass cases (innocent): indices 0..7 ---
// 0-2 Vega innocents as targets.
out.push(passwordGuard(el("INPUT", {type: "text", name: "card_size"})));
out.push(passwordGuard(el("INPUT", {type: "text", name: "secret_question"})));
out.push(passwordGuard(el("INPUT", {type: "search", name: "q", placeholder: "Search token prices"})));
// 3-4 topic identifiers, not credential entry.
out.push(passwordGuard(el("INPUT", {type: "text", name: "token_price"})));
out.push(passwordGuard(el("INPUT", {type: "text", name: "card_type"})));
// 5 plain username in a form with only innocent hint-ish siblings.
let u1 = el("INPUT", {type: "text", name: "username"});
out.push(passwordGuard(inForm(u1, form([u1,
  el("INPUT", {type: "text", name: "card_size"}),
  el("INPUT", {type: "text", name: "secret_question"})]))));
// 6 search box + submit in a form whose placeholder mentions token prices.
let q1 = el("INPUT", {type: "search", name: "q", placeholder: "Search token prices"});
let b1 = el("INPUT", {type: "submit", value: "Search"});
out.push(passwordGuard(inForm(b1, form([q1, b1]))));
// 7 DDG-style plain search form still passes.
let q2 = el("INPUT", {name: "q", placeholder: "Search DuckDuckGo"});
out.push(passwordGuard(inForm(q2, form([q2, el("INPUT", {type: "submit", value: "Search"})]))));
// --- refuse cases: indices 8.. ---
// 8-9 Vega sibling escapes: username / submit in hint-only forms.
let u2 = el("INPUT", {type: "text", name: "username"});
out.push(passwordGuard(inForm(u2, form([u2,
  el("INPUT", {type: "text", name: "user_password"})]))));
let b2 = el("BUTTON", {type: "submit"});
out.push(passwordGuard(inForm(b2, form([
  el("INPUT", {type: "text", name: "otp_code"}), b2]))));
// 10 hint sibling associated via form= (elements, not descendant).
let u3 = el("INPUT", {type: "text", name: "username"});
let f3 = form([u3]);
f3.elements = [u3, el("INPUT", {type: "text", name: "user_password"})];
out.push(passwordGuard(inForm(u3, f3)));
// 11 hint field inside an open shadow root in the form.
let u4 = el("INPUT", {type: "text", name: "username"});
let wrap = el("DIV", {}, {shadowRoot: {_desc: [
  el("INPUT", {type: "text", name: "otp_code"})]}});
out.push(passwordGuard(inForm(u4, form([u4, wrap]))));
// 12 sibling whose label says password (hint via label[for]).
labelFor = {pw1: "Enter your password"};
let u5 = el("INPUT", {type: "text", name: "username"});
out.push(passwordGuard(inForm(u5, form([u5,
  el("INPUT", {type: "text", id: "pw1", name: "x"})]))));
labelFor = {};
// 13-19 credential targets still refuse (tightening must not open).
out.push(passwordGuard(el("INPUT", {type: "text", name: "user_password"})));
out.push(passwordGuard(el("INPUT", {type: "text", name: "otp_code"})));
out.push(passwordGuard(el("INPUT", {type: "text", name: "card_number"})));
out.push(passwordGuard(el("INPUT", {type: "text", name: "access_token"})));
out.push(passwordGuard(el("INPUT", {type: "text", name: "client_secret"})));
out.push(passwordGuard(el("INPUT", {type: "text", name: "token"})));
out.push(passwordGuard(el("INPUT", {type: "text", name: "pin_code"})));
// 20-21 credential phrases still refuse.
out.push(passwordGuard(el("INPUT", {type: "text", name: "x", "aria-label": "Credit card number"})));
out.push(passwordGuard(el("INPUT", {type: "text", name: "x", placeholder: "One-time code"})));
console.log(JSON.stringify({out}));`
	out, err := exec.Command(node, "-e", harness).CombinedOutput()
	if err != nil {
		t.Fatalf("execute credhint496 in node: %v\n%s", err, out)
	}
	var got struct {
		Out []string `json:"out"`
	}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("decode credhint496 results: %v\n%s", err, out)
	}
	if len(got.Out) != 22 {
		t.Fatalf("got %d results, want 22: %s", len(got.Out), out)
	}
	for idx := 0; idx <= 7; idx++ {
		if got.Out[idx] != "" {
			t.Errorf("case %d refused %q, want pass (innocent)", idx, got.Out[idx])
		}
	}
	for idx := 8; idx < len(got.Out); idx++ {
		if got.Out[idx] == "" {
			t.Errorf("case %d passed, want credential refusal", idx)
		}
	}
}
