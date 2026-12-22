package messaging

import (
	"context"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/irfan/orion/internal/core"
	"github.com/irfan/orion/internal/model"
)

// taskid859 wiring pin: a Telegram turn handler must receive the
// full task identity (surface, chat, sender, update) in ctx, not
// only the bare update id — budget/permission/verify legs key on
// it, and the journal scopes replay to it.
func TestPollStreamPassesTaskIdentity859(t *testing.T) {
	fake := &streamFake{updates: []Update{{
		UpdateID: 100,
		Message: &TGMessage{
			MessageID: 1, Chat: TGChat{ID: 77},
			Text: "hi", From: &TGUser{ID: 77},
		},
	}}}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	g, err := NewTelegramGateway(testToken, WithBaseURL(srv.URL), WithAllowedChats(77))
	if err != nil {
		t.Fatal(err)
	}
	var got core.TaskIdentity
	var gotOK bool
	var calls int32
	handler := func(ctx context.Context, chatID int64, text string, images []model.ImageContent, emit func(core.ProgressEvent)) (string, *core.TurnStats, error) {
		got, gotOK = core.TaskIdentityFromContext(ctx)
		atomic.AddInt32(&calls, 1)
		return "ok", nil, nil
	}
	cancel, errCh := runPollStream(t, g, handler)
	defer stopPollStream(t, cancel, errCh)
	waitFor(t, "handler ran", func() bool { return atomic.LoadInt32(&calls) == 1 })
	want := core.TaskIdentity{Surface: "telegram", ChatID: 77, SenderID: 77, UpdateID: 100}
	if !gotOK || got != want {
		t.Errorf("handler identity = %+v, %v; want %+v, true", got, gotOK, want)
	}
}
