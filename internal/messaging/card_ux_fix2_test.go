package messaging

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/irfan/orion/internal/core"
	"github.com/irfan/orion/internal/model"
)

// Card-UX fix round 2 pinning tests (re-review FAIL 0 P1 / 2 P2
// @ bc69814): P2-A leftover visual order without a card, P3
// panic-in-leftover losing replies, second Flush deadlock,
// unbounded rawArgs storage. (P2-B header redaction pins live in
// redact_test.go + core/maxsteps_test.go.)

// P2-A: without a card, fresh-last was gated on cardCreated, so
// finals edited streamed messages in place — edits do not move a
// message. Main streams below the first-flush gate (no message),
// the leftover streams past it (message created during the
// leftover run); the main final then sent fresh AFTER the
// leftover's message and the leftover final edited in place
// ABOVE it: send order right, visual order wrong. With leftovers
// present every final must land fresh, in order.
func TestCardFix2NoCardStreamedLeftoverVisualOrder(t *testing.T) {
	fake := &streamFake{updates: []Update{
		{UpdateID: 1, Message: &TGMessage{MessageID: 1, Chat: TGChat{ID: 91}, Text: "main", From: &TGUser{ID: 91}}},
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

	handler := func(ctx context.Context, chatID int64, text string, images []model.ImageContent, emit func(core.ProgressEvent)) (string, *core.TurnStats, error) {
		if text == "leftover" {
			// Past the 48-rune first-flush gate: the leftover's
			// streamed message is created during its run.
			emit(core.ProgressEvent{Kind: core.EventTextDelta, Text: strings.Repeat("leftover partial ", 4)})
			return "LEFTOVER FINAL", nil, nil
		}
		// Below the gate: no streamed message for the main turn.
		emit(core.ProgressEvent{Kind: core.EventTextDelta, Text: "main partial"})
		return "MAIN FINAL", nil, nil
	}
	cancel, errCh := runPollStream(t, g, handler)
	defer stopPollStream(t, cancel, errCh)

	waitFor(t, "leftover final as fresh last message", func() bool {
		sent, _, _ := fake.snapshot()
		return len(sent) > 0 && sent[len(sent)-1].Text == "LEFTOVER FINAL"
	})
	sent, edits, _ := fake.snapshot()
	for _, m := range sent {
		if isCardSend(m) {
			t.Fatalf("card created in a no-tool turn: %+v", sent)
		}
	}
	// Finals are HTML: leftover final is the one HTML send.
	if hs := htmlSends(sent); len(hs) != 1 || hs[0].Text != "LEFTOVER FINAL" {
		t.Fatalf("html final sends = %+v, want exactly LEFTOVER FINAL", hs)
	}
	// turnmsg863: the leftover's streamed message is the owner;
	// MAIN FINAL replaces it in place (position 0) and LEFTOVER
	// FINAL lands fresh after — visual order main, leftover.
	vis := visible863(sent, edits)
	if len(vis) != 2 || vis[0].Text != "MAIN FINAL" || vis[1].Text != "LEFTOVER FINAL" {
		t.Fatalf("visual order wrong: %+v, want [MAIN FINAL LEFTOVER FINAL]", vis)
	}
}

// P3: a panic inside a leftover handler unwound past the
// collected results — the main reply and every earlier leftover
// reply were lost, only the apology went out, and the main
// streamer's ticker was never stopped. The panic must become
// that leftover's error result; everything else still delivers,
// in order, apology last.
func TestCardFix2PanicInLeftoverKeepsReplies(t *testing.T) {
	fake := &streamFake{updates: []Update{
		{UpdateID: 1, Message: &TGMessage{MessageID: 1, Chat: TGChat{ID: 92}, Text: "main", From: &TGUser{ID: 92}}},
	}}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	g := newTestGateway(t, srv)
	var leftoverOnce sync.Once
	g.SetSteerLeftoversFor(func(chatID int64) []core.SteeredMessage {
		var out []core.SteeredMessage
		leftoverOnce.Do(func() {
			out = []core.SteeredMessage{
				{Text: "first", UpdateID: 98},
				{Text: "second", UpdateID: 99},
			}
		})
		return out
	})

	handler := func(ctx context.Context, chatID int64, text string, images []model.ImageContent, emit func(core.ProgressEvent)) (string, *core.TurnStats, error) {
		switch text {
		case "first":
			return "LEFTOVER1 FINAL", nil, nil
		case "second":
			emit(core.ProgressEvent{Kind: core.EventTextDelta, Text: strings.Repeat("second partial ", 4)})
			panic("kaboom-leftover")
		}
		emit(core.ProgressEvent{Kind: core.EventTextDelta, Text: strings.Repeat("main partial ", 4)})
		return "MAIN FINAL", nil, nil
	}
	cancel, errCh := runPollStream(t, g, handler)
	defer stopPollStream(t, cancel, errCh)

	waitFor(t, "panic apology delivered", func() bool {
		sent, edits, _ := fake.snapshot()
		for _, m := range sent {
			if strings.Contains(m.Text, "kaboom-leftover") {
				return true
			}
		}
		for _, e := range edits {
			if strings.Contains(e.Text, "kaboom-leftover") {
				return true
			}
		}
		return false
	})
	time.Sleep(150 * time.Millisecond) // let any trailing sends land
	sent, edits, _ := fake.snapshot()
	vis := visible863(sent, edits)
	idx := map[string]int{"MAIN FINAL": -1, "LEFTOVER1 FINAL": -1, "kaboom-leftover": -1}
	for i, m := range vis {
		for k := range idx {
			if strings.Contains(m.Text, k) {
				idx[k] = i
			}
		}
	}
	if idx["MAIN FINAL"] < 0 || idx["LEFTOVER1 FINAL"] < 0 {
		t.Fatalf("panic in leftover lost replies: indices %v, visible %+v", idx, vis)
	}
	if !(idx["MAIN FINAL"] < idx["LEFTOVER1 FINAL"] && idx["LEFTOVER1 FINAL"] < idx["kaboom-leftover"]) {
		t.Fatalf("delivery order wrong: indices %v, visible %+v", idx, vis)
	}
}

// P3: Flush must be idempotent — a second Flush appended a
// waiter the stopped worker never acked and deadlocked.
func TestCardFix2CardSyncerSecondFlushIdempotent(t *testing.T) {
	s := newCardSyncer(
		func(text string) (int64, error) { return 7, nil },
		func(msgID int64, text string) error { return nil },
		time.Millisecond,
	)
	args := mustJSONArgsForTest("command", "echo hi")
	s.Add(started("shell_exec", args))
	s.Close()
	s.Flush()
	done := make(chan struct{})
	go func() {
		s.Flush()
		s.Flush()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("second Flush deadlocked (not idempotent)")
	}
	if !s.Created() {
		t.Fatal("card not created by first Flush")
	}
}

// P3: rawArgs stored the full model-supplied arguments string
// per entry, unbounded. Only a bounded fingerprint may be kept,
// and it must still distinguish calls whose arguments differ
// only far into a huge string (started/finished matching).
func TestCardFix2RawArgsBoundedFingerprint(t *testing.T) {
	huge := strings.Repeat("a", 200000)
	argsA := `{"command":"` + huge + `A"}`
	argsB := `{"command":"` + huge + `B"}`
	var c TerminalCard
	c.Add(started("shell_exec", argsA))
	c.Add(started("shell_exec", argsB))
	for i, e := range c.entries {
		if len(e.argsHash) > 128 {
			t.Fatalf("entry %d stores %d bytes of raw args, want a bounded fingerprint", i, len(e.argsHash))
		}
	}
	c.Add(finished("shell_exec", argsB, errors.New("boom")))
	if c.entries[0].finished {
		t.Fatal("finished event for call B marked call A finished (fingerprint collision)")
	}
	if !c.entries[1].finished || !c.entries[1].failed {
		t.Fatal("finished event did not match its own started entry")
	}
	if n := len([]rune(c.Render())); n > maxCardRunes {
		t.Fatalf("render = %d runes, want <= %d", n, maxCardRunes)
	}
}
