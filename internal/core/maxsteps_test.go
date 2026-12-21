package core

import (
	"fmt"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/model"
)

// Card-UX fix round 1 (P2-1): PartialSummary must apply the full
// display redaction (not RedactSecrets alone) and bound its total
// size — a non-Bearer Authorization value and a ~/.ssh path
// survived, and the Tools-run line was uncapped (200 names ->
// 22,202 runes, far past Telegram's 4096 limit).

func TestPartialSummaryRedactsAuthAndCredentialPaths(t *testing.T) {
	merr := &MaxStepsError{Messages: []model.Message{
		{Role: "assistant", Content: "Tried Authorization: Token abcdefgh1234secret and read ~/.ssh/id_rsa for the key."},
		{Role: "tool", Content: "curl -H 'Authorization: Digest username=\"u\", response=\"deadbeefcafe\"' done"},
	}}
	got := merr.PartialSummary()
	for _, leak := range []string{"abcdefgh1234secret", "id_rsa", ".ssh", "deadbeefcafe"} {
		if strings.Contains(got, leak) {
			t.Fatalf("PartialSummary leaks %q:\n%s", leak, got)
		}
	}
	if !strings.Contains(got, "[redacted]") {
		t.Fatalf("PartialSummary = %q, want [redacted] markers", got)
	}
}

// Fix round 2 (P2-B): the X-Api-Key: and Authorization= header
// forms leaked through PartialSummary too — same shared leaf,
// pinned at this surface as well.
func TestPartialSummaryRedactsHeaderForms(t *testing.T) {
	merr := &MaxStepsError{Messages: []model.Message{
		{Role: "assistant", Content: "Sent X-Api-Key: abcdefgh1234secret to the API."},
		{Role: "assistant", Content: "Retried with Authorization=Token abcdefgh1234secret inline."},
	}}
	got := merr.PartialSummary()
	if strings.Contains(got, "abcdefgh1234secret") {
		t.Fatalf("PartialSummary leaks header value:\n%s", got)
	}
	if !strings.Contains(got, "[redacted]") {
		t.Fatalf("PartialSummary = %q, want [redacted] markers", got)
	}
}

// Fix round 2 (P3): capRunes returned n+1 runes (n kept plus the
// ellipsis), so a capped summary ran 3001 runes against its
// 3000 budget.
func TestCapRunesExactBound(t *testing.T) {
	got := capRunes(strings.Repeat("a", 100), 10)
	if n := len([]rune(got)); n > 10 {
		t.Fatalf("capRunes(100 runes, 10) = %d runes, want <= 10: %q", n, got)
	}
	if !strings.HasSuffix(got, "…") {
		t.Fatalf("capRunes = %q, want ellipsis marking the cut", got)
	}
	var msgs []model.Message
	for i := 0; i < 5; i++ {
		msgs = append(msgs, model.Message{
			Role:    "assistant",
			Content: fmt.Sprintf("finding %d ", i) + strings.Repeat("x", 2000),
		})
	}
	summary := (&MaxStepsError{Messages: msgs}).PartialSummary()
	if n := len([]rune(summary)); n > 3000 {
		t.Fatalf("PartialSummary = %d runes, want <= 3000", n)
	}
}

func TestPartialSummaryToolsRunBounded(t *testing.T) {
	var msgs []model.Message
	for i := 0; i < 200; i++ {
		msgs = append(msgs, model.Message{
			Role:    "assistant",
			Content: fmt.Sprintf("finding %d", i),
			ToolCalls: []model.ToolCall{
				{ID: fmt.Sprint(i), Name: fmt.Sprintf("tool_number_%03d_with_a_long_name", i)},
			},
		})
	}
	got := (&MaxStepsError{Messages: msgs}).PartialSummary()
	if n := len([]rune(got)); n > 3000 {
		t.Fatalf("PartialSummary = %d runes, want <= 3000 (wrapper + footer must fit Telegram 4096):\n%.500s", n, got)
	}
	if !strings.Contains(got, "Tools run:") {
		t.Fatalf("PartialSummary missing Tools run line:\n%s", got)
	}
	if !strings.Contains(got, "more") {
		t.Fatalf("Tools run line does not collapse the tail:\n%s", got)
	}
}

func TestPartialSummaryHugeToolNameBounded(t *testing.T) {
	huge := strings.Repeat("x", 5000)
	merr := &MaxStepsError{Messages: []model.Message{
		{Role: "assistant", Content: "finding", ToolCalls: []model.ToolCall{{ID: "1", Name: huge}}},
	}}
	got := merr.PartialSummary()
	if n := len([]rune(got)); n > 1000 {
		t.Fatalf("PartialSummary with 5000-rune tool name = %d runes, want bounded", n)
	}
	if strings.Contains(got, strings.Repeat("x", 200)) {
		t.Fatalf("huge tool name echoed unbounded:\n%.300s", got)
	}
}

func TestPartialSummaryOnlyCurrentTurn(t *testing.T) {
	msgs := []model.Message{
		{Role: "user", Content: "old q"},
		{Role: "assistant", Content: "OLD ANSWER"},
		{Role: "user", Content: "new q"},
		{Role: "assistant", Content: "new finding"},
	}
	got := (&MaxStepsError{Messages: msgs}).PartialSummary()
	if strings.Contains(got, "OLD ANSWER") {
		t.Fatalf("PartialSummary dumped previous turn: %q", got)
	}
	if !strings.Contains(got, "new finding") {
		t.Fatalf("PartialSummary missing current finding: %q", got)
	}
}
