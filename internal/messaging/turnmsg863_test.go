package messaging

import (
	"context"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/core"
	"github.com/irfan/orion/internal/model"
)

// turnmsg863 (owner order 2026-12-16): one task = ONE Telegram
// message edited in place showing progress; final state ONLY the
// response; extra messages only as many as a long final needs.
// Supersedes card-UX fresh-last (pointer + fresh final + card left
// standing = up to 3 messages for one tool turn).

func TestTurnMsg863ToolTurnOneMessageFinalOnlyResponse(t *testing.T) {
	fake := &streamFake{updates: []Update{
		{UpdateID: 1, Message: &TGMessage{MessageID: 1, Chat: TGChat{ID: 863}, Text: "audit", From: &TGUser{ID: 863}}},
	}}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	g := newTestGateway(t, srv)

	handler := func(ctx context.Context, chatID int64, text string, images []model.ImageContent, emit func(core.ProgressEvent)) (string, *core.TurnStats, error) {
		emit(core.ProgressEvent{Kind: core.EventTextDelta, Text: strings.Repeat("working on the audit, ", 6)})
		for i := 0; i < 3; i++ {
			args := mustJSONArgsForTest("command", fmt.Sprintf("echo %d", i))
			emit(started("shell_exec", args))
			emit(finished("shell_exec", args, nil))
		}
		emit(core.ProgressEvent{Kind: core.EventStepStarted, Step: 2})
		emit(core.ProgressEvent{Kind: core.EventTextDelta, Text: "FINAL ANSWER: all clear"})
		return "FINAL ANSWER: all clear", nil, nil
	}
	cancel, errCh := runPollStream(t, g, handler)
	defer stopPollStream(t, cancel, errCh)

	waitFor(t, "final state only the response", func() bool {
		_, edits, _ := fake.snapshot()
		return len(edits) > 0 && edits[len(edits)-1].Text == "FINAL ANSWER: all clear"
	})
	sent, edits, _ := fake.snapshot()
	if len(sent) != 1 {
		t.Fatalf("sent messages = %d, want exactly 1 for one task: %+v", len(sent), sent)
	}
	ownerID := sent[0].MsgID
	for _, e := range edits {
		if e.MessageID != ownerID {
			t.Fatalf("edit to message %d, want only owner message %d", e.MessageID, ownerID)
		}
		if strings.Contains(e.Text, "Final answer below") {
			t.Fatalf("pointer message remains: %q", e.Text)
		}
	}
	last := edits[len(edits)-1].Text
	if last != "FINAL ANSWER: all clear" {
		t.Fatalf("final state = %q, want only the response (no progress text)", last)
	}
}

func TestTurnMsg863LongFinalExtraChunksOnly(t *testing.T) {
	fake := &streamFake{updates: []Update{
		{UpdateID: 1, Message: &TGMessage{MessageID: 1, Chat: TGChat{ID: 864}, Text: "report", From: &TGUser{ID: 864}}},
	}}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	g := newTestGateway(t, srv)

	long := strings.Repeat("abcdefghij ", 500) // 5500 chars > 4096 limit
	handler := func(ctx context.Context, chatID int64, text string, images []model.ImageContent, emit func(core.ProgressEvent)) (string, *core.TurnStats, error) {
		args := mustJSONArgsForTest("command", "echo hi")
		emit(started("shell_exec", args))
		emit(finished("shell_exec", args, nil))
		return long, nil, nil
	}
	cancel, errCh := runPollStream(t, g, handler)
	defer stopPollStream(t, cancel, errCh)

	waitFor(t, "long final delivered", func() bool {
		sent, edits, _ := fake.snapshot()
		return len(sent) >= 2 && len(edits) > 0
	})
	sent, edits, _ := fake.snapshot()
	// Owner message (progress, edited to chunk 1) + exactly one
	// extra message for chunk 2. No card/pointer/fresh-final extras.
	if len(sent) != 2 {
		t.Fatalf("sent messages = %d, want 2 (owner + 1 long-final chunk): %d edits", len(sent), len(edits))
	}
	chunks := splitMessage(long)
	if len(chunks) != 2 {
		t.Fatalf("splitMessage chunks = %d, want 2 (test premise)", len(chunks))
	}
	if edits[len(edits)-1].Text != chunks[0] || edits[len(edits)-1].MessageID != sent[0].MsgID {
		t.Fatalf("chunk 1 not final edit of owner message")
	}
	if sent[1].Text != chunks[1] {
		t.Fatalf("extra message is not exactly chunk 2")
	}
}

// Vega turnmsg863 probe residual: an empty final must not burn
// (finalise) the owner message.
func TestTurnMsg863EmptyFinalDoesNotFinalise(t *testing.T) {
	o := newTurnMessage863(nil, context.Background(), 863)
	o.msgID = 42
	if o.finalPlain("") {
		t.Fatal("empty final reported delivered")
	}
	if o.isFinalised() {
		t.Fatal("empty final finalised the owner message")
	}
}
