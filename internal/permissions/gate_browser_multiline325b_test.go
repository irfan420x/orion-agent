package permissions

// r325b: the approval card must show a multi-line type value
// exactly but safely: %q escapes LF/TAB visibly, so no raw
// newline can fake card lines and "a\nb" cannot read as "a b".
// Leading/trailing whitespace in the value is part of what will
// be typed and must not be trimmed off the card.

import (
	"strings"
	"testing"
)

func TestGateBrowserSummaryMultiline325b(t *testing.T) {
	s := browserSummary(`{"action":"type","selector":"#msg","value":"line one\nline two\tend\n","expect_origin":"https://example.com"}`)
	if strings.Contains(s, "\n") || strings.Contains(s, "\t") {
		t.Errorf("card carries raw control characters: %q", s)
	}
	if !strings.Contains(s, `value="line one\nline two\tend\n"`) {
		t.Errorf("card must show escaped exact value, got %q", s)
	}
	if strings.Index(s, "https://example.com") > strings.Index(s, "line one") {
		t.Errorf("origin must precede value on card: %q", s)
	}
	// Distinct values must not collapse to one card rendering.
	space := browserSummary(`{"action":"type","selector":"#msg","value":"a b","expect_origin":"https://example.com"}`)
	newline := browserSummary(`{"action":"type","selector":"#msg","value":"a\nb","expect_origin":"https://example.com"}`)
	if space == newline {
		t.Errorf("space and newline values render identically: %q", space)
	}
}
