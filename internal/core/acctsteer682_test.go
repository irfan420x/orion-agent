package core

import (
	"strings"
	"testing"
)

// r682 wiring pin: the account steer teaches ending the chain
// with a assert_text leg instead of a separate verify call.
func TestAccountSteer682VerifyLeg(t *testing.T) {
	if !strings.Contains(accountFirstActionSteer654, "assert_text") {
		t.Errorf("steer does not teach assert_text leg: %s", accountFirstActionSteer654)
	}
}
