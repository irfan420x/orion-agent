package core

import (
	"strings"
	"testing"
)

// lengthfinish599: providers report finish_reason "length"
// (OpenAI-compatible, Ollama DoneReason, Anthropic max_tokens mapped
// to "length") when the output limit cut the answer off. The loop
// never read FinishReason, so a truncated final answer was delivered
// and recorded as if complete.
func TestLengthFinish599TruncatedNotice(t *testing.T) {
	for _, reason := range []string{"length", "max_tokens", " Length "} {
		got := finalAnswerText599("partial ans", reason)
		if !strings.HasPrefix(got, "partial ans") {
			t.Errorf("reason %q: content lost: %q", reason, got)
		}
		if !strings.Contains(got, "truncated") {
			t.Errorf("reason %q: no truncation notice: %q", reason, got)
		}
	}
}

func TestLengthFinish599CompleteUnchanged(t *testing.T) {
	for _, reason := range []string{"stop", "tool_calls", "end_turn", "", "content_filter"} {
		if got := finalAnswerText599("full answer", reason); got != "full answer" {
			t.Errorf("reason %q: got %q, want unchanged", reason, got)
		}
	}
	// Notice is appended once, never duplicated on re-entry.
	once := finalAnswerText599("partial", "length")
	if twice := finalAnswerText599(once, "length"); twice != once {
		t.Errorf("notice duplicated: %q -> %q", once, twice)
	}
}
