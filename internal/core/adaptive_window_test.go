package core

// M-H6 adaptive history window: token-budget selection instead of
// the fixed last-10, preserving tool-call/result unit integrity,
// with measured fixture token deltas vs the old fixed window.

import (
	"fmt"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/model"
)

func windowTokens(msgs []model.Message) int {
	n := 0
	for _, m := range msgs {
		n += messageTokens(m)
	}
	return n
}

func TestRecentWindowBudget(t *testing.T) {
	if got := recentWindowBudget(32768); got != 4096 {
		t.Fatalf("recentWindowBudget(32768) = %d, want 4096", got)
	}
	if got := recentWindowBudget(131072); got != 4096 {
		t.Fatalf("recentWindowBudget(131072) = %d, want capped 4096 (histcap r245)", got)
	}
	if got := recentWindowBudget(1024); got != 1024 {
		t.Fatalf("recentWindowBudget(1024) = %d, want floor 1024", got)
	}
}

func TestSelectRecentWindowSmallChatKeepsMoreThanTen(t *testing.T) {
	var msgs []model.Message
	for i := 0; i < 30; i++ {
		role := "user"
		if i%2 == 1 {
			role = "assistant"
		}
		msgs = append(msgs, model.Message{Role: role, Content: fmt.Sprintf("short message %d about the plan", i)})
	}
	got := selectRecentWindow(msgs, recentWindowBudget(32768))
	if len(got) <= 10 {
		t.Fatalf("small-chat window = %d messages, want > old fixed 10", len(got))
	}
	if got[len(got)-1].Content != msgs[len(msgs)-1].Content {
		t.Fatal("window lost the most recent message")
	}
	if windowTokens(got) > recentWindowBudget(32768) {
		t.Fatalf("window tokens %d over budget", windowTokens(got))
	}
	oldTok, newTok := windowTokens(msgs[len(msgs)-10:]), windowTokens(got)
	t.Logf("fixture small-chat history: old fixed-10 %d tokens (10 msgs), adaptive %d tokens (%d msgs) — bounded by the %d-token window budget",
		oldTok, newTok, len(got), recentWindowBudget(32768))
}

func TestSelectRecentWindowHugeToolResultsBoundedAndIntact(t *testing.T) {
	var msgs []model.Message
	for i := 0; i < 10; i++ {
		msgs = append(msgs,
			model.Message{Role: "user", Content: fmt.Sprintf("question %d", i)},
			model.Message{Role: "assistant", ToolCalls: []model.ToolCall{{ID: fmt.Sprintf("c%d", i), Name: "file_read", Arguments: "{}"}}},
			model.Message{Role: "tool", ToolCallID: fmt.Sprintf("c%d", i), Content: strings.Repeat("bulk output word ", 700)},
			model.Message{Role: "assistant", Content: fmt.Sprintf("answer %d", i)},
		)
	}
	budget := recentWindowBudget(32768)
	got := selectRecentWindow(msgs, budget)
	// No orphan tool results, no dangling calls.
	if _, repaired := repairHistory(got); repaired != 0 {
		t.Fatalf("window needs repair (%d), unit integrity broken: %+v", repaired, got)
	}
	if got[len(got)-1].Content != "answer 9" {
		t.Fatal("window lost most recent turn")
	}
	// Measured delta vs the old fixed last-10 window.
	old := msgs[len(msgs)-10:]
	oldTok, newTok := windowTokens(old), windowTokens(got)
	t.Logf("fixture tool-heavy history: old fixed-10 %d tokens (%d msgs), adaptive %d tokens (%d msgs), delta %d tokens (%.1f%%)",
		oldTok, len(old), newTok, len(got), newTok-oldTok, 100*float64(newTok-oldTok)/float64(oldTok))
	if newTok >= oldTok {
		t.Fatalf("adaptive window %d tokens not below fixed-10 %d", newTok, oldTok)
	}
}

func TestSelectRecentWindowAlwaysKeepsNewestUnit(t *testing.T) {
	msgs := []model.Message{
		{Role: "user", Content: "old"},
		{Role: "assistant", ToolCalls: []model.ToolCall{{ID: "c1", Name: "shell_exec", Arguments: "{}"}}},
		{Role: "tool", ToolCallID: "c1", Content: strings.Repeat("huge ", 20000)},
	}
	got := selectRecentWindow(msgs, 2048)
	if len(got) != 2 || got[0].Role != "assistant" || got[1].Role != "tool" {
		t.Fatalf("newest unit not kept whole: %+v", got)
	}
	if got := selectRecentWindow(nil, 2048); len(got) != 0 {
		t.Fatalf("empty history: %v", got)
	}
	// Message-count ceiling even when everything is tiny.
	var tiny []model.Message
	for i := 0; i < 100; i++ {
		tiny = append(tiny, model.Message{Role: "user", Content: "hi"})
	}
	if got := selectRecentWindow(tiny, 8192); len(got) > maxRecentMessages {
		t.Fatalf("window %d msgs over ceiling %d", len(got), maxRecentMessages)
	}
}
