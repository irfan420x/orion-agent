package tools

// r384 lane A: Atlas fail2 (06c5c506) — DDG click+type refused
// "page too large to prove no credential field" and title withheld
// for too many editable fields. Credential scan scopes to the
// target field/form only (fail-closed for the target, not the
// whole page); the page title is never withheld for editable
// count, though known collected secrets are still redacted from
// it. Page text/element redaction stays fail-closed unchanged.

import (
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
)

func TestBrowserCredScan384ScriptShape(t *testing.T) {
	click := browserClickScript("#x", "", "https://example.com")
	typ := browserTypeScript("input[name=q]", "hi", "https://example.com")
	for name, s := range map[string]string{"click": click, "type": typ} {
		if strings.Contains(s, "deepHasPassword(document") {
			t.Errorf("%s script still scans the whole document for credential fields", name)
		}
		if !strings.Contains(s, "/*credscan384-start*/") ||
			!strings.Contains(s, "deepHasPassword(form") {
			t.Errorf("%s script lacks target-form credential scan", name)
		}
	}
	// Title never routed through the overflow-withholding redact.
	if !strings.Contains(browserSnapshotScript, "title: redactTitle384(") {
		t.Error("snapshot title not using redactTitle384")
	}
	if !strings.Contains(browserExtractScript, "title: redactTitle384(") {
		t.Error("extract title not using redactTitle384")
	}
	// Overflow page-text withhold survives untouched.
	if !strings.Contains(browserSnapshotScript, "const text = overflow ? withheld") {
		t.Error("overflow page-text withhold removed")
	}
}

