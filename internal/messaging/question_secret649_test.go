package messaging

import (
	"strings"
	"testing"
)

// r649: a secret question's answered-edit never echoes the answer
// (a one-time code must not persist via the bot's own edit);
// normal questions keep the existing echo (innocent pinned).
func TestSecretQuestion649EditHidesAnswer(t *testing.T) {
	if got := questionAnsweredEditText649("123456", false, true); strings.Contains(got, "123456") || !strings.Contains(got, "hidden") {
		t.Fatalf("secret edit = %q", got)
	}
	if got := questionAnsweredEditText649("yes please", false, false); !strings.Contains(got, "yes please") {
		t.Fatalf("normal edit changed: %q", got)
	}
}
