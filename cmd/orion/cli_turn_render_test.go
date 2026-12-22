package main

// CLI proof path (Atlas assignment 2026-12-16): `orion run`
// must show the same tokens+cache footer Telegram shows, so a
// CLI launch-verify proof can read the turn's token count from
// the CLI output itself, and a ceiling/same-error stop must
// render its honest outcome (partial findings + footer), not
// vanish into a bare error return.

import (
	"errors"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/core"
	"github.com/irfan/orion/internal/model"
)

func TestRenderCLITurnFooterUnchangedFormat(t *testing.T) {
	stats := &core.TurnStats{Tokens: 1240}
	if got := renderCLITurn("Downloads folder is open (verified).", stats, nil); got != "Downloads folder is open (verified).\n\n— 1,240 tokens" {
		t.Fatalf("renderCLITurn = %q, want reply + tokens footer", got)
	}
	stats = &core.TurnStats{Tokens: 10534, PromptTokens: 10530, CacheHitTokens: 10527, CacheReported: true}
	got := renderCLITurn("done", stats, nil)
	if !strings.HasSuffix(got, "— 10,534 tokens (prompt 10,530, 10,527 cached)") {
		t.Fatalf("renderCLITurn cache footer = %q, want unchanged tokens+cache format", got)
	}
	// footer1179: a provider-REPORTED zero hit still shows the
	// cache leg (exact r1178 live shape: cache_reported=1
	// cached=0 rendered tokens only). Unreported stays above.
	stats = &core.TurnStats{Tokens: 7084, PromptTokens: 6929, CacheHitTokens: 0, CacheReported: true}
	got = renderCLITurn("done", stats, nil)
	if !strings.HasSuffix(got, "— 7,084 tokens (prompt 6,929, 0 cached)") {
		t.Fatalf("renderCLITurn reported-zero cache footer = %q, want tokens+cache format", got)
	}
	// Innocent: no stats, no footer invented.
	if got := renderCLITurn("plain", nil, nil); got != "plain" {
		t.Fatalf("renderCLITurn no-stats = %q, want plain reply", got)
	}
}

func TestRenderCLITurnCeilingStopHonest(t *testing.T) {
	err := &core.TurnCeilingError{
		Ceiling: 65536,
		Used:    90000,
		Messages: []model.Message{
			{Role: "assistant", Content: "Opened Downloads; verifying the window."},
		},
	}
	stats := &core.TurnStats{Tokens: 90000}
	got := renderCLITurn("", stats, err)
	for _, want := range []string{"ceiling", "Opened Downloads", "— 90,000 tokens"} {
		if !strings.Contains(got, want) {
			t.Errorf("ceiling render %q missing %q", got, want)
		}
	}
}

func TestRenderCLITurnSameErrorStopHonest(t *testing.T) {
	err := &core.FailLoopError{Tool: "screenshot", Attempts: 3, LastError: "screenshot failed: no vision model", SameError: true}
	got := renderCLITurn("", &core.TurnStats{Tokens: 30000}, err)
	for _, want := range []string{"identical tool error", "screenshot failed", "— 30,000 tokens"} {
		if !strings.Contains(got, want) {
			t.Errorf("same-error render %q missing %q", got, want)
		}
	}
	// Innocent: an unrelated error renders nothing extra — the
	// caller reports it as before, no footer is fabricated.
	if got := renderCLITurn("", &core.TurnStats{Tokens: 5}, errors.New("boom")); got != "" {
		t.Errorf("unrelated-error render = %q, want empty", got)
	}
}
