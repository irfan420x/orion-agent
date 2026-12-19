package core

import (
	"strings"
	"testing"
)

// r610 lane A emptylength610: an empty length-truncated final answer
// (reasoning ate the output budget) yields the truncation notice
// alone — no leading blank lines — mirroring filterfinish602's empty
// handling, so core's empty guard can exempt it like a filtered finish.
func TestEmptyLength610NoticeAlone(t *testing.T) {
	for _, content := range []string{"", "  \n "} {
		got := finalAnswerText599(content, "length")
		if !strings.Contains(got, "truncated") {
			t.Errorf("content %q: no truncation notice: %q", content, got)
		}
		if strings.HasPrefix(got, "\n") || strings.HasPrefix(got, " ") {
			t.Errorf("content %q: notice alone must not lead with blank lines: %q", content, got)
		}
	}
	if !isLengthFinish599("length") || isLengthFinish599("stop") {
		t.Error("isLengthFinish599 classification broken")
	}
}
