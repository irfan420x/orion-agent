package tools

import (
	"strings"
	"testing"
)

// r354b: sanitizeSessionField mapped only C0/DEL controls, so
// Unicode line/paragraph separators and bidi controls in
// page-controlled strings (title, dialog, realm, exception,
// protocol error) reached the model intact: U+2028/U+2029
// render as line breaks (fake result lines) and U+202E etc.
// visually reorder evidence text (Trojan-Source class).
func TestBrowserUniCtrl354bSeparatorsAndBidiSpaced(t *testing.T) {
	hostile := []rune{'\u2028', '\u2029', '\u202a', '\u202b', '\u202c', '\u202d', '\u202e', '\u2066', '\u2067', '\u2068', '\u2069', '\u200e', '\u200f', '\u061c'}
	for _, r := range hostile {
		got := sanitizeSessionField("ok"+string(r)+"FAKE result line", 200)
		if strings.ContainsRune(got, r) {
			t.Fatalf("U+%04X survived sanitize: %q", r, got)
		}
		if got != "ok FAKE result line" {
			t.Fatalf("U+%04X: got %q want spaced", r, got)
		}
	}
}

func TestBrowserUniCtrl354bInnocentByteIdentical(t *testing.T) {
	// Legit RTL letters and ZWJ/ZWNJ (Bengali/Arabic shaping)
	// must survive; innocent text byte-identical.
	for _, s := range []string{
		"ঢাকা সংবাদ",
		"ক্ষ\u200dত্রিয়", // ZWJ conjunct
		"می\u200cخواهم",   // ZWNJ
		"عنوان الصفحة",
		"plain title (2026)",
	} {
		if got := sanitizeSessionField(s, 200); got != s {
			t.Fatalf("innocent %q changed to %q", s, got)
		}
	}
	// Existing C0/DEL + cap behaviour unchanged.
	if got := sanitizeSessionField("a\nb\x1b[31mc", 200); got != "a b [31mc" {
		t.Fatalf("C0 behaviour changed: %q", got)
	}
	if got := sanitizeSessionField(strings.Repeat("x", 300), 200); len([]rune(got)) != 201 {
		t.Fatalf("cap changed: %d runes", len([]rune(got)))
	}
}
