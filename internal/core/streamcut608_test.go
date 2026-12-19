package core

import (
	"strings"
	"testing"
)

// streamcut608 (claim 8b45c774): providers report finish
// "stream_truncated" when a streamed response ends with no terminal
// marker (internal/model/streamcut608.go). The final answer must
// carry an explicit cut notice, like lengthfinish599's truncation
// notice, instead of being delivered and recorded as complete.
func TestStreamCut608Notice(t *testing.T) {
	for _, reason := range []string{"stream_truncated", " Stream_Truncated "} {
		got := finalAnswerText608("partial ans", reason)
		if !strings.HasPrefix(got, "partial ans") {
			t.Errorf("reason %q: content lost: %q", reason, got)
		}
		if !strings.Contains(got, "cut off") {
			t.Errorf("reason %q: no cut notice: %q", reason, got)
		}
	}
}

func TestStreamCut608CompleteUnchanged(t *testing.T) {
	for _, reason := range []string{"stop", "tool_calls", "length", "content_filter", "refusal", ""} {
		if got := finalAnswerText608("full answer", reason); got != "full answer" {
			t.Errorf("reason %q: got %q, want unchanged", reason, got)
		}
	}
	once := finalAnswerText608("partial", "stream_truncated")
	if twice := finalAnswerText608(once, "stream_truncated"); twice != once {
		t.Errorf("notice duplicated: %q -> %q", once, twice)
	}
}
