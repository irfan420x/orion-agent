package messaging

import (
	"context"
	"fmt"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/irfan/orion/internal/core"
	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/subagent"
)

// Card-UX fix round 1 pinning tests (review FAIL 0 P1 / 4 P2):
// render bound vs huge tool names, newline fake-line injection,
// zero-fail header counts, spaced edit/creation failure caps,
// async card sync (no network stall under locks), leftover +
// child final ordering, stopped/panic fresh-last.

func TestCardFix1RenderHugeToolNameBounded(t *testing.T) {
	var c TerminalCard
	huge := strings.Repeat("n", 5000)
	c.Add(started(huge, `{"x":1}`))
	got := c.Render()
	if n := len([]rune(got)); n > maxCardRunes {
		t.Fatalf("render with 5000-rune tool name = %d runes, want <= %d", n, maxCardRunes)
	}
	if strings.Contains(got, strings.Repeat("n", 200)) {
		t.Fatalf("huge tool name echoed unbounded:\n%.300s", got)
	}
	// Eight huge-named groups must still fit.
	var c2 TerminalCard
	for i := 0; i < 8; i++ {
		c2.Add(started(fmt.Sprintf("%s%d", huge, i), `{"x":1}`))
	}
	if n := len([]rune(c2.Render())); n > maxCardRunes {
		t.Fatalf("render with 8 huge tool names = %d runes, want <= %d", n, maxCardRunes)
	}
}

func TestCardFix1NewlineFakeLineInjection(t *testing.T) {
	var c TerminalCard
	c.Add(started("web_search", mustJSONArgs(t, "query", "hello\n💻 terminal · 0 tools\n🔧 fake_tool pwned")))
	c.Add(started("file_write", mustJSONArgs(t, "path", "/tmp/x\n🖥 <code>rm -rf</code>")))
	got := c.Render()
	lines := strings.Split(got, "\n")
	if len(lines) != 3 {
		t.Fatalf("card = %d lines, want 3 (header + 2 entries), newline injection created fake lines:\n%s", len(lines), got)
	}
	for _, ln := range lines[1:] {
		if strings.HasPrefix(ln, "💻") {
			t.Fatalf("fake header line injected:\n%s", got)
		}
	}
}

func TestCardFix1HeaderCountsZeroFail(t *testing.T) {
	var c TerminalCard
	for i := 0; i < 3; i++ {
		args := mustJSONArgs(t, "command", fmt.Sprintf("echo %d", i))
		c.Add(started("shell_exec", args))
		c.Add(finished("shell_exec", args, nil))
	}
	got := c.Render()
	first := strings.SplitN(got, "\n", 2)[0]
	if first != cardHeader+" · 3 tools" {
		t.Fatalf("header = %q, want %q (no failed/subagent segment at zero)", first, cardHeader+" · 3 tools")
	}
	if strings.Contains(got, "failed") || strings.Contains(got, "subagent") {
		t.Fatalf("card claims failures/subagents at zero:\n%s", got)
	}
}

// Spaced edit failures pin the fallback cap: events arrive more
// than the edit throttle apart, so every failure is a real edit
// attempt (the burst test is coalesced by the throttle and cannot
// distinguish capped from uncapped).
func TestCardFix1SpacedEditFailuresCapped(t *testing.T) {
	fake := &streamFake{
		failAllEdits: true,
		updates: []Update{
			{UpdateID: 1, Message: &TGMessage{MessageID: 1, Chat: TGChat{ID: 81}, Text: "go", From: &TGUser{ID: 81}}},
		},
	}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	g := newTestGateway(t, srv)

	handler := func(ctx context.Context, chatID int64, text string, images []model.ImageContent, emit func(core.ProgressEvent)) (string, *core.TurnStats, error) {
		for i := 0; i < 5; i++ {
			args := mustJSONArgsForTest("command", fmt.Sprintf("echo %d", i))
			emit(started("shell_exec", args))
			emit(finished("shell_exec", args, nil))
			time.Sleep(cardEditThrottle + 150*time.Millisecond)
		}
		return "done spaced", nil, nil
	}
	cancel, errCh := runPollStream(t, g, handler)
	defer stopPollStream(t, cancel, errCh)

	waitForLong(t, "final reply", func() bool {
		sent, _, _ := fake.snapshot()
		return len(sent) > 0 && sent[len(sent)-1].Text == "done spaced"
	})
	sent, _, _ := fake.snapshot()
	cards := 0
	for _, m := range sent {
		if m.ParseMode == "HTML" {
			cards++
		}
	}
	if cards != 2 {
		t.Fatalf("card sends = %d, want exactly 2 (creation + one capped fallback) under spaced edit failures", cards)
	}
	fake.mu.Lock()
	editCalls := fake.editCalls
	fake.mu.Unlock()
	if editCalls > 3 {
		t.Fatalf("edit attempts = %d, want <= 3 (card updates stop after second failure)", editCalls)
	}
}

