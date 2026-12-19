package core

import (
	"strings"
	"testing"
)

// filterfinish602: providers stop a response for safety with
// finish_reason "content_filter" (OpenAI-compatible, passed through
// verbatim) or stop_reason "refusal" (Anthropic, passed through by
// mapAnthropicStopReason's default branch). Core only handled
// "length" (lengthfinish599), so a filtered/refused final answer
// was delivered and recorded as if complete, and an empty filtered
// answer hit the generic empty-response error.
func TestFilterFinish602NoticeAppended(t *testing.T) {
	for _, reason := range []string{"content_filter", "refusal", " Content_Filter ", "REFUSAL"} {
		got := finalAnswerText602("partial ans", reason)
		if !strings.HasPrefix(got, "partial ans") {
			t.Errorf("reason %q: content lost: %q", reason, got)
		}
		if !strings.Contains(got, "safety filter") {
			t.Errorf("reason %q: no filter notice: %q", reason, got)
		}
		if !isFilteredFinish602(reason) {
			t.Errorf("reason %q: isFilteredFinish602 = false", reason)
		}
	}
}

func TestFilterFinish602EmptyContentYieldsNoticeAlone(t *testing.T) {
	for _, content := range []string{"", "  \n "} {
		got := finalAnswerText602(content, "content_filter")
		if strings.TrimSpace(got) == "" {
			t.Errorf("content %q: got empty, want notice alone", content)
		}
		if !strings.Contains(got, "safety filter") {
			t.Errorf("content %q: no filter notice: %q", content, got)
		}
		if strings.HasPrefix(got, "\n") {
			t.Errorf("content %q: notice alone must not lead with blank lines: %q", content, got)
		}
	}
}

func TestFilterFinish602OtherReasonsUnchanged(t *testing.T) {
	// "length" stays owned by lengthfinish599; complete finishes
	// pass through byte-identical.
	for _, reason := range []string{"stop", "tool_calls", "end_turn", "", "length", "max_tokens"} {
		if got := finalAnswerText602("full answer", reason); got != "full answer" {
			t.Errorf("reason %q: got %q, want unchanged", reason, got)
		}
		if isFilteredFinish602(reason) {
			t.Errorf("reason %q: isFilteredFinish602 = true", reason)
		}
	}
	// Notice is appended once, never duplicated on re-entry.
	once := finalAnswerText602("partial", "refusal")
	if twice := finalAnswerText602(once, "refusal"); twice != once {
		t.Errorf("notice duplicated: %q -> %q", once, twice)
	}
}
