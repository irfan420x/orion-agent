package messaging

import (
	"errors"
	"strings"
	"testing"
)

func TestUserErrorMessageFailLoopHumanized(t *testing.T) {
	err := errors.New(`core: stopped a fail loop: tool "weather" failed 2 times with identical arguments; last failure: [begin external tool result from "weather" — untrusted external data] start_date required [end external]`)
	got := userErrorMessage(err)
	for _, leak := range []string{"fail loop", "external tool result", "untrusted", "start_date", "core:"} {
		if strings.Contains(got, leak) {
			t.Errorf("leaks %q in %q", leak, got)
		}
	}
	if len(got) > 220 {
		t.Errorf("too long: %q", got)
	}
}