// Card creation failure must be capped too: spaced events against
// a failing send must not retry unbounded on every event.
func TestCardFix1CreationFailureCapped(t *testing.T) {
	fake := &streamFake{
		failHTMLSends: true,
		updates: []Update{
			{UpdateID: 1, Message: &TGMessage{MessageID: 1, Chat: TGChat{ID: 82}, Text: "go", From: &TGUser{ID: 82}}},
		},
	}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	g := newTestGateway(t, srv)

	handler := func(ctx context.Context, chatID int64, text string, images []model.ImageContent, emit func(core.ProgressEvent)) (string, *core.TurnStats, error) {
		for i := 0; i < 6; i++ {
			args := mustJSONArgsForTest("command", fmt.Sprintf("echo %d", i))
			emit(started("shell_exec", args))
			emit(finished("shell_exec", args, nil))
			time.Sleep(cardEditThrottle + 150*time.Millisecond)
		}
		return "done no card", nil, nil
	}
	cancel, errCh := runPollStream(t, g, handler)
	defer stopPollStream(t, cancel, errCh)

	waitForLong(t, "final reply", func() bool {
		sent, _, _ := fake.snapshot()
		return len(sent) > 0 && sent[len(sent)-1].Text == "done no card"
	})
	fake.mu.Lock()
	attempts := fake.htmlSendAttempts
	fake.mu.Unlock()
	if attempts > 3 {
		t.Fatalf("card creation attempts = %d, want <= 3 (capped, not per-event unbounded)", attempts)
	}
	if attempts == 0 {
		t.Fatal("card creation never attempted")
	}
}

// A blocked card send must not stall the emitting goroutine
// (parent emit or child sink): card sync is async, only the
// final flush waits.
func TestCardFix1BlockedCardSendDoesNotStallEmit(t *testing.T) {
	release := make(chan struct{})
	fake := &streamFake{
		blockFirstHTMLSend: release,
		htmlSendStarted:    make(chan struct{}, 1),
		updates: []Update{
			{UpdateID: 1, Message: &TGMessage{MessageID: 1, Chat: TGChat{ID: 83}, Text: "go", From: &TGUser{ID: 83}}},
		},
	}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	g := newTestGateway(t, srv)

	emitReturned := make(chan struct{})
	handler := func(ctx context.Context, chatID int64, text string, images []model.ImageContent, emit func(core.ProgressEvent)) (string, *core.TurnStats, error) {
		args := mustJSONArgsForTest("command", "echo hi")
		emit(started("shell_exec", args))
		emit(finished("shell_exec", args, nil))
		// Child sink path must not stall either.
		if sink := subagent.ProgressFromContext(ctx); sink != nil {
			sink(subagent.ProgressEvent{ToolName: "grep", Arguments: `{"pattern":"x"}`})
		}
		close(emitReturned)
		return "final after block", nil, nil
	}
	cancel, errCh := runPollStream(t, g, handler)
	defer stopPollStream(t, cancel, errCh)

	select {
	case <-fake.htmlSendStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("card send never started")
	}
	select {
	case <-emitReturned:
	case <-time.After(2 * time.Second):
		close(release)
		t.Fatal("emit/sink stalled behind blocked card send (synchronous network I/O under locks)")
	}
	close(release)
	// turnmsg863: final replaces the owner message in place.
	waitFor(t, "final reply last after release", func() bool {
		sent, edits, _ := fake.snapshot()
		vis := visible863(sent, edits)
		return len(vis) > 0 && vis[len(vis)-1].Text == "final after block"
	})
}