func TestBrowserCredScan384Executes(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed: cannot execute credscan384")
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
let walkerRoots = [];
let labelFor = {};
const document = {
  querySelector: sel => {
    const m = sel.match(/^label\[for=(.+)\]$/);
    return m && labelFor[m[1]] ? {innerText: labelFor[m[1]]} : null;
  },
  createTreeWalker: root => {
    walkerRoots.push(root);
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
// 0 DDG search box in its own form, page elsewhere huge/login: pass.
let q = el("INPUT", {name: "q", placeholder: "Search DuckDuckGo"});
let sf = form([q, el("INPUT", {type: "submit", value: "Search"})]);
out.push(passwordGuard(inForm(q, sf)));
// 1 submit button of that search form: pass (click leg of chain).
let btn = el("INPUT", {type: "submit", value: "Search"});
out.push(passwordGuard(inForm(btn, form([q, btn]))));
// 2 no-form plain search input: pass.
out.push(passwordGuard(el("INPUT", {type: "search", name: "query"})));
// 3 innocent hints: shipping (pin substring), cardigan: pass.
out.push(passwordGuard(el("INPUT", {name: "shipping_address"})));
out.push(passwordGuard(el("INPUT", {name: "cardigan_size"})));
// 5 target password type: refuse.
out.push(passwordGuard(el("INPUT", {type: "password", name: "q"})));
// 6 target credential autocomplete variants: refuse.
out.push(passwordGuard(el("INPUT", {type: "text", name: "x", autocomplete: "current-password"})));
out.push(passwordGuard(el("INPUT", {type: "text", name: "x", autocomplete: "section-a new-password"})));
out.push(passwordGuard(el("INPUT", {type: "text", name: "x", autocomplete: "one-time-code"})));
// 9 target credential name/id/aria-label: refuse.
out.push(passwordGuard(el("INPUT", {type: "text", name: "user_password"})));
out.push(passwordGuard(el("INPUT", {type: "text", id: "otp-code"})));
out.push(passwordGuard(el("INPUT", {type: "text", name: "x", "aria-label": "Password"})));
out.push(passwordGuard(el("INPUT", {type: "text", name: "card_number"})));
// 13 target label[for] says password: refuse.
labelFor = {f1: "Enter your password"};
out.push(passwordGuard(el("INPUT", {type: "text", id: "f1", name: "x"})));
labelFor = {};
// 14 wrapping label says one-time code: refuse.
let wrapped = el("INPUT", {type: "text", name: "x"});
wrapped.closest = sel => sel === "label" ? {innerText: "One-time code"} : null;
out.push(passwordGuard(wrapped));
// 15 plain field in a form containing a password field: refuse.
let user = el("INPUT", {type: "text", name: "username"});
out.push(passwordGuard(inForm(user,
  form([user, el("INPUT", {type: "password", name: "pw"})]))));
// 16 submit button of login form: refuse.
let loginBtn = el("BUTTON", {type: "submit"});
out.push(passwordGuard(inForm(loginBtn,
  form([el("INPUT", {type: "password"}), loginBtn]))));
// 17 form contains credential-autocomplete (cc) field: refuse.
let amt = el("INPUT", {type: "text", name: "amount"});
out.push(passwordGuard(inForm(amt,
  form([amt, el("INPUT", {type: "text", autocomplete: "cc-number"})]))));
// 18 form contains closed-shadow suspect custom element: refuse.
let s2 = el("INPUT", {name: "q"});
out.push(passwordGuard(inForm(s2, form([s2, el("LOGIN-WIDGET", {})]))));
// 19 form contains cross-origin iframe (unprovable): refuse.
let s3 = el("INPUT", {name: "q"});
out.push(passwordGuard(inForm(s3,
  form([s3, el("IFRAME", {}, {contentDocument: null})]))));
// 20 password field associated via form= (in form.elements, not
// a descendant): refuse.
let s4 = el("INPUT", {name: "q"});
let f4 = form([s4]);
f4.elements = [s4, el("INPUT", {type: "password", name: "pw"})];
out.push(passwordGuard(inForm(s4, f4)));
// 21 file target still refused.
out.push(passwordGuard(el("INPUT", {type: "file", name: "up"})));
console.log(JSON.stringify({out, walkerDoc: walkerRoots.includes(document)}));`
	out, err := exec.Command(node, "-e", harness).CombinedOutput()
	if err != nil {
		t.Fatalf("execute credscan384 in node: %v\n%s", err, out)
	}
	var got struct {
		Out       []string `json:"out"`
		WalkerDoc bool     `json:"walkerDoc"`
	}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("decode credscan384 results: %v\n%s", err, out)
	}
	if len(got.Out) != 22 {
		t.Fatalf("got %d results, want 22: %s", len(got.Out), out)
	}
	if got.WalkerDoc {
		t.Error("credential scan walked the whole document")
	}
	for idx := 0; idx <= 4; idx++ {
		if got.Out[idx] != "" {
			t.Errorf("case %d refused %q, want pass (plain search target)", idx, got.Out[idx])
		}
	}
	for idx := 5; idx < len(got.Out); idx++ {
		if got.Out[idx] == "" {
			t.Errorf("case %d passed, want credential refusal", idx)
		}
	}
}

func TestBrowserTitle384NeverWithheldExecutes(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed: cannot execute title384")
	}
	defJSON, _ := json.Marshal(browserCollectSecretsScript)
	harness := `const def = ` + string(defJSON) + `;
const nodes = [
  {tagName: "INPUT", value: "hunter2secret", isContentEditable: false,
   hasAttribute: () => false, shadowRoot: null},
  {tagName: "INPUT", value: "ab", isContentEditable: false,
   hasAttribute: () => false, shadowRoot: null}
];
global.document = {
  designMode: "off", documentElement: {},
  createTreeWalker: () => { let k = 0;
    return {nextNode: () => (k < nodes.length ? nodes[k++] : null)}; }
};
const fn = new Function("document", "NodeFilter",
  def + "; return collectSecrets();");
const c = fn(global.document, {SHOW_ELEMENT: 1});
console.log(JSON.stringify({
  overflow: c.overflow,
  text: c.redact("page body"),
  title: c.redactTitle384 ? c.redactTitle384("Results hunter2secret - DuckDuckGo") : null,
  plainTitle: c.redactTitle384 ? c.redactTitle384("DuckDuckGo") : null
}));`
	out, err := exec.Command(node, "-e", harness).CombinedOutput()
	if err != nil {
		t.Fatalf("execute title384 in node: %v\n%s", err, out)
	}
	var got struct {
		Overflow   bool    `json:"overflow"`
		Text       string  `json:"text"`
		Title      *string `json:"title"`
		PlainTitle *string `json:"plainTitle"`
	}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("decode title384 results: %v\n%s", err, out)
	}
	if !got.Overflow {
		t.Fatal("harness did not overflow collectSecrets (short value leg)")
	}
	if !strings.Contains(got.Text, "withheld") {
		t.Errorf("page text = %q, want withheld on overflow (unchanged)", got.Text)
	}
	if got.Title == nil || *got.Title != "Results [field value redacted] - DuckDuckGo" {
		t.Errorf("title = %v, want known secret redacted but title kept", got.Title)
	}
	if got.PlainTitle == nil || *got.PlainTitle != "DuckDuckGo" {
		t.Errorf("plain title = %v, want DuckDuckGo (never withheld)", got.PlainTitle)
	}
}
