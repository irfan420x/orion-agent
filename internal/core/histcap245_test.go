package core

// histcap r245 (Atlas order 24ef13be): derived history resent on
// every step is capped at a flat 4096 tokens. Saturated derived
// leg was 65536/8 = 8192 (62.4% of a call, r224); simple turns
// must stay under 25k.

import (
	"fmt"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/model"
)

func TestHistcapDerivedWindowCapped4096(t *testing.T) {
	// Saturated derived leg and anything above it: flat 4096.
	for _, maxHist := range []int{65536, 131072, 524288, 1000000} {
		if got := recentWindowBudget(maxHist); got != 4096 {
			t.Errorf("recentWindowBudget(%d) = %d, want flat cap 4096", maxHist, got)
		}
	}
	// Innocent legs byte-identical to pre-cap behaviour:
	// maxHistory <= 32768 already yielded <= 4096; floor intact.
	for maxHist, want := range map[int]int{1024: 1024, 8192: 1024, 16384: 2048, 32768: 4096} {
		if got := recentWindowBudget(maxHist); got != want {
			t.Errorf("recentWindowBudget(%d) = %d, want unchanged %d", maxHist, got, want)
		}
	}
}

func TestHistcapSaturatedWindowFits4096PairsIntact(t *testing.T) {
	// Saturated history: many tool turns, each unit ~600 tokens,
	// total far beyond the old 8192 window.
	var msgs []model.Message
	for i := 0; i < 40; i++ {
		msgs = append(msgs,
			model.Message{Role: "user", Content: fmt.Sprintf("question %d %s", i, strings.Repeat("context ", 40))},
			model.Message{Role: "assistant", ToolCalls: []model.ToolCall{{ID: fmt.Sprintf("c%d", i), Name: "file_read", Arguments: "{}"}}},
			model.Message{Role: "tool", ToolCallID: fmt.Sprintf("c%d", i), Content: strings.Repeat("bulk output word ", 120)},
			model.Message{Role: "assistant", Content: fmt.Sprintf("answer %d", i)},
		)
	}
	if total := windowTokens(msgs); total <= 8192 {
		t.Fatalf("fixture not saturated: %d tokens", total)
	}
	got := selectRecentWindow(msgs, recentWindowBudget(65536))
	if tok := windowTokens(got); tok > 4096 {
		t.Fatalf("saturated derived window = %d tokens, want <= 4096", tok)
	}
	if _, repaired := repairHistory(got); repaired != 0 {
		t.Fatalf("window needs repair (%d): tool pair split", repaired)
	}
	if got[len(got)-1].Content != "answer 39" {
		t.Fatalf("window lost most recent turn: %q", got[len(got)-1].Content)
	}
	// Oldest turns are the ones dropped, never the recent ones.
	for _, m := range got {
		if m.Content == "answer 0" {
			t.Fatal("oldest turn survived saturated window")
		}
	}
}
