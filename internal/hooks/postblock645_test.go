package hooks

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// postblock645: the protocol honours a JSON {"decision":"block"}
// even on exit 0 (PreToolUse blocks, Stop warns loudly), and a
// PostToolUse exit 2 is continue-with-warning. A PostToolUse hook
// blocking via JSON decision on exit 0 must warn the same way —
// the tool already ran, but the operator must learn it objected.
func TestPostToolUseExitZeroJSONBlockWarns645(t *testing.T) {
	dir := t.TempDir()
	writeHook(t, dir, EventPostToolUse, "block.sh", `echo '{"decision":"block","reason":"too late"}'; exit 0`)
	b := NewBus(dir)
	w := b.PostToolUse(context.Background(), "calculator", json.RawMessage(`{}`), "42")
	if w == "" {
		t.Fatal("post hook exit 0 + decision=block returned no warning; block silently swallowed")
	}
	if !strings.Contains(w, "block.sh") || !strings.Contains(w, "nothing to block") {
		t.Errorf("warning = %q, want hook named with nothing-to-block note", w)
	}
}

// Innocents pinned: clean continue / no decision stay silent,
// unknown decision still warns as unknown, exit 2 still warns.
func TestPostToolUseInnocents645(t *testing.T) {
	cases := []struct {
		name string
		body string
		want string // substring; "" means silent
	}{
		{"continue", `echo '{"decision":"continue"}'; exit 0`, ""},
		{"no-decision", `echo '{"status":"ok"}'; exit 0`, ""},
		{"plain", `exit 0`, ""},
		{"unknown", `echo '{"decision":"maybe"}'; exit 0`, "unknown decision"},
		{"exit2", `exit 2`, "nothing to block"},
		{"block-case", `echo '{"decision":"Block"}'; exit 0`, "nothing to block"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeHook(t, dir, EventPostToolUse, "post.sh", tc.body)
			b := NewBus(dir)
			w := b.PostToolUse(context.Background(), "calculator", json.RawMessage(`{}`), "42")
			if tc.want == "" && w != "" {
				t.Errorf("warning = %q, want silent", w)
			}
			if tc.want != "" && !strings.Contains(w, tc.want) {
				t.Errorf("warning = %q, want substring %q", w, tc.want)
			}
		})
	}
}
