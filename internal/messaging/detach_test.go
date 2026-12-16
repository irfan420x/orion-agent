// S9-1 (Orion Core): main-turn detach + one-shot result delivery.
//
// Proof (written before the implementation):
//   - a main turn that runs past the detach window returns the chat to
//     the owner at once with ONE short ack naming the background work;
//   - the result arrives in the same chat afterwards, exactly once;
//   - a turn that finishes inside the window is unchanged (no ack).
package messaging

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/irfan/orion/internal/core"
	"github.com/irfan/orion/internal/model"
)

func TestDetachLongTurnAckFastThenResultOnce(t *testing.T) {
	h := newBusyHarnessOpts(t, WithDetachAfter(150*time.Millisecond))
	h.setMode(BusyModeQueue)
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	h.setHandler(func(ctx context.Context, chatID int64, text string, images []model.ImageContent, emit func(core.ProgressEvent)) (string, *core.TurnStats, error) {
		select {
		case started <- struct{}{}:
		default:
		}
		<-release
		return "DETACHED-RESULT-9z", nil, nil
	})

	t0 := time.Now()
	h.fake.enqueue(busyMsg(1, "long-running task"))
	select {
	case <-started:
	case <-time.After(scaledTimeout(5 * time.Second)):
		t.Fatal("turn handler never started")
	}
	h.waitSent("background")
	if el := time.Since(t0); el > 2*time.Second {
		t.Fatalf("detach ack took %v, want <2s", el)
	}
	// One ack only, and nothing of the result yet.
	if got := h.countSentContaining("background"); got != 1 {
		t.Fatalf("background ack count = %d, want 1", got)
	}
	if got := h.countSentContaining("DETACHED-RESULT-9z"); got != 0 {
		t.Fatalf("result was sent before the turn ended (count %d)", got)
	}

	close(release)
	h.waitSent("DETACHED-RESULT-9z")
	if got := h.countSentContaining("DETACHED-RESULT-9z"); got != 1 {
		t.Fatalf("result delivered %d times, want exactly 1", got)
	}
	if got := h.countSentContaining("background"); got != 1 {
		t.Fatalf("background ack delivered %d times, want exactly 1", got)
	}
}

// A turn that finishes inside the detach window behaves exactly as before:
// no background ack, the reply is the only message.
func TestDetachFastTurnUnchanged(t *testing.T) {
	h := newBusyHarnessOpts(t, WithDetachAfter(2*time.Second))
	h.setMode(BusyModeQueue)
	h.setHandler(func(ctx context.Context, chatID int64, text string, images []model.ImageContent, emit func(core.ProgressEvent)) (string, *core.TurnStats, error) {
		return "QUICK-RESULT-7q", nil, nil
	})
	h.fake.enqueue(busyMsg(1, "quick"))
	h.waitSent("QUICK-RESULT-7q")
	if got := h.countSentContaining("background"); got != 0 {
		t.Fatalf("quick turn got a background ack (%d) — want none", got)
	}
}

// The ack is composed once per update: a second call for the same update id
// is refused (the reconnect redelivery path cannot double-ack).
func TestDetachAckOncePerUpdate(t *testing.T) {
	h := newBusyHarnessOpts(t)
	first := h.gw.claimDetachAck(77, 4242)
	second := h.gw.claimDetachAck(77, 4242)
	if !first || second {
		t.Fatalf("claimDetachAck: first=%v second=%v, want true then false", first, second)
	}
	txt := detachAckText("long-running task")
	if !strings.Contains(txt, "background") || !strings.Contains(txt, "result will arrive") {
		t.Fatalf("ack text must name background + the result promise, got %q", txt)
	}
}
