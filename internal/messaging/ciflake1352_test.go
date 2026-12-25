package messaging

// ciflake1352: CI -race timing flakes.
//
//  1. Location-share injection: a location update and the text
//     update after it in the same batch were dispatched to
//     goroutines with no ordering between them (the text took a
//     FIFO ticket, the location took none), so under load the
//     text turn could win the per-chat lock, inject no origin,
//     and answer before the share was stored/acked. The loop
//     below is the flake shape: same batch, every iteration must
//     inject the shared origin.
//  2. Busy queue steer: a reply to the running turn's card could
//     arrive after Telegram had created the card (the user can
//     see and reply to it) but before the gateway recorded the
//     card's message id (the send response had not been
//     processed), so the reply was misread as unrelated and
//     queued instead of steering. The busy decision must wait
//     for in-flight turn-message sends to note their ids.

import (
	"context"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/irfan/orion/internal/core"
	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/origin"
)

func TestCIFlake1352LocationThenTextSameBatchAlwaysInjects(t *testing.T) {
	for i := 0; i < 25; i++ {
		store := origin.NewStore(nil)
		loc := mediaUpdate(1, 77, 77, "location")
		textUpd := Update{UpdateID: 2, Message: &TGMessage{
			MessageID: 2, Chat: TGChat{ID: 77}, From: &TGUser{ID: 77},
			Text: "কাছে মসজিদ কোথায়?",
		}}
		fake := &streamFake{updates: []Update{loc, textUpd}}
		srv := httptest.NewServer(fake)
		g, err := NewTelegramGateway(testToken, WithBaseURL(srv.URL), WithAllowAll(time.Hour), WithOriginStore(store))
		if err != nil {
			srv.Close()
			t.Fatalf("iter %d: NewTelegramGateway: %v", i, err)
		}
		var mu sync.Mutex
		turns := 0
		var gotOK bool
		var gotOrigin origin.Origin
		handler := func(ctx context.Context, chatID int64, text string, images []model.ImageContent, emit func(core.ProgressEvent)) (string, *core.TurnStats, error) {
			mu.Lock()
			defer mu.Unlock()
			turns++
			gotOrigin, gotOK = origin.FromContext(ctx)
			return "ok", nil, nil
		}
		cancel, errCh := runPollStream(t, g, handler)
		waitFor(t, "turn after location share", func() bool {
			mu.Lock()
			defer mu.Unlock()
			return turns == 1
		})
		mu.Lock()
		ok, o := gotOK, gotOrigin
		mu.Unlock()
		if !ok || !o.HasCoords || o.Lat != 1.29 || o.Lon != 103.85 {
			t.Fatalf("iter %d: turn origin = %+v ok=%v, want shared coords injected (location stored before the following text turn)", i, o, ok)
		}
		// The ack must also precede the turn reply: by the time
		// the turn ran, the share was stored and acked.
		sent, _, _ := fake.snapshot()
		acked := false
		for _, m := range sent {
			if strings.Contains(m.Text, "📍") {
				acked = true
			}
		}
		if !acked {
			t.Fatalf("iter %d: no location ack sent before turn completed: %+v", i, sent)
		}
		stopPollStream(t, cancel, errCh)
		srv.Close()
	}
}

func TestCIFlake1352BusyReplyWaitsForPendingTurnMessageID(t *testing.T) {
	h := newS2FixGateway(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	st := h.gw.registerBusy(77, ctx, cancel, "first")
	// The card send is in flight: Telegram has created message
	// 4242 (the owner replies to it) but the gateway has not yet
	// processed the send response that notes the id.
	st.beginTurnMessageSend()
	upd := busyMsgReply(2, "also do this", 4242)
	consumed := make(chan bool, 1)
	go func() {
		consumed <- h.gw.handleBusyArrival(context.Background(), 77, st, upd, "also do this", false)
	}()
	// The decision must not be made (as "unrelated -> queue")
	// while the send is still pending.
	select {
	case c := <-consumed:
		t.Fatalf("busy arrival decided consumed=%v before the pending turn-message id was noted", c)
	case <-time.After(100 * time.Millisecond):
	}
	st.endTurnMessageSend(4242)
	select {
	case c := <-consumed:
		if !c {
			t.Fatal("reply to the turn's card was not consumed (steered) after its id was noted")
		}
	case <-time.After(scaledTimeout(5 * time.Second)):
		t.Fatal("busy arrival never decided after pending send completed")
	}
	if len(h.steers) != 1 || h.steers[0].text != "also do this" || h.steers[0].updateID != 2 {
		t.Errorf("steer calls = %v, want exactly one (77, also do this, 2)", h.steers)
	}
}

func TestCIFlake1352BusyReplyToOtherMessageStillQueuesAfterPending(t *testing.T) {
	h := newS2FixGateway(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	st := h.gw.registerBusy(77, ctx, cancel, "first")
	st.beginTurnMessageSend()
	upd := busyMsgReply(2, "new task", 987654)
	consumed := make(chan bool, 1)
	go func() {
		consumed <- h.gw.handleBusyArrival(context.Background(), 77, st, upd, "new task", false)
	}()
	st.endTurnMessageSend(4242) // the pending send was a different message
	select {
	case c := <-consumed:
		if c {
			t.Fatal("reply to an unrelated message was consumed (steered)")
		}
	case <-time.After(scaledTimeout(5 * time.Second)):
		t.Fatal("busy arrival never decided after pending send completed")
	}
	if len(h.steers) != 0 {
		t.Errorf("steer calls = %v, want none for an unrelated reply", h.steers)
	}
}
