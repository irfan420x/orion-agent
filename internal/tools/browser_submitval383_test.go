package tools

// r383 lane A: click-by-text must see the authored caption of
// <input type=submit|button|reset value="Search">. Chain click
// (oneturn379b) clicks by text only, and find labelOf / snapshot
// label / describe all treated every INPUT as editable, so the
// value caption was invisible and unclickable. caption383 reads
// getAttribute("value") for those three types only — never the
// el.value property, never text/search/password field values.

import (
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
)

func TestBrowserSubmitVal383Wiring(t *testing.T) {
	for name, s := range map[string]string{
		"snapshot": browserSnapshotScript,
		"find":     browserFindScript,
	} {
		if !strings.Contains(s, "/*submitval383-start*/") ||
			!strings.Contains(s, "caption383(el)") {
			t.Errorf("%s script does not carry caption383 wiring", name)
		}
	}
	if strings.Contains(browserFindScript, ".value") &&
		strings.Contains(browserFindScript, "caption383 = el =>") {
		i := strings.Index(browserFindScript, "/*submitval383-start*/")
		j := strings.Index(browserFindScript, "/*submitval383-end*/")
		if i >= 0 && j > i && strings.Contains(browserFindScript[i:j], "el.value") {
			t.Error("caption383 reads el.value property; authored attribute only")
		}
	}
	// Click script still runs guards after find306.
	click := browserClickScript("", "Search", "https://duckduckgo.com")
	fi := strings.Index(click, "find306(")
	if fi < 0 || strings.Index(click, "passwordGuard(found.el)") < fi ||
		strings.Index(click, "gate306(found.el)") < fi {
		t.Fatal("password/gate legs must run after find306")
	}
}

func TestBrowserSubmitVal383Executes(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed: cannot execute submitval383")
	}
	s := browserFindScript
	i := strings.Index(s, "/*submitval383-start*/")
	j := strings.Index(s, "/*submitval383-end*/")
	if i < 0 || j <= i {
		t.Fatal("find script carries no extractable submitval383 def")
	}
	defJSON, _ := json.Marshal(s[i:j])
	harness := `const def = ` + string(defJSON) + `;
const fn = new Function(def + "; return caption383;");
const caption383 = fn();
const mk = (tag, attrs) => ({tagName: tag,
  getAttribute: n => (n in attrs ? attrs[n] : null)});
const out = [];
out.push(JSON.stringify(caption383(mk("INPUT", {type: "submit", value: "Search"}))));
out.push(JSON.stringify(caption383(mk("INPUT", {type: "button", value: "Go"}))));
out.push(JSON.stringify(caption383(mk("INPUT", {type: "reset", value: "Clear"}))));
out.push(JSON.stringify(caption383(mk("INPUT", {type: "SUBMIT", value: "Search"}))));
// Innocent / sensitive: never leak field values.
out.push(JSON.stringify(caption383(mk("INPUT", {type: "text", value: "secret typed"}))));
out.push(JSON.stringify(caption383(mk("INPUT", {type: "search", value: "query"}))));
out.push(JSON.stringify(caption383(mk("INPUT", {type: "password", value: "hunter2"}))));
out.push(JSON.stringify(caption383(mk("INPUT", {value: "no type"}))));
out.push(JSON.stringify(caption383(mk("BUTTON", {type: "submit", value: "Search"}))));
out.push(JSON.stringify(caption383(mk("INPUT", {type: "submit"}))));
console.log(out.join("\n"));`
	cmd := exec.Command(node, "-e", harness)
	b, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("node harness: %v\n%s", err, b)
	}
	want := []string{`"Search"`, `"Go"`, `"Clear"`, `"Search"`,
		`""`, `""`, `""`, `""`, `""`, `""`}
	got := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(got) != len(want) {
		t.Fatalf("got %d lines %q", len(got), got)
	}
	for k := range want {
		if got[k] != want[k] {
			t.Errorf("case %d: got %s want %s", k, got[k], want[k])
		}
	}
}
