// Telegram claim TOCTOU regression (fork audit 80caf146).
//
// Dispatch checks isDecided(id) and only later claims the update
// with markInFlight(id), under separate lock acquisitions. If the
// first handler completes in between — markDecided sets
// decided[id] and deletes inFlight[id] — a claim that only checks
// inFlight succeeds, and the same update runs a second time. The
// claim must therefore reject decided ids atomically, under the
// same lock acquisition as the in-flight check.
//
// Both tests drive the exact interleaving deterministically with
// channels: the first handler blocks, a re-fetch of the same
// update reaches its claim attempt and is held there by
// claimRaceTestHook, the first handler is released and decides
// the update (offset advances past it), and only then is the held
// claim allowed to proceed. The handler must run exactly once.
// On the pre-fix code both tests FAIL with the handler running
// twice; with the atomic decided||inFlight guard they pass.
package messaging

import (
	"context"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/irfan/orion/internal/core"
	"github.com/irfan/orion/internal/model"
)

// claimRaceGate holds the SECOND claim attempt for update 1 (the
// re-fetch) open until the test releases it, signalling when the
// attempt is parked. Later attempts pass straight through.
type claimRaceGate struct {
	attempts atomic.Int32
	parked   chan struct{}
	release  chan struct{}
	once     sync.Once
}

func newClaimRaceGate() *claimRaceGate {
	return &claimRaceGate{
		parked:  make(chan struct{}),
		release: make(chan struct{}),
	}
}

func (g *claimRaceGate) hook(id int64) {
	if id != 1 {
		return
	}
	if g.attempts.Add(1) == 2 {
		close(g.parked)
		<-g.release
	}
}

func (g *claimRaceGate) open() {
	g.once.Do(func() { close(g.release) })
}

// finishClaimRace releases the blocked first handler, waits until
// update 1 is decided (the offset watermark passes it), lets the
// parked re-fetch claim proceed, and asserts the handler ran
// exactly once even after further poll cycles.
func finishClaimRace(t *testing.T, g *TelegramGateway, gate *claimRaceGate, releaseHandler chan struct{}, runs *atomic.Int32) {
	t.Helper()
	select {
	case <-gate.parked:
	case <-time.After(scaledTimeout(5 * time.Second)):
		t.Fatal("re-fetch claim attempt never parked; interleaving not reached")
	}
	close(releaseHandler)
	waitFor(t, "update 1 decided (offset past it)", func() bool {
		return g.Offset() == 2
	})
	gate.open()
	// Give a wrongly-claimed duplicate handler ample time to run,
	// across several poll cycles.
	time.Sleep(500 * time.Millisecond)
	if got := runs.Load(); got != 1 {
		t.Errorf("handler ran %d times for update 1, want exactly 1 (claim TOCTOU duplicate)", got)
	}
}

func TestTelegramClaimRaceMessageRunsOnce(t *testing.T) {
	fake := newQueueFake()
	srv := httptest.NewServer(fake)
	defer srv.Close()
	g, err := NewTelegramGateway(testToken, WithBaseURL(srv.URL), WithAllowedChats(77))
	if err != nil {
		t.Fatal(err)
	}
	gate := newClaimRaceGate()
	claimRaceTestHook = gate.hook
	defer func() { claimRaceTestHook = nil }()

	var runs atomic.Int32
	started := make(chan struct{})
	releaseHandler := make(chan struct{})
	var startOnce sync.Once
	turnHandler := func(ctx context.Context, chatID int64, text string, images []model.ImageContent, emit func(core.ProgressEvent)) (string, *core.TurnStats, error) {
		if runs.Add(1) == 1 {
			startOnce.Do(func() { close(started) })
			<-releaseHandler
		}
		return "done", nil, nil
	}
	cancel, errCh := runPollStream(t, g, turnHandler)
	defer func() {
		gate.open()
		stopPollStream(t, cancel, errCh)
	}()

	fake.enqueue(Update{UpdateID: 1, Message: &TGMessage{
		MessageID: 1, Chat: TGChat{ID: 77},
		Text: "hello", From: &TGUser{ID: 77},
	}})
	select {
	case <-started:
	case <-time.After(scaledTimeout(5 * time.Second)):
		t.Fatal("first message handler never started")
	}
	finishClaimRace(t, g, gate, releaseHandler, &runs)
}

func TestTelegramClaimRaceCallbackRunsOnce(t *testing.T) {
	fake := newQueueFake()
	srv := httptest.NewServer(fake)
	defer srv.Close()
	g, err := NewTelegramGateway(testToken, WithBaseURL(srv.URL), WithAllowedChats(77))
	if err != nil {
		t.Fatal(err)
	}
	gate := newClaimRaceGate()
	claimRaceTestHook = gate.hook
	defer func() { claimRaceTestHook = nil }()

	var runs atomic.Int32
	started := make(chan struct{})
	releaseHandler := make(chan struct{})
	var startOnce sync.Once
	if err := g.SetCallbackHandler(func(ctx context.Context, q TGCallbackQuery) error {
		if runs.Add(1) == 1 {
			startOnce.Do(func() { close(started) })
			<-releaseHandler
		}
		return g.AnswerCallbackQuery(ctx, q.ID, "ok")
	}); err != nil {
		t.Fatal(err)
	}
	turnHandler := func(ctx context.Context, chatID int64, text string, images []model.ImageContent, emit func(core.ProgressEvent)) (string, *core.TurnStats, error) {
		return "done", nil, nil
	}
	cancel, errCh := runPollStream(t, g, turnHandler)
	defer func() {
		gate.open()
		stopPollStream(t, cancel, errCh)
	}()

	fake.enqueue(Update{UpdateID: 1, CallbackQuery: &TGCallbackQuery{
		ID:      "cb-claim-race",
		From:    &TGUser{ID: 77},
		Message: &TGMessage{MessageID: 1, Chat: TGChat{ID: 77}},
		Data:    "perm:approve:0123456789abcdef",
	}})
	select {
	case <-started:
	case <-time.After(scaledTimeout(5 * time.Second)):
		t.Fatal("first callback handler never started")
	}
	finishClaimRace(t, g, gate, releaseHandler, &runs)
}
