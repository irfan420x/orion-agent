package tools

import (
	"errors"
	"strings"
	"testing"
	"unicode/utf8"
)

// r357: autoErrLine is the shaping point for every auto-ladder leg
// error; browser-supplied control/bidi runes must not survive into
// the model context, and the cap must not split a multi-byte rune.
func TestBrowserAutoErrLine357ShapesControlsAndRunes(t *testing.T) {
	// Innocent short ASCII: byte-identical to the legacy shaping.
	if got := autoErrLine(errors.New("connection refused")); got != "connection refused" {
		t.Fatalf("innocent = %q", got)
	}
	// Newlines still flatten to spaces.
	if got := autoErrLine(errors.New("line one\nline two\r\nline three")); got != "line one line two  line three" {
		t.Fatalf("flatten = %q", got)
	}
	// ANSI escape, C0 controls, DEL and bidi override are shaped out.
	got := autoErrLine(errors.New("fail\x1b[31mRED\x1b[0m\x00\x07\x7f\u202eevil"))
	for _, bad := range []string{"\x1b", "\x00", "\x07", "\x7f", "\u202e"} {
		if strings.Contains(got, bad) {
			t.Fatalf("control %q survived in %q", bad, got)
		}
	}
	if !strings.Contains(got, "RED") || !strings.Contains(got, "evil") {
		t.Fatalf("visible text lost: %q", got)
	}
	// Long multi-byte text: capped at 240 runes + ellipsis, valid UTF-8.
	long := strings.Repeat("বাংলা", 100) // 500 runes
	got = autoErrLine(errors.New(long))
	if !utf8.ValidString(got) {
		t.Fatalf("invalid UTF-8 after cap: %q", got)
	}
	if n := utf8.RuneCountInString(got); n != 241 { // 240 + ellipsis
		t.Fatalf("rune count = %d, want 241 (%q)", n, got)
	}
	if !strings.HasSuffix(got, "…") {
		t.Fatalf("missing ellipsis: %q", got)
	}
	// Long ASCII keeps the legacy 240 + ellipsis shape.
	got = autoErrLine(errors.New(strings.Repeat("a", 300)))
	if got != strings.Repeat("a", 240)+"…" {
		t.Fatalf("ascii cap = %q", got)
	}
}
