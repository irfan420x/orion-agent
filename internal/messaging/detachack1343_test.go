package messaging

// detachack1343 (Flag1): greet1341 suppresses detach for a
// trivial single-token turn, but if that turn escapes to
// the tool lane (core EventDirectEscape1343) and then runs
// slow, it is background work and must get exactly one
// background ack. Escaped-but-fast gets none; direct slow
// keeps getting none (greet1341_test.go); repeated escape
// events never double-ack.

import (
	"context"
	"testing"
	"time"

	"github.com/irfan/orion/internal/core"
	"github.com/irfan/orion/internal/model"
)

func TestDetachAck1343EscapedSlowTurnOneAck(t *testing.T) {
	h := newBusyHarnessOpts(t, WithDetachAfter(100*time.Millisecond))
	h.setMode(BusyModeQueue)
	release := make(chan struct{})
	h.setHandler(func(ctx context.Context, chatID int64, text string, images []model.ImageContent, emit func(core.ProgressEvent)) (string, *core.TurnStats, error) {
		// Escape signalled twice (defensive): still one ack.
		emit(core.ProgressEvent{Kind: core.EventDirectEscape1343, Step: 1})
		emit(core.ProgressEvent{Kind: core.EventDirectEscape1343, Step: 1})
		<-release
		return "ESCAPED-RESULT-1343", nil, nil
	})
	h.fake.enqueue(busyMsg(1, "play"))
	h.waitSent("background")
	if got := h.countSentContaining("background"); got != 1 {
		t.Fatalf("background ack count = %d, want exactly 1", got)
	}
	if got := h.countSentContaining("ESCAPED-RESULT-1343"); got != 0 {
		t.Fatalf("result sent before escaped turn ended (count %d)", got)
	}
	close(release)
	h.waitSent("ESCAPED-RESULT-1343")
	if got := h.countSentContaining("ESCAPED-RESULT-1343"); got != 1 {
		t.Fatalf("result delivered %d times, want exactly 1", got)
	}
	if got := h.countSentContaining("background"); got != 1 {
		t.Fatalf("background ack delivered %d times, want exactly 1 (no double)", got)
	}
}

func TestDetachAck1343EscapedFastTurnNoAck(t *testing.T) {
	h := newBusyHarnessOpts(t, WithDetachAfter(300*time.Millisecond))
	h.setMode(BusyModeQueue)
	h.setHandler(func(ctx context.Context, chatID int64, text string, images []model.ImageContent, emit func(core.ProgressEvent)) (string, *core.TurnStats, error) {
		emit(core.ProgressEvent{Kind: core.EventDirectEscape1343, Step: 1})
		return "ESCAPED-FAST-1343", nil, nil
	})
	h.fake.enqueue(busyMsg(1, "play"))
	h.waitSent("ESCAPED-FAST-1343")
	// Settle past the detach window: no late ack may fire
	// for a turn that already finished.
	time.Sleep(500 * time.Millisecond)
	if got := h.countSentContaining("background"); got != 0 {
		t.Fatalf("escaped fast turn got %d background acks, want 0", got)
	}
	if got := h.countSentContaining("ESCAPED-FAST-1343"); got != 1 {
		t.Fatalf("reply count = %d, want exactly 1", got)
	}
}
