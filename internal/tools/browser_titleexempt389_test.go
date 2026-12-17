package tools

import (
	"encoding/json"
	"os/exec"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/accessmode"
)

// r389 (Atlas 1899f10b): chain type+click PASS but title FAIL —
// the user's own typed query was redacted out of
// "<query> at DuckDuckGo". The chain final snapshot exempts
// exactly the value Orion itself typed (approval-shown) from
// TITLE redaction only. Body redaction and other field values
// in the title stay redacted; no exemption = unchanged.
func TestBrowserTitleExempt389Executes(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed: cannot execute titleexempt389")
	}
	defJSON, _ := json.Marshal(browserCollectSecretsScript)
	harness := `const def = ` + string(defJSON) + `;
const nodes = [
  {tagName: "INPUT", value: "orion browser test", isContentEditable: false,
   hasAttribute: () => false, shadowRoot: null},
  {tagName: "INPUT", value: "hunter2secret", isContentEditable: false,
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
const c = run("orion browser test");
const plain = run("");
console.log(JSON.stringify({
  title: c.redactTitle384("orion browser test at DuckDuckGo hunter2secret"),
  body: c.redact("orion browser test hunter2secret"),
  plainTitle: plain.redactTitle384("orion browser test at DuckDuckGo")
}));`
	out, err := exec.Command(node, "-e", harness).CombinedOutput()
	if err != nil {
		t.Fatalf("execute titleexempt389 in node: %v\n%s", err, out)
	}
	var got struct {
		Title      string `json:"title"`
		Body       string `json:"body"`
		PlainTitle string `json:"plainTitle"`
	}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("decode titleexempt389 results: %v\n%s", err, out)
	}
	if got.Title != "orion browser test at DuckDuckGo [field value redacted]" {
		t.Errorf("title = %q, want own query kept, other secret redacted", got.Title)
	}
	if strings.Contains(got.Body, "orion browser test") || strings.Contains(got.Body, "hunter2secret") {
		t.Errorf("body = %q, want both values still redacted", got.Body)
	}
	if got.PlainTitle != "[field value redacted] at DuckDuckGo" {
		t.Errorf("plainTitle = %q, want unchanged redaction without exemption", got.PlainTitle)
	}
	// Chain wiring: final snapshot carries the typed value as
	// the title exemption; standalone snapshot script unchanged.
	if s := browserSnapshotScriptTitleExempt389(accessmode.Default, "orion browser test"); !strings.Contains(s, `titleExempt389`) || !strings.Contains(s, `"orion browser test"`) {
		t.Errorf("exempt snapshot script missing exemption binding")
	}
	if s := browserSnapshotScriptTitleExempt389(accessmode.Default, ""); s != browserSnapshotScriptForMode(accessmode.Default) {
		t.Errorf("empty exemption must be byte-identical to standalone snapshot script")
	}
}