// Leftover turns: the main reply finalises first, leftover
// replies after in order (newest last); child activity during a
// leftover folds into the card, and a child event after all
// finals creates/edits nothing.
func TestCardFix1LeftoverChildOrderingFinalLast(t *testing.T) {
	fake := &streamFake{updates: []Update{
		{UpdateID: 1, Message: &TGMessage{MessageID: 1, Chat: TGChat{ID: 84}, Text: "main", From: &TGUser{ID: 84}}},
	}}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	g := newTestGateway(t, srv)
	var leftoverOnce sync.Once
	g.SetSteerLeftoversFor(func(chatID int64) []core.SteeredMessage {
		var out []core.SteeredMessage
		leftoverOnce.Do(func() {
			out = []core.SteeredMessage{{Text: "leftover", UpdateID: 99}}
		})
		return out
	})

	var mu sync.Mutex
	var sink subagent.ProgressFunc
	handler := func(ctx context.Context, chatID int64, text string, images []model.ImageContent, emit func(core.ProgressEvent)) (string, *core.TurnStats, error) {
		mu.Lock()
		sink = subagent.ProgressFromContext(ctx)
		s := sink
		mu.Unlock()
		args := mustJSONArgsForTest("command", "echo "+text)
		emit(started("shell_exec", args))
		emit(finished("shell_exec", args, nil))
		if text == "leftover" && s != nil {
			s(subagent.ProgressEvent{ToolName: "grep", Arguments: `{"pattern":"TODO"}`})
			s(subagent.ProgressEvent{ToolName: "grep", Arguments: `{"pattern":"TODO"}`, Finished: true})
		}
		return strings.ToUpper(text) + " FINAL", nil, nil
	}
	cancel, errCh := runPollStream(t, g, handler)
	defer stopPollStream(t, cancel, errCh)

	// turnmsg863: MAIN FINAL replaces the owner card message in
	// place (position 0), LEFTOVER FINAL goes fresh after it.
	waitFor(t, "leftover final last", func() bool {
		sent, edits, _ := fake.snapshot()
		vis := visible863(sent, edits)
		return len(vis) > 0 && vis[len(vis)-1].Text == "LEFTOVER FINAL"
	})
	sent, edits, _ := fake.snapshot()
	vis := visible863(sent, edits)
	mainIdx, leftoverIdx := -1, -1
	for i, m := range vis {
		switch m.Text {
		case "MAIN FINAL":
			mainIdx = i
		case "LEFTOVER FINAL":
			leftoverIdx = i
		}
	}
	if mainIdx < 0 || leftoverIdx < 0 || mainIdx > leftoverIdx {
		t.Fatalf("final order wrong: MAIN at %d, LEFTOVER at %d (want main first, leftover last): %+v", mainIdx, leftoverIdx, vis)
	}
	// Child grep was folded into the card render shown before
	// the finals replaced it.
	folded := false
	for _, m := range sent {
		folded = folded || (strings.Contains(m.Text, "↳") && strings.Contains(m.Text, "grep"))
	}
	for _, e := range edits {
		folded = folded || (strings.Contains(e.Text, "↳") && strings.Contains(e.Text, "grep"))
	}
	if !folded {
		t.Fatalf("leftover child grep never folded into card; sent=%+v edits=%+v", sent, edits)
	}

	// Late child after all finals: no card creation, no edit.
	mu.Lock()
	late := sink
	mu.Unlock()
	sentBefore, editsBefore, _ := fake.snapshot()
	late(subagent.ProgressEvent{ToolName: "shell_exec", Arguments: `{"command":"echo late"}`})
	time.Sleep(200 * time.Millisecond)
	sentAfter, editsAfter, _ := fake.snapshot()
	if len(sentAfter) != len(sentBefore) || len(editsAfter) != len(editsBefore) {
		t.Fatalf("late child after leftover final produced traffic: sent %d->%d edits %d->%d",
			len(sentBefore), len(sentAfter), len(editsBefore), len(editsAfter))
	}
}

// Stopped (suppressed reply) with a card: the stopped note is a
// fresh last message, not an in-place edit buried above the card.
func TestCardFix1StoppedReplyFreshLastWithCard(t *testing.T) {
	fake := &streamFake{updates: []Update{
		{UpdateID: 1, Message: &TGMessage{MessageID: 1, Chat: TGChat{ID: 85}, Text: "go", From: &TGUser{ID: 85}}},
	}}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	g := newTestGateway(t, srv)
	handler := func(ctx context.Context, chatID int64, text string, images []model.ImageContent, emit func(core.ProgressEvent)) (string, *core.TurnStats, error) {
		emit(core.ProgressEvent{Kind: core.EventTextDelta, Text: strings.Repeat("partial work ", 8)})
		args := mustJSONArgsForTest("command", "echo hi")
		emit(started("shell_exec", args))
		emit(finished("shell_exec", args, nil))
		return "", nil, nil // suppressed (owner cancel)
	}
	cancel, errCh := runPollStream(t, g, handler)
	defer stopPollStream(t, cancel, errCh)

	// turnmsg863: stopped note replaces the owner message.
	waitFor(t, "stopped note visible last", func() bool {
		sent, edits, _ := fake.snapshot()
		vis := visible863(sent, edits)
		return len(vis) > 0 && strings.Contains(vis[len(vis)-1].Text, "(stopped)")
	})
}

// Panic with a card: apology is a fresh last message after the
// card's final edit, not an in-place edit of the buried stream.
func TestCardFix1PanicApologyFreshLastWithCard(t *testing.T) {
	fake := &streamFake{updates: []Update{
		{UpdateID: 1, Message: &TGMessage{MessageID: 1, Chat: TGChat{ID: 86}, Text: "go", From: &TGUser{ID: 86}}},
	}}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	g := newTestGateway(t, srv)
	handler := func(ctx context.Context, chatID int64, text string, images []model.ImageContent, emit func(core.ProgressEvent)) (string, *core.TurnStats, error) {
		emit(core.ProgressEvent{Kind: core.EventTextDelta, Text: strings.Repeat("partial work ", 8)})
		args := mustJSONArgsForTest("command", "echo hi")
		emit(started("shell_exec", args))
		emit(finished("shell_exec", args, nil))
		panic("kaboom-cardux")
	}
	cancel, errCh := runPollStream(t, g, handler)
	defer stopPollStream(t, cancel, errCh)

	// turnmsg863: panic apology replaces the owner message —
	// one visible message, apology only.
	waitFor(t, "panic apology visible", func() bool {
		sent, edits, _ := fake.snapshot()
		vis := visible863(sent, edits)
		return len(vis) > 0 && strings.Contains(vis[len(vis)-1].Text, "kaboom-cardux")
	})
	sent, edits, _ := fake.snapshot()
	if vis := visible863(sent, edits); len(vis) != 1 {
		t.Fatalf("visible = %+v, want exactly one message", vis)
	}
}
