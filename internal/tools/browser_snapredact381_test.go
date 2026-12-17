package tools

// r381 lane B: snapshot redaction must not hide the search box
// (Atlas c62b498d: DDG click+type, snapshot redacted too many
// editable fields, search textarea unactionable). collectSecrets
// overflow fail-closes page text — correct — but the snapshot
// script also blanked selector and withheld role/type/label for
// EVERY element, including a provably non-sensitive search/text
// field. On overflow only, such a field keeps a value-free
// selector + derived role + whitelisted type; label/text/value
// stay withheld, sensitive fields stay fully withheld, and the
// non-overflow path is byte-identical.

import (
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
)

func TestBrowserSnapRedact381ScriptCarriesSafeSearch(t *testing.T) {
	snap := browserSnapshotScript
	i := strings.Index(snap, "/*snapredact381-start*/")
	j := strings.Index(snap, "/*snapredact381-end*/")
	if i < 0 || j <= i {
		t.Fatal("snapshot script carries no extractable snapredact381 def")
	}
	// The safe reveal is overflow-only: the elements loop must
	// gate it on overflow so innocent snapshots are unchanged.
	if !strings.Contains(snap, "overflow ? safeSearch381(el) : null") {
		t.Error("safeSearch381 not gated on overflow in snapshot elements loop")
	}
	// Withheld text/title path must survive untouched.
	if !strings.Contains(snap, "const text = overflow ? withheld") {
		t.Error("overflow page-text withhold removed")
	}
	if strings.Contains(snap, "el.value") && strings.Index(snap, "el.value") > i && strings.Index(snap, "el.value") < j {
		t.Error("snapredact381 def reads el.value; values must never be echoed")
	}
}

func TestBrowserSnapRedact381Executes(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed: cannot execute snapredact381")
	}
	snap := browserSnapshotScript
	i := strings.Index(snap, "/*snapredact381-start*/")
	j := strings.Index(snap, "/*snapredact381-end*/")
	if i < 0 || j <= i {
		t.Fatal("snapshot script carries no extractable snapredact381 def")
	}
	defJSON, _ := json.Marshal(snap[i:j])
	harness := `const def = ` + string(defJSON) + `;
const esc = id => id;
let nameHits = 1;
global.document = {querySelectorAll: sel => ({length: nameHits})};
const fn = new Function("esc", "document",
  def + "; return {safeSearch381, safeSel381};");
const {safeSearch381, safeSel381} = fn(esc, global.document);
const el = (tag, attrs) => ({tagName: tag, nodeType: 1, parentElement: null,
  getAttribute: n => (attrs && attrs[n] !== undefined ? attrs[n] : null)});
const out = [];
out.push(safeSearch381(el("TEXTAREA", {name: "q", placeholder: "Search"})));   // DDG box
out.push(safeSearch381(el("INPUT", {type: "search", name: "q"})));
out.push(safeSearch381(el("INPUT", {name: "query"})));                        // no type = text
out.push(safeSearch381(el("INPUT", {type: "text", name: "q", role: "searchbox"})));
out.push(safeSearch381(el("INPUT", {type: "password", name: "q"})));          // sensitive type
out.push(safeSearch381(el("INPUT", {type: "email", name: "q"})));
out.push(safeSearch381(el("INPUT", {type: "text", name: "otp_code"})));       // sensitive hint
out.push(safeSearch381(el("INPUT", {type: "text", name: "q", autocomplete: "one-time-code"})));
out.push(safeSearch381(el("INPUT", {type: "text", name: "card_number"})));
out.push(safeSearch381(el("TEXTAREA", {name: "password_hint"})));
out.push(safeSearch381(el("SELECT", {name: "q"})));                           // not search/text
out.push(safeSearch381(el("DIV", {name: "q", contenteditable: ""})));
out.push(safeSearch381(el("INPUT", {type: "hidden", name: "q"})));
out.push(safeSearch381(el("INPUT", {type: "checkbox", name: "q"})));
out.push(safeSel381(el("TEXTAREA", {name: "q"})));                            // unique name
nameHits = 2;
out.push(safeSel381(el("TEXTAREA", {name: "q"})));                            // dup name -> structural
out.push(safeSel381(el("INPUT", {type: "search", name: "a b\"c"})));          // unsafe name -> structural
console.log(JSON.stringify(out));`
	out, err := exec.Command(node, "-e", harness).CombinedOutput()
	if err != nil {
		t.Fatalf("execute snapredact381 in node: %v\n%s", err, out)
	}
	var got []any
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("decode snapredact381 results: %v\n%s", err, out)
	}
	if len(got) != 17 {
		t.Fatalf("got %d results, want 17: %s", len(got), out)
	}
	role := func(idx int) string {
		m, ok := got[idx].(map[string]any)
		if !ok {
			return ""
		}
		r, _ := m["role"].(string)
		return r
	}
	if role(0) != "searchbox" && role(0) != "textbox" {
		t.Errorf("DDG textarea name=q role = %q, want searchbox/textbox (got %v)", role(0), got[0])
	}
	if role(1) != "searchbox" {
		t.Errorf("input type=search role = %q, want searchbox", role(1))
	}
	if role(2) == "" || role(3) != "searchbox" {
		t.Errorf("text inputs not safe: [2]=%v [3]=%v", got[2], got[3])
	}
	for idx := 4; idx <= 13; idx++ {
		if got[idx] != nil {
			t.Errorf("case %d = %v, want null (sensitive/non-search stays withheld)", idx, got[idx])
		}
	}
	if got[14] != "textarea[name=q]" {
		t.Errorf("unique name selector = %v, want textarea[name=q]", got[14])
	}
	if s, _ := got[15].(string); s == "" || strings.Contains(s, "[name=") || strings.Contains(s, "#") {
		t.Errorf("dup name selector = %v, want structural no-id path", got[15])
	}
	if s, _ := got[16].(string); s == "" || strings.Contains(s, "a b") {
		t.Errorf("unsafe name selector = %v, want structural path without raw name", got[16])
	}
}
