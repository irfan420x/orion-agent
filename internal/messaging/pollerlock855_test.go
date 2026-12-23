package messaging

// pollerlock855 (P1 finding 8): PollStream returns promptly on ctx
// cancel and app Drain joins only the registered turn handler, so
// the handle tail (markDecided offset persistence, inbox finish,
// detached turn-job update) wrote into the data dir after the
// command returned — TempDir cleanup "directory not empty" in
// TestW3DaemonAndTelegramPollGatePrompts. WaitTurns is the bounded
// join for that tail; these tests pin it at the gateway seam.

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/irfan/orion/internal/core"
	"github.com/irfan/orion/internal/model"
)

// A blocked turn keeps WaitTurns false after PollStream has already
// returned; once released, WaitTurns returns true only after the
// handle tail persisted the decided offset — no sleep needed to
// observe it.
func TestWaitTurnsJoinsHandleTailAfterPollReturns(t *testing.T) {
	fake := newQueueFake()
	srv := httptest.NewServer(fake)
	defer srv.Close()
	dir := t.TempDir()
	g, err := NewTelegramGateway(testToken, WithBaseURL(srv.URL),
		WithAllowedChats(77), WithOffsetPersistence(dir))
	if err != nil {
		t.Fatal(err)
	}
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	handler := func(ctx context.Context, chatID int64, text string, images []model.ImageContent, emit func(core.ProgressEvent)) (string, *core.TurnStats, error) {
		entered <- struct{}{}
		<-release
		return "done", nil, nil
	}
	fake.enqueue(Update{UpdateID: 1, Message: &TGMessage{
		MessageID: 1, Chat: TGChat{ID: 77}, Text: "hi", From: &TGUser{ID: 77},
	}})
	cancel, errCh := runPollStream(t, g, handler)
	select {
	case <-entered:
	case <-time.After(scaledTimeout(5 * time.Second)):
		t.Fatal("turn handler never entered")
	}
	// PollStream returns promptly on cancel even with the turn
	// blocked (its contract is unchanged)…
	stopPollStream(t, cancel, errCh)
	// …but the turn work is still in flight, so the bounded join
	// must report not-idle instead of letting teardown race it.
	if g.WaitTurns(50 * time.Millisecond) {
		t.Fatal("WaitTurns = true while turn handler still blocked")
	}
	close(release)
	if !g.WaitTurns(scaledTimeout(5 * time.Second)) {
		t.Fatal("WaitTurns did not join the released turn")
	}
	// The tail ran before WaitTurns returned: the decided offset
	// is persisted, observable without any sleep.
	if got := g.Offset(); got != 2 {
		t.Fatalf("offset after WaitTurns = %d, want 2", got)
	}
	body, err := os.ReadFile(filepath.Join(dir, OffsetStateFileName))
	if err != nil {
		t.Fatalf("read persisted offset: %v", err)
	}
	if !strings.HasPrefix(string(body), "2") {
		t.Fatalf("persisted offset = %q, want it to start with 2", body)
	}
}

// A detached turn outlives its handle: WaitTurns must stay false
// until the detached body (and its turn-job update) finishes.
func TestWaitTurnsJoinsDetachedTurnBody(t *testing.T) {
	fake := newQueueFake()
	srv := httptest.NewServer(fake)
	defer srv.Close()
	dir := t.TempDir()
	g, err := NewTelegramGateway(testToken, WithBaseURL(srv.URL),
		WithAllowedChats(77), WithOffsetPersistence(dir),
		WithInboxPersistence(dir), WithDetachAfter(50*time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	var finished atomic.Bool
	handler := func(ctx context.Context, chatID int64, text string, images []model.ImageContent, emit func(core.ProgressEvent)) (string, *core.TurnStats, error) {
		entered <- struct{}{}
		<-release
		finished.Store(true)
		return "detached done", nil, nil
	}
	fake.enqueue(Update{UpdateID: 1, Message: &TGMessage{
		MessageID: 1, Chat: TGChat{ID: 77}, Text: "slow task", From: &TGUser{ID: 77},
	}})
	cancel, errCh := runPollStream(t, g, handler)
	select {
	case <-entered:
	case <-time.After(scaledTimeout(5 * time.Second)):
		t.Fatal("turn handler never entered")
	}
	// Let the detach window pass so the handle returns while the
	// body keeps running, then stop polling.
	waitFor(t, "detach ack recorded", func() bool { return g.Offset() == 2 })
	stopPollStream(t, cancel, errCh)
	if finished.Load() {
		t.Fatal("handler finished before release; test shape broken")
	}
	if g.WaitTurns(50 * time.Millisecond) {
		t.Fatal("WaitTurns = true while detached turn body still running")
	}
	close(release)
	if !g.WaitTurns(scaledTimeout(5 * time.Second)) {
		t.Fatal("WaitTurns did not join the detached turn body")
	}
	if !finished.Load() {
		t.Fatal("WaitTurns returned before the detached handler finished")
	}
}
