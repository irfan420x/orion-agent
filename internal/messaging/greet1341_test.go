package messaging

// greet1341: a trivial single-token turn never detaches — a
// slow provider greeting must not produce the "Started in the
// background" ack; the one reply is the only message. Long
// turns keep the S9-1 detach (detach_test.go).

import (
	"context"
	"testing"
	"time"

	"github.com/irfan/orion/internal/core"
	"github.com/irfan/orion/internal/model"
)

func TestGreet1341SlowTrivialTurnNoBackgroundAck(t *testing.T) {
	for _, text := range []string{"হাই", "hi"} {
		h := newBusyHarnessOpts(t, WithDetachAfter(100*time.Millisecond))
		h.setMode(BusyModeQueue)
		h.setHandler(func(ctx context.Context, chatID int64, text string, images []model.ImageContent, emit func(core.ProgressEvent)) (string, *core.TurnStats, error) {
			time.Sleep(400 * time.Millisecond)
			return "GREET-REPLY-1341", nil, nil
		})
		h.fake.enqueue(busyMsg(1, text))
		h.waitSent("GREET-REPLY-1341")
		if got := h.countSentContaining("background"); got != 0 {
			t.Fatalf("%q: background ack count = %d, want 0", text, got)
		}
		if got := h.countSentContaining("GREET-REPLY-1341"); got != 1 {
			t.Fatalf("%q: reply count = %d, want exactly 1", text, got)
		}
	}
}
