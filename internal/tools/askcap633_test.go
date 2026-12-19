package tools

import (
	"encoding/json"
	"math"
	"testing"
	"time"
)

// askcap633: timeout_seconds must clamp in seconds BEFORE converting
// to a Duration. Converting first overflows int64 nanoseconds for
// |seconds| > ~9.22e9 and wraps sign, so a huge requested wait
// landed on MinQuestionTimeout (10s) instead of MaxQuestionTimeout
// (30m), and a huge negative landed on Max instead of Min.
func TestAskUserQuestionTimeoutOverflowClamp633(t *testing.T) {
	cases := []struct {
		seconds int
		want    time.Duration
	}{
		{10_000_000_000, MaxQuestionTimeout},
		{math.MaxInt, MaxQuestionTimeout},
		{-10_000_000_000, MinQuestionTimeout},
		{math.MinInt, MinQuestionTimeout},
	}
	for _, tc := range cases {
		fake := &recordingAsker{answer: "A", source: "typed", optionIndex: -1}
		reg := askRegistry(fake.ask)
		args, _ := json.Marshal(map[string]any{"question": "Q?", "timeout_seconds": tc.seconds})
		if _, err := reg.Execute(askCtx(), "ask_user_question", args); err != nil {
			t.Fatalf("timeout_seconds=%d: %v", tc.seconds, err)
		}
		if fake.timeout != tc.want {
			t.Errorf("timeout_seconds=%d: asker timeout = %v, want %v", tc.seconds, fake.timeout, tc.want)
		}
	}
}
