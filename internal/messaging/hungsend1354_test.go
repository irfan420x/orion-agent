package messaging

// hungsend1354: Vega scope 3ece9ea5 — a hung turn-message
// creation send made every queue-mode reply wait the full 5s
// bound before its steer/queue decision, even a reply to an old
// unrelated message that could never be the in-flight creation
// (Telegram ids increase within a chat). The wait also ignored
// ctx cancellation, and onSendEnd was not deferred, so a panic
// inside a creation send leaked the pending bracket for the
// rest of the turn.

import (
	"context"
	"testing"
	"time"
)

// An unrelated reply to an id older than everything known when
// the pending send began queues promptly; it cannot be the
// in-flight creation.
func TestHungSend1354OldUnrelatedReplyQueuesPromptly(t *testing.T) {
	h := newS2FixGateway(t)
	st := h.busyStateFor(5000) // turn's known message id
	st.beginTurnMessageSend()  // creation send hung in flight
	defer st.endTurnMessageSend(0)
	upd := busyMsgReply(6000, "new task", 4000)
	start := time.Now()
	consumed := make(chan bool, 1)
	go func() {
		consumed <- h.gw.handleBusyArrival(context.Background(), 77, st, upd, "new task", false)
	}()
	select {
	case c := <-consumed:
		if c {
			t.Fatal("reply to an old unrelated message was consumed (steered)")
		}
		if elapsed := time.Since(start); elapsed > time.Second {
			t.Fatalf("old unrelated reply decided after %v, want prompt (well under the 5s bound)", elapsed)
		}
	case <-time.After(scaledTimeout(2 * time.Second)):
		t.Fatal("old unrelated reply still waiting on hung creation send")
	}
	if len(h.steers) != 0 {
		t.Errorf("steer calls = %v, want none", h.steers)
	}
}

// Cancelling the handler ctx wakes the wait; the reply queues
// instead of riding out the bound.
func TestHungSend1354CtxCancelWakesWait(t *testing.T) {
	h := newS2FixGateway(t)
	st := h.busyStateFor(5000)
	st.beginTurnMessageSend()
	defer st.endTurnMessageSend(0)
	ctx, cancel := context.WithCancel(context.Background())
	upd := busyMsgReply(6000, "new task", 987654) // newer id: plausibly in flight
	consumed := make(chan bool, 1)
	go func() {
		consumed <- h.gw.handleBusyArrival(ctx, 77, st, upd, "new task", false)
	}()
	time.Sleep(100 * time.Millisecond)
	cancel()
	select {
	case c := <-consumed:
		if c {
			t.Fatal("reply was consumed (steered) after ctx cancel")
		}
	case <-time.After(scaledTimeout(2 * time.Second)):
		t.Fatal("ctx cancel did not wake the pending-send wait")
	}
}

// A panic inside a creation send still closes the pending
// bracket (deferred onSendEnd), so later replies are not
// delayed for the rest of the turn.
func TestHungSend1354PanicClosesSendBracket(t *testing.T) {
	owner := newTurnMessage863(nil, context.Background(), 77)
	starts, ends := 0, 0
	owner.onSendStart = func() { starts++ }
	owner.onSendEnd = func() { ends++ }
	func() {
		defer func() { _ = recover() }()
		_, _ = owner.sendHTML("progress") // nil gateway panics in the send
	}()
	if starts != 1 || ends != 1 {
		t.Fatalf("send bracket starts=%d ends=%d, want 1/1 (panic must close the bracket)", starts, ends)
	}
	owner2 := newTurnMessage863(nil, context.Background(), 77)
	starts, ends = 0, 0
	owner2.onSendStart = func() { starts++ }
	owner2.onSendEnd = func() { ends++ }
	func() {
		defer func() { _ = recover() }()
		_, _ = owner2.sendPlain("progress")
	}()
	if starts != 1 || ends != 1 {
		t.Fatalf("plain send bracket starts=%d ends=%d, want 1/1", starts, ends)
	}
}
