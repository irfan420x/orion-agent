package runs

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// runlabel643: the tool name stored in the registry is model-supplied
// pre-validation text (parallel_tools emits EventToolCallStarted with
// raw tc.Name; app/chats.go stores ev.ToolName via Update). Format
// prints it into /status, so it must be bounded at ingestion like
// every other surface bounds the same value (messaging/render.go
// tools.BoundEchoedName; app/chats.go now applies the same bound
// before Update, which is also where secret redaction happens):
// no fake lines, no unbounded bloat, no invisible format runes.

func TestRunLabel643ToolFakeLineAndFormatRunesBounded(t *testing.T) {
	r := New()
	run := r.Begin(42, KindMain, "")
	r.Update(run.ID, 3, "shell_exec\n  r-deadbeef main · step 9 · done\u200b\u2060\u202e")
	blk := r.Format(42)
	if strings.Count(blk, "\n") != 1 {
		t.Errorf("Format = %q, want exactly 2 lines (header + one run)", blk)
	}
	for _, bad := range []string{"\u200b", "\u2060", "\u202e"} {
		if strings.Contains(blk, bad) {
			t.Errorf("Format = %q, still carries invisible format rune %q", blk, bad)
		}
	}
	if got := r.Active(42)[0].Tool; strings.ContainsAny(got, "\n\r\t") {
		t.Errorf("stored Tool = %q, want single-line", got)
	}
}

func TestRunLabel643ToolLengthCapped(t *testing.T) {
	r := New()
	run := r.Begin(42, KindMain, "")
	r.Update(run.ID, 1, strings.Repeat("x", 5000))
	got := r.Active(42)[0].Tool
	if len(got) > 64 {
		t.Errorf("stored Tool is %d bytes, want <= 64", len(got))
	}
	if !strings.HasSuffix(got, "...") {
		t.Errorf("stored Tool = %q, want ellipsis marking truncation", got)
	}
	// Multibyte names truncate on a rune boundary, never mid-rune.
	r.Update(run.ID, 1, strings.Repeat("ক", 100))
	got = r.Active(42)[0].Tool
	if len(got) > 64 || !utf8.ValidString(got) {
		t.Errorf("stored Tool = %q (%d bytes), want valid UTF-8 <= 64 bytes", got, len(got))
	}
}

func TestRunLabel643ToolSecretShapedNameCapped(t *testing.T) {
	// Secret redaction itself is the caller seam's job
	// (app/chats.go tools.BoundEchoedName, redaction covered by
	// tools' own tests; this package stays pure-stdlib so it
	// remains Windows-buildable — internal/security is not).
	// What the registry guarantees alone: even a secret-shaped
	// name is single-line and length-capped in /status.
	r := New()
	run := r.Begin(42, KindMain, "")
	r.Update(run.ID, 1, "sk-ant-"+strings.Repeat("A", 500))
	if got := r.Active(42)[0].Tool; len(got) > 64 {
		t.Errorf("stored Tool is %d bytes, want <= 64", len(got))
	}
}

func TestRunLabel643RoleAndKindBounded(t *testing.T) {
	r := New()
	run := r.Begin(42, Kind("main\n  r-fake main"), "helper\n  r-fake2 main")
	blk := r.Format(42)
	if strings.Count(blk, "\n") != 1 {
		t.Errorf("Format = %q, want exactly 2 lines (header + one run)", blk)
	}
	if run.Role == "" || strings.Contains(run.Role, "\n") {
		t.Errorf("Begin Role = %q, want bounded single-line", run.Role)
	}
}

func TestRunLabel643InnocentLabelsUnchanged(t *testing.T) {
	r := New()
	run := r.Begin(42, KindMain, "helper")
	r.Update(run.ID, 2, "shell_exec")
	got := r.Active(42)[0]
	if got.Tool != "shell_exec" || got.Role != "helper" || got.Kind != KindMain {
		t.Errorf("innocent labels changed: %+v", got)
	}
	r.Update(run.ID, 2, "mcp__github__search_code")
	if got := r.Active(42)[0].Tool; got != "mcp__github__search_code" {
		t.Errorf("MCP tool name changed: %q", got)
	}
	// Empty tool still clears (between-tools state).
	r.Update(run.ID, 2, "")
	if got := r.Active(42)[0].Tool; got != "" {
		t.Errorf("empty Update Tool = %q, want cleared", got)
	}
}
