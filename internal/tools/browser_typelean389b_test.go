package tools

import (
	"strings"
	"testing"
)

// r389 lane B typelean389b: type verdict prose is resent in history
// every later step. Markers (core browserrepeat310 keys on
// verified=no/unknown), lengths, and no/unknown next-step guidance
// are the operative signal; explanatory clauses are not.
func TestBrowserTypeLean389bVerdict(t *testing.T) {
	yes, no := true, false
	got := browserTypeVerdict309(&yes, 11, 11)
	if !strings.Contains(got, "verified=yes") || !strings.Contains(got, "11") {
		t.Errorf("yes verdict = %q, want verified=yes + held length", got)
	}
	if len(got) > 28 {
		t.Errorf("yes verdict = %q (%d chars), want <=28 lean", got, len(got))
	}
	got = browserTypeVerdict309(&no, 0, 11)
	for _, want := range []string{"verified=no", "0", "11", "snapshot", "do not submit"} {
		if !strings.Contains(got, want) {
			t.Errorf("no verdict = %q, want %q", got, want)
		}
	}
	if len(got) > 105 {
		t.Errorf("no verdict = %q (%d chars), want <=105 lean", got, len(got))
	}
	got = browserTypeVerdict309(nil, 0, 0)
	for _, want := range []string{"verified=unknown", "snapshot", "before submitting"} {
		if !strings.Contains(got, want) {
			t.Errorf("unknown verdict = %q, want %q", got, want)
		}
	}
	if len(got) > 65 {
		t.Errorf("unknown verdict = %q (%d chars), want <=65 lean", got, len(got))
	}
}
