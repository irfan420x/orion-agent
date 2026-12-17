package core

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// r253: the selector side call must not re-send an unbounded user
// paste (or unbounded manifest descriptions) — it is the only side
// channel without an input cap (extraction 10x2000 runes,
// compaction 16k tokens).

func TestSelectorPromptBoundsLongInput(t *testing.T) {
	manifest := []TypedMemory{{Name: "m1", Type: "user", Description: "d", UpdatedAt: time.Unix(0, 0)}}
	input := "HEAD-TOPIC " + strings.Repeat("x", 50000) + " TAIL-QUESTION"
	p := selectorPrompt(manifest, input, nil, nil)
	if len([]rune(p)) > 4000 {
		t.Fatalf("selector prompt unbounded: %d runes for 50k-rune input", len([]rune(p)))
	}
	for _, want := range []string{"HEAD-TOPIC", "TAIL-QUESTION", "truncated for memory selection"} {
		if !strings.Contains(p, want) {
			t.Errorf("selector prompt missing %q", want)
		}
	}
}

func TestSelectorPromptBoundsLongDescription(t *testing.T) {
	manifest := []TypedMemory{{Name: "m1", Type: "user", Description: strings.Repeat("y", 10000), UpdatedAt: time.Unix(0, 0)}}
	p := selectorPrompt(manifest, "hello", nil, nil)
	if strings.Contains(p, strings.Repeat("y", 1000)) {
		t.Fatalf("selector prompt carries unbounded description (%d runes)", len([]rune(p)))
	}
	if !strings.Contains(p, `"m1"`) {
		t.Errorf("memory name must stay exact for response parsing:\n%s", p)
	}
}

func TestSelectorPromptShortInputByteIdentical(t *testing.T) {
	manifest := []TypedMemory{{Name: "m1", Type: "user", Description: "short desc", UpdatedAt: time.Date(2026, 12, 17, 0, 0, 0, 0, time.UTC)}}
	p := selectorPrompt(manifest, "hello world", nil, nil)
	want := "Saved memories (newest first):\n" +
		"- \"m1\" (type user, updated 2026-12-17): short desc\n" +
		"\nCurrent user message: \"hello world\"\n" +
		"Select at most 5 memories that are CLEARLY relevant to the current message. " +
		"If none is clearly relevant, return []. " +
		"Do NOT re-surface usage documentation for a tool already in active use, but DO surface a memory if it contains a warning, gotcha or pitfall about such a tool. " +
		"Reply with ONLY a JSON array of memory names."
	if p != want {
		t.Fatalf("short-input prompt changed:\ngot  %q\nwant %q", p, want)
	}
}

func TestSelectorPromptTruncationRuneSafe(t *testing.T) {
	manifest := []TypedMemory{{Name: "m1", Type: "user", Description: strings.Repeat("বাংলা", 1000), UpdatedAt: time.Unix(0, 0)}}
	input := strings.Repeat("বাংলা ", 2000)
	p := selectorPrompt(manifest, input, nil, nil)
	if !utf8.ValidString(p) {
		t.Fatalf("selector prompt is not valid UTF-8 after truncation")
	}
	if len([]rune(p)) > 4000 {
		t.Fatalf("selector prompt unbounded for multibyte input: %d runes", len([]rune(p)))
	}
}
