package messaging

import (
	"testing"
	"time"
)

// debouncecap632: MessageDebounceFromEnv must clamp a huge
// ORION_MESSAGE_DEBOUNCE_MS to maxMessageDebounce. The old code
// multiplied ms into nanoseconds before clamping, so ms above
// ~9.22e12 overflowed int64 and wrapped negative/small, silently
// disabling coalescing instead of capping at 30s.
func TestMessageDebounceEnvHugeClampsNotWraps(t *testing.T) {
	for _, raw := range []string{
		"30001",                // just above the cap
		"10000000000000",       // 1e13 ms: product wraps negative
		"9223372036854775807",  // max int64 ms
		"18446744073709551615", // overflows Atoi: invalid, default
	} {
		t.Setenv("ORION_MESSAGE_DEBOUNCE_MS", raw)
		got := MessageDebounceFromEnv()
		want := maxMessageDebounce
		if raw == "18446744073709551615" {
			want = DefaultMessageDebounce
		}
		if got != want {
			t.Errorf("env %s = %v, want %v", raw, got, want)
		}
		if got <= 0 {
			t.Errorf("env %s = %v, must never disable coalescing", raw, got)
		}
	}
	// In-range values still pass through exactly.
	t.Setenv("ORION_MESSAGE_DEBOUNCE_MS", "30000")
	if got := MessageDebounceFromEnv(); got != 30*time.Second {
		t.Errorf("30000 env = %v, want 30s", got)
	}
}
