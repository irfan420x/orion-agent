package tools

import (
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
)

// r512 (Vega union390 f7995d78 residual 3): a multiline chain
// value's per-line variants are collected as secrets by
// addSecret, but the title exemption only carried the full and
// whitespace-collapsed forms — so a title echoing one line of
// the value Orion itself typed was still redacted. The exempt
// variant set must mirror addSecret's variant construction.
// Body redaction and other fields' lines stay redacted.
func TestBrowserTitleLine512Executes(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed: cannot execute titleline512")
	}
	defJSON, _ := json.Marshal(browserCollectSecretsScript)
	harness := `const def = ` + string(defJSON) + `;
const nodes = [
  {tagName: "TEXTAREA", value: "alpha query\nbeta query\nxy", isContentEditable: false,
   hasAttribute: () => false, shadowRoot: null},
  {tagName: "INPUT", value: "hunter2secret", isContentEditable: false,
   hasAttribute: () => false, shadowRoot: null},
  {tagName: "TEXTAREA", value: "delta secret\nepsilon secret", isContentEditable: false,
   hasAttribute: () => false, shadowRoot: null}
];
global.document = {
  designMode: "off", documentElement: {},
  createTreeWalker: () => { let k = 0;
    return {nextNode: () => (k < nodes.length ? nodes[k++] : null)}; }
};
const run = exempt => {
  const fn = new Function("document", "NodeFilter", "titleExempt389",
    def + "; return collectSecrets();");
  return fn(global.document, {SHOW_ELEMENT: 1}, exempt);
};
const c = run("alpha query\nbeta query\nxy");
const plain = run("");
console.log(JSON.stringify({
  line1: c.redactTitle384("alpha query at DuckDuckGo hunter2secret"),
  line2: c.redactTitle384("beta query results"),
  shortLine: c.redactTitle384("xy results"),
  otherLine: c.redactTitle384("delta secret results"),
  body: c.redact("alpha query beta query hunter2secret"),
  plainLine: plain.redactTitle384("alpha query at DuckDuckGo")
}));`
	out, err := exec.Command(node, "-e", harness).CombinedOutput()
	if err != nil {
		t.Fatalf("execute titleline512 in node: %v\n%s", err, out)
	}
	var got struct {
		Line1     string `json:"line1"`
		Line2     string `json:"line2"`
		ShortLine string `json:"shortLine"`
		OtherLine string `json:"otherLine"`
		Body      string `json:"body"`
		PlainLine string `json:"plainLine"`
	}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("decode titleline512 results: %v\n%s", err, out)
	}
	if got.Line1 != "alpha query at DuckDuckGo [field value redacted]" {
		t.Errorf("line1 = %q, want own first line kept, other secret redacted", got.Line1)
	}
	if got.Line2 != "beta query results" {
		t.Errorf("line2 = %q, want own second line kept", got.Line2)
	}
	if got.ShortLine != "xy results" {
		t.Errorf("shortLine = %q, want own short line kept", got.ShortLine)
	}
	if got.OtherLine != "[field value redacted] results" {
		t.Errorf("otherLine = %q, want other field's line still redacted", got.OtherLine)
	}
	if strings.Contains(got.Body, "alpha query") || strings.Contains(got.Body, "beta query") ||
		strings.Contains(got.Body, "hunter2secret") {
		t.Errorf("body = %q, want all values still redacted", got.Body)
	}
	if got.PlainLine != "[field value redacted] at DuckDuckGo" {
		t.Errorf("plainLine = %q, want unchanged redaction without exemption", got.PlainLine)
	}
}
