package core

// r251: the extraction snapshot is taken from the in-flight
// provider-bound message list, which carries system-role
// injections (system prompt, fact recall, typed memories,
// subagent handoff digest) that are not conversation. Those
// sections must never reach the extractor: they waste input
// tokens on every extraction and re-summarise already-saved
// memories back into session memory. Same class as the
// soft-budget-notice strip (F2).

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/irfan/orion/internal/model"
)

// The prompt builder itself skips system-role messages, so no
// caller can reintroduce injected sections into the paid call.
func TestExtractionPromptSkipsSystemMessages251(t *testing.T) {
	p := extractionPrompt([]model.Message{
		{Role: "system", Content: "SYSTEM-PROMPT-MARKER"},
		{Role: "user", Content: "My favourite number is 17."},
		{Role: "system", Content: "RECALL-MARKER already saved fact"},
		{Role: "assistant", Content: "Noted, 17."},
	})
	for _, marker := range []string{"SYSTEM-PROMPT-MARKER", "RECALL-MARKER", "system:"} {
		if strings.Contains(p, marker) {
			t.Errorf("extraction prompt contains injected %q:\n%s", marker, p)
		}
	}
	for _, want := range []string{"user: My favourite number is 17.", "assistant: Noted, 17."} {
		if !strings.Contains(p, want) {
			t.Errorf("extraction prompt missing %q:\n%s", want, p)
		}
	}
}

// The snapshot handed to the extractor (custom or default) has
// system-role messages stripped BEFORE the last-10 slice, so
// the window refills with real conversation instead of wasting
// slots on injections.
func TestExtractionSnapshotStripsSystemBeforeWindow251(t *testing.T) {
	a := newV2TestAgent(t)
	app := &fakeSessionAppender{}
	a.SetSessionMemoryAppender(app)
	a.SetExtractionThresholds(100, 1) // fire on the first turn
	var mu sync.Mutex
	var got []model.Message
	a.SetSessionExtractor(func(ctx context.Context, turns []model.Message) (string, error) {
		mu.Lock()
		got = append([]model.Message(nil), turns...)
		mu.Unlock()
		return "- favourite number is 17", nil
	})

	// 12 conversation messages with 3 system injections near the
	// end (recall/typed/handoff position: after history, before
	// the user message). Stripping after the last-10 slice would
	// leave only 7 conversation messages; stripping before it
	// keeps the full last 10.
	var transcript []model.Message
	transcript = append(transcript, model.Message{Role: "system", Content: "SYSTEM-PROMPT-MARKER"})
	for i := 0; i < 10; i++ {
		transcript = append(transcript, model.Message{Role: "user", Content: fmt.Sprintf("turn-%d", i)})
	}
	transcript = append(transcript,
		model.Message{Role: "system", Content: "RECALL-MARKER"},
		model.Message{Role: "system", Content: "TYPED-MARKER"},
		model.Message{Role: "system", Content: "HANDOFF-MARKER"},
		model.Message{Role: "user", Content: "turn-10"},
		model.Message{Role: "assistant", Content: "turn-11"},
	)
	a.noteTurnCompleted(context.Background(), transcript)

	deadline := time.Now().Add(2 * time.Second)
	for app.count() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if n := app.count(); n != 1 {
		t.Fatalf("appends = %d, want 1", n)
	}
	mu.Lock()
	defer mu.Unlock()
	for _, m := range got {
		if m.Role == "system" {
			t.Errorf("extractor received system-role message %q", m.Content)
		}
	}
	if len(got) != maxExtractionTurns {
		t.Errorf("snapshot = %d messages, want %d (window refilled with conversation)", len(got), maxExtractionTurns)
	}
	if len(got) > 0 && got[0].Content != "turn-2" {
		t.Errorf("snapshot starts at %q, want turn-2 (last 10 conversation messages)", got[0].Content)
	}
}

// A snapshot with no user/assistant content after stripping is
// a no-op: no extractor call is paid for summarising nothing.
func TestExtractionSkipsCallWhenNoConversation251(t *testing.T) {
	a := newV2TestAgent(t)
	app := &fakeSessionAppender{}
	a.SetSessionMemoryAppender(app)
	a.SetExtractionThresholds(100, 1)
	var mu sync.Mutex
	calls := 0
	a.SetSessionExtractor(func(ctx context.Context, turns []model.Message) (string, error) {
		mu.Lock()
		calls++
		mu.Unlock()
		return "- should never be appended", nil
	})

	a.noteTurnCompleted(context.Background(), []model.Message{
		{Role: "system", Content: "SYSTEM-PROMPT-MARKER"},
		{Role: "system", Content: "RECALL-MARKER"},
		{Role: "tool", Content: "42", ToolCallID: "call-1"},
	})
	time.Sleep(150 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if calls != 0 {
		t.Errorf("extractor calls = %d, want 0 (nothing conversational to extract)", calls)
	}
	if n := app.count(); n != 0 {
		t.Errorf("appends = %d, want 0", n)
	}
}
