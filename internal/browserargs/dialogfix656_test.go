package browserargs

import "testing"

// r656 (Vega fix 2): whitespace-only dialog text renders as ""
// on the approval card yet substring-matched any spaced confirm;
// refuse it at parse so the card shows exactly what executes.
func TestDialogFix656WhitespaceTextRefused(t *testing.T) {
	for _, text := range []string{" ", "   ", "\t"} {
		raw := []byte(`{"action":"accept_dialog","expect_origin":"https://example.com","text":"` + text + `"}`)
		if _, err := Parse(raw); err == nil {
			t.Fatalf("whitespace-only text %q must be refused", text)
		}
	}
}
