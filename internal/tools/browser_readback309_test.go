package tools

// r309 lane B: DOM type/click effect read-back verdict
// (Lyra 9c5e58cf: verdict in the action result). Type returned
// ok:true unconditionally — a <select> with no matching option,
// a sanitised number input or a framework revert landed nothing
// and the model submitted/probed blind. Click on checkbox/radio
// carried no checked state. Compare inside the page, lengths
// and booleans only — the value never comes back.

import (
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
)

func TestBrowserReadback309ScriptsCarryVerdict(t *testing.T) {
	click := browserClickScript("#agree", "", "https://example.com")
	typ := browserTypeScript("#q", "x", "https://example.com")
	for name, s := range map[string]string{"click": click, "type": typ} {
		if !strings.Contains(s, "/*readback309-start*/") ||
			!strings.Contains(s, "/*readback309-end*/") {
			t.Errorf("%s script lacks readback309 def", name)
		}
	}
	// Read-back runs after the act, same JS turn.
	if strings.Index(click, "checked309(found.el)") < strings.Index(click, "found.el.click()") {
		t.Error("click checked read-back must run after click()")
	}
	rb := strings.Index(typ, "readback309(el, value)")
	ch := strings.Index(typ, `dispatchEvent(new Event("change"`)
	if rb < 0 || ch < 0 || rb < ch {
		t.Errorf("type read-back must run after change event (rb=%d change=%d)", rb, ch)
	}
	// The held value itself must never be returned.
	if strings.Contains(typ, "held: held}") || strings.Contains(typ, "held: held,") ||
		strings.Contains(typ, "value: held") {
		t.Error("type script returns the held value, lengths only")
	}
}

func TestBrowserReadback309Executes(t *testing.T) {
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
  def + "; return {readback309, checked309};");
const {readback309, checked309} = fn(labeledControl);
const out = [];
out.push(readback309({value: "hello"}, "hello"));            // landed
out.push(readback309({value: ""}, "missing-option"));        // select no match
out.push(readback309({value: "HELLO"}, "hello"));            // page transformed
out.push(readback309({isContentEditable: true, textContent: "hi"}, "hi"));
out.push(readback309({value: ""}, ""));                      // clear landed
out.push(checked309({tagName: "INPUT", getAttribute: () => "checkbox", checked: true}));
out.push(checked309({tagName: "INPUT", getAttribute: () => "radio", checked: false}));
const box = {tagName: "INPUT", getAttribute: () => "checkbox", checked: true};
out.push(checked309({tagName: "LABEL", getAttribute: () => null, control: box}));
out.push(checked309({tagName: "DIV", getAttribute: n => n === "aria-checked" ? "true" : null}));
out.push(checked309({tagName: "BUTTON", getAttribute: () => null}));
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
		{"verified": false, "held": 0.0, "expected": 14.0},
		{"verified": false, "held": 5.0, "expected": 5.0},
		{"verified": true, "held": 2.0, "expected": 2.0},
		{"verified": true, "held": 0.0, "expected": 0.0},
		{"checked": true},
		{"checked": false},
		{"checked": true},
		{"checked": true},
		{},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d verdicts %v, want %d", len(got), got, len(want))
	}
	for k, w := range want {
		if len(got[k]) != len(w) {
			t.Errorf("case %d = %v, want %v", k, got[k], w)
			continue
		}
		for key, v := range w {
			if got[k][key] != v {
				t.Errorf("case %d %s = %v, want %v", k, key, got[k][key], v)
			}
		}
	}
}

func TestBrowserReadback309Rendering(t *testing.T) {
	yes, no := true, false
	if s := browserTypeVerdict309(&yes, 5, 5); !strings.Contains(s, "verified=yes") {
		t.Errorf("landed type verdict = %q", s)
	}
	s := browserTypeVerdict309(&no, 0, 14)
	if !strings.Contains(s, "verified=no") || !strings.Contains(s, "0") ||
		!strings.Contains(s, "14") || !strings.Contains(s, "snapshot") {
		t.Errorf("mismatch type verdict = %q, want verified=no + lengths + next step", s)
	}
	if s := browserTypeVerdict309(nil, 0, 0); !strings.Contains(s, "verified=unknown") {
		t.Errorf("absent read-back verdict = %q, want verified=unknown", s)
	}
	if s := browserClickChecked309(&yes); !strings.Contains(s, "checked=true") {
		t.Errorf("checked verdict = %q", s)
	}
	if s := browserClickChecked309(&no); !strings.Contains(s, "checked=false") {
		t.Errorf("unchecked verdict = %q", s)
	}
	if s := browserClickChecked309(nil); s != "" {
		t.Errorf("non-toggle click verdict = %q, want empty", s)
	}
}
