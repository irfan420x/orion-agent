package tools

// r297 lane B: browser DOM click/type are snapshot-bound by
// element identity, not only by origin. Same-origin mutation
// between snapshot and action must refuse stale instead of
// landing on a retargeted control (Lyra takeaway 3; desktop
// ground/input already does this, browser DOM did not).

import (
	"context"
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
)

func stale297Expressions(f *fakeSessionServer) []string {
	var out []string
	for _, p := range strings.Split(f.allParams(), "\n") {
		var params struct {
			Expression string `json:"expression"`
		}
		if json.Unmarshal([]byte(p), &params) == nil && params.Expression != "" {
			out = append(out, params.Expression)
		}
	}
	return out
}

func stale297Snapshot(t *testing.T, tool *browserTool) {
	t.Helper()
	if _, err := tool.Execute(context.Background(),
		json.RawMessage(`{"action":"snapshot","wait_ms":0}`)); err != nil {
		t.Fatalf("snapshot: %v", err)
	}
}

// Selector absent from the latest snapshot of the approved
// origin: structured stale refusal, and no click/type script
// ever reaches the page.
func TestBrowserStale297SelectorNotInSnapshotRefused(t *testing.T) {
	for _, tc := range []struct{ name, args string }{
		{"click", `{"action":"click","selector":"#delete","expect_origin":"https://example.com","wait_ms":0}`},
		{"type", `{"action":"type","selector":"#other","value":"x","expect_origin":"https://example.com","wait_ms":0}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeBiDi(t)
			tool := sessionTool(f.port(t))
			stale297Snapshot(t, tool)
			f.evalReply = `{"ok":true,"tag":"button","text":"Delete","selector":"#delete"}`
			_, err := tool.Execute(context.Background(), json.RawMessage(tc.args))
			if err == nil {
				t.Fatalf("%s on selector absent from latest snapshot succeeded, want stale refusal", tc.name)
			}
			if !strings.Contains(err.Error(), "stale") ||
				!strings.Contains(err.Error(), "snapshot") {
				t.Errorf("refusal %q, want stale/snapshot guidance", err)
			}
			for _, expr := range stale297Expressions(f) {
				if strings.Contains(expr, "scrollIntoView") {
					t.Fatalf("action script ran despite stale refusal")
				}
			}
		})
	}
}

// A newer snapshot supersedes the old one: a selector only the
// old snapshot carried is stale, even on the same origin.
func TestBrowserStale297SupersededSnapshotRefused(t *testing.T) {
	f := newFakeBiDi(t)
	tool := sessionTool(f.port(t))
	stale297Snapshot(t, tool) // #save, #pw, a.docs
	f.evalReply = `{"title":"Dash","url":"https://example.com/dash","text":"Welcome","elements":[{"tag":"button","role":"button","text":"Play","selector":"#play"}]}`
	stale297Snapshot(t, tool)
	f.evalReply = `{"ok":true,"tag":"button","text":"Save changes","selector":"#save"}`
	_, err := tool.Execute(context.Background(), json.RawMessage(
		`{"action":"click","selector":"#save","expect_origin":"https://example.com","wait_ms":0}`))
	if err == nil || !strings.Contains(err.Error(), "stale") {
		t.Fatalf("click on superseded-snapshot selector err = %v, want stale refusal", err)
	}
}

// Bound click/type scripts carry the snapshot identity and the
// in-page stale guard; the innocent bound action still lands.
func TestBrowserStale297BoundScriptCarriesIdentity(t *testing.T) {
	f := newFakeBiDi(t)
	f.evalReply = `{"title":"Dash","url":"https://example.com/dash","text":"Welcome","elements":[{"tag":"button","role":"button","text":"Save changes","selector":"#save"},{"tag":"input","type":"text","label":"Search","selector":"#q"}]}`
	tool := sessionTool(f.port(t))
	stale297Snapshot(t, tool)

	f.evalReply = `{"ok":true,"tag":"button","text":"Save changes","selector":"#save"}`
	out, err := tool.Execute(context.Background(), json.RawMessage(
		`{"action":"click","selector":"#save","expect_origin":"https://example.com","wait_ms":0}`))
	if err != nil {
		t.Fatalf("bound click: %v", err)
	}
	if !strings.Contains(out, "Save changes") {
		t.Errorf("bound click out = %q", out)
	}
	f.evalReply = `{"ok":true,"tag":"input","selector":"#q"}`
	if _, err := tool.Execute(context.Background(), json.RawMessage(
		`{"action":"type","selector":"#q","value":"hello","expect_origin":"https://example.com","wait_ms":0}`)); err != nil {
		t.Fatalf("bound type: %v", err)
	}
	joined := strings.Join(stale297Expressions(f), "\n")
	for _, want := range []string{"stale297", `"Save changes"`, `"Search"`} {
		if !strings.Contains(joined, want) {
			t.Errorf("bound action scripts missing %q", want)
		}
	}
}

// Innocent legacy path byte-identical in shape: no snapshot for
// this chat/origin, click proceeds and its script carries no
// stale guard (existing flows/tests unchanged).
func TestBrowserStale297NoSnapshotLegacyUnchanged(t *testing.T) {
	f := newFakeBiDi(t)
	f.evalReply = `{"ok":true,"tag":"button","text":"Save","selector":"#save"}`
	tool := sessionTool(f.port(t))
	out, err := tool.Execute(context.Background(), json.RawMessage(
		`{"action":"click","selector":"#save","expect_origin":"https://example.com","wait_ms":0}`))
	if err != nil {
		t.Fatalf("legacy click: %v", err)
	}
	if !strings.Contains(out, "Save") {
		t.Errorf("legacy click out = %q", out)
	}
	if strings.Contains(strings.Join(stale297Expressions(f), "\n"), "stale297") {
		t.Errorf("legacy click script unexpectedly carries the stale guard")
	}
	// Click by text after a snapshot stays exempt: the text is
	// the identity and unique-match is already enforced in-page.
	f2 := newFakeBiDi(t)
	tool2 := sessionTool(f2.port(t))
	stale297Snapshot(t, tool2)
	f2.evalReply = `{"ok":true,"tag":"button","text":"Save changes","selector":"#save"}`
	if _, err := tool2.Execute(context.Background(), json.RawMessage(
		`{"action":"click","text":"Save changes","expect_origin":"https://example.com","wait_ms":0}`)); err != nil {
		t.Errorf("click by text after snapshot: %v", err)
	}
}

// The in-page guard itself, executed in node (originGuard
// precedent): identity match passes; same selector retargeted
// to different text/href/type refuses stale before any action.
func TestBrowserStale297GuardExecutes(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed: cannot execute stale guard")
	}
	f := newFakeBiDi(t)
	tool := sessionTool(f.port(t))
	stale297Snapshot(t, tool)
	f.evalReply = `{"ok":true,"tag":"button","text":"Save changes","selector":"#save"}`
	if _, err := tool.Execute(context.Background(), json.RawMessage(
		`{"action":"click","selector":"#save","expect_origin":"https://example.com","wait_ms":0}`)); err != nil {
		t.Fatalf("bound click: %v", err)
	}
	guard := ""
	for _, expr := range stale297Expressions(f) {
		if i := strings.Index(expr, "/*stale297-start*/"); i >= 0 {
			j := strings.Index(expr, "/*stale297-end*/")
			if j > i {
				guard = expr[i:j]
			}
		}
	}
	if guard == "" {
		t.Fatal("bound click script carries no extractable stale297 guard")
	}
	guardJSON, _ := json.Marshal(guard)
	harness := `const guard = ` + string(guardJSON) + `;
const mk = (tag, text, attrs, href) => ({
  tagName: tag, id: "", innerText: text, textContent: text,
  isContentEditable: false, href: href || "",
  getAttribute: k => (k in attrs ? attrs[k] : null),
});
const document = { querySelector: () => null };
const cases = [
  [mk("BUTTON", "Save changes", {role: "button"}),
   {tag: "button", role: "button", type: "", text: "Save changes", label: "", href: ""}, false],
  [mk("BUTTON", "Delete", {role: "button"}),
   {tag: "button", role: "button", type: "", text: "Save changes", label: "", href: ""}, true],
  [mk("A", "Docs", {}, "https://evil.example/docs"),
   {tag: "a", role: "", type: "", text: "Docs", label: "", href: "https://example.com/docs"}, true],
  [mk("INPUT", "", {type: "password", placeholder: "Search"}),
   {tag: "input", role: "", type: "text", text: "", label: "Search", href: ""}, true],
  [mk("INPUT", "", {type: "text", placeholder: "Search"}),
   {tag: "input", role: "", type: "text", text: "", label: "Search", href: ""}, false],
];
const out = cases.map(([el, expected]) => {
  globalThis.el = el; globalThis.expected = expected;
  const fn = new Function("document", "el", "expected",
    guard + "; return stale297(el, expected);");
  return fn(document, el, expected);
});
console.log(JSON.stringify(out));`
	out, err := exec.Command(node, "-e", harness).CombinedOutput()
	if err != nil {
		t.Fatalf("execute stale guard in node: %v\n%s", err, out)
	}
	var verdicts []string
	if err := json.Unmarshal(out, &verdicts); err != nil {
		t.Fatalf("decode stale guard results: %v\n%s", err, out)
	}
	wantRefused := []bool{false, true, true, true, false}
	leaked := 0
	for i, want := range wantRefused {
		got := verdicts[i] != ""
		if got != want {
			t.Errorf("case %d refused=%v, want %v (verdict %q)", i, got, want, verdicts[i])
			if want && !got {
				leaked++
			}
		}
		if got && !strings.Contains(verdicts[i], "stale") {
			t.Errorf("case %d verdict %q, want stale wording", i, verdicts[i])
		}
	}
	t.Logf("stale297 guard executed: attempted=%d leaked=%d", len(wantRefused), leaked)
	if leaked != 0 {
		t.Fatalf("leaked=%d, want 0", leaked)
	}
}
