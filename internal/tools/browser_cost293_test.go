package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// browser-cost-293: an exact deferred-tool name query (the form
// the tool_search catalog instructs) must reveal ONLY that tool.
// Substring-matching the name against other tools' descriptions
// dragged browser+input into a launch reveal: a 3073-token search
// result and 3149 tokens of definitions on every later call, for
// a task that only opens Downloads. Purpose-phrase discovery
// stays multi-match.
func TestToolSearchExactNameRevealsOnlyThatTool293(t *testing.T) {
	reg := fullTestRegistry(t)
	for _, q := range []string{"launch", " Launch ", "screenshot", "ground"} {
		found := reg.SearchDeferred(q, 5)
		names := toolNames(found)
		want := strings.ToLower(strings.TrimSpace(q))
		if len(names) != 1 || names[0] != want {
			t.Errorf("SearchDeferred(%q) = %v, want exactly [%s]", q, names, want)
		}
	}
	// Innocent behavior preserved: a purpose phrase still
	// discovers its tool. r1203 precision: single-word
	// description hits no longer drag extra tools along, so
	// "open folder" now reveals exactly launch.
	found := reg.SearchDeferred("open folder", 5)
	names := toolNames(found)
	if len(names) != 1 || names[0] != "launch" {
		t.Errorf("SearchDeferred(open folder) = %v, want exactly [launch]", names)
	}
	// The Execute payload for an exact name carries one schema,
	// not the dragged-along tools'.
	tool, ok := reg.Get("tool_search")
	if !ok {
		t.Fatal("tool_search not registered")
	}
	out, err := tool.Execute(context.Background(), json.RawMessage(`{"query":"launch"}`))
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if first := strings.SplitN(out, "\n", 2)[0]; first != "REVEALED: launch" {
		t.Errorf("first line = %q, want %q", first, "REVEALED: launch")
	}
	if len(out) > 3000 {
		t.Errorf("exact-name result = %d chars, want one tool's schema only (<3000)", len(out))
	}
}
