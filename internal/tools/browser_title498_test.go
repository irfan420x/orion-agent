package tools

import (
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
)

// r498 (Vega lean385 item3): a short (<4 char) editable value is
// dropped by collectSecrets (overflow, body withheld) but was
// never collected, so redactTitle384 returned a title echoing it
// raw ("ab1 - DuckDuckGo"). Short/partially-dropped values are
// now title-only secrets: token-boundary redacted from the
// title, innocent substrings untouched, own-typed titleExempt389
// still kept, body withholding unchanged.
func TestBrowserTitle498ShortSecretExecutes(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed: cannot execute title498")
	}
	defJSON, _ := json.Marshal(browserCollectSecretsScript)
	harness := `const def = ` + string(defJSON) + `;
const nodes = [
  {tagName: "INPUT", value: "ab1", isContentEditable: false,
   hasAttribute: () => false, shadowRoot: null},
  {tagName: "INPUT", value: "xy9", isContentEditable: false,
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
const c = run("");
const own = run("ab1");
console.log(JSON.stringify({
  overflow: c.overflow,
  body: c.redact("page body ab1"),
  shortTitle: c.redactTitle384("ab1 - DuckDuckGo"),
  bothShort: c.redactTitle384("ab1 xy9 results"),
  innocent: c.redactTitle384("About ab1x and xab1 DuckDuckGo"),
  knownTitle: c.redactTitle384("Results hunter2secret - DuckDuckGo"),
  plainTitle: c.redactTitle384("DuckDuckGo"),
  ownTitle: own.redactTitle384("ab1 at DuckDuckGo xy9")
}));`
	out, err := exec.Command(node, "-e", harness).CombinedOutput()
	if err != nil {
		t.Fatalf("execute title498 in node: %v\n%s", err, out)
	}
	var got struct {
		Overflow   bool   `json:"overflow"`
		Body       string `json:"body"`
		ShortTitle string `json:"shortTitle"`
		BothShort  string `json:"bothShort"`
		Innocent   string `json:"innocent"`
		KnownTitle string `json:"knownTitle"`
		PlainTitle string `json:"plainTitle"`
		OwnTitle   string `json:"ownTitle"`
	}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("decode title498 results: %v\n%s", err, out)
	}
	if !got.Overflow || !strings.Contains(got.Body, "withheld") {
		t.Errorf("overflow=%v body=%q, want overflow + withheld body (unchanged)", got.Overflow, got.Body)
	}
	if got.ShortTitle != "[field value redacted] - DuckDuckGo" {
		t.Errorf("shortTitle = %q, want short secret redacted, title kept", got.ShortTitle)
	}
	if got.BothShort != "[field value redacted] [field value redacted] results" {
		t.Errorf("bothShort = %q, want both short secrets redacted", got.BothShort)
	}
	if got.Innocent != "About ab1x and xab1 DuckDuckGo" {
		t.Errorf("innocent = %q, want substring occurrences untouched", got.Innocent)
	}
	if got.KnownTitle != "Results [field value redacted] - DuckDuckGo" {
		t.Errorf("knownTitle = %q, want known secret redacted (unchanged)", got.KnownTitle)
	}
	if got.PlainTitle != "DuckDuckGo" {
		t.Errorf("plainTitle = %q, want DuckDuckGo kept", got.PlainTitle)
	}
	if got.OwnTitle != "ab1 at DuckDuckGo [field value redacted]" {
		t.Errorf("ownTitle = %q, want own-typed short value kept, other short redacted", got.OwnTitle)
	}
}
