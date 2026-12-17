package tools

// r325 lane B: readback309 line-ending normalization.
// A textarea value IDL normalizes CRLF/CR to LF on set, so a
// perfectly landed multi-line type read back byte-different and
// reported verified=no (false negative: snapshot probe / blind
// re-type). Normalize both sides; genuine transforms (stripped
// newlines, trailing-newline gain/loss, content change) must
// still report verified=no.

import (
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
)

func TestBrowserReadback325bLineEndings(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed: cannot execute readback309")
	}
	s := browserTypeScript("#q", "x", "https://example.com")
	i := strings.Index(s, "/*readback309-start*/")
	j := strings.Index(s, "/*readback309-end*/")
	if i < 0 || j <= i {
		t.Fatal("type script carries no extractable readback309 def")
	}
	defJSON, _ := json.Marshal(s[i:j])
	harness := `const def = ` + string(defJSON) + `;
const labeledControl = el => el.control || null;
const fn = new Function("labeledControl",
  def + "; return {readback309};");
const {readback309} = fn(labeledControl);
const out = [];
// Textarea landing: typed CRLF + lone CR, held normalized to LF.
out.push(readback309({value: "a\nb\nc"}, "a\r\nb\rc"));
// ContentEditable holding CRLF vs typed LF: same lines.
out.push(readback309({isContentEditable: true, textContent: "a\r\nb"}, "a\nb"));
// Single-line input stripped the newline: genuine transform.
out.push(readback309({value: "ab"}, "a\r\nb"));
// Trailing newline lost / gained: still a mismatch.
out.push(readback309({value: "a"}, "a\r\n"));
out.push(readback309({value: "a\n"}, "a"));
// Double line break preserved through normalization.
out.push(readback309({value: "a\n\nb"}, "a\r\n\r\nb"));
// Content transform still caught.
out.push(readback309({value: "A\nB"}, "a\r\nb"));
console.log(JSON.stringify(out));`
	out, err := exec.Command(node, "-e", harness).CombinedOutput()
	if err != nil {
		t.Fatalf("execute readback309 in node: %v\n%s", err, out)
	}
	var got []map[string]any
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("decode readback results: %v\n%s", err, out)
	}
	want := []map[string]any{
		{"verified": true, "held": 5.0, "expected": 5.0},
		{"verified": true, "held": 3.0, "expected": 3.0},
		{"verified": false, "held": 2.0, "expected": 3.0},
		{"verified": false, "held": 1.0, "expected": 2.0},
		{"verified": false, "held": 2.0, "expected": 1.0},
		{"verified": true, "held": 4.0, "expected": 4.0},
		{"verified": false, "held": 3.0, "expected": 3.0},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d verdicts %v, want %d", len(got), got, len(want))
	}
	for k, w := range want {
		for key, v := range w {
			if got[k][key] != v {
				t.Errorf("case %d %s = %v, want %v (full %v)", k, key, got[k][key], v, got[k])
			}
		}
	}
}
