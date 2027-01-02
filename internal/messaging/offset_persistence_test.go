package messaging

// /restart double-restart via Telegram update replay (live
// 2026-12-12): the owner sent /restart, the bot replied
// "Restarting…" twice and the pid changed twice. Root cause: the
// getUpdates offset was in-memory only. Confirmation of an update
// happens only when a LATER getUpdates carries an offset past it,
// and /restart exits the process (42) on a 500ms-delayed signal —
// racing both markDecided (which runs after the reply send) and
// the confirming poll. When exit won, Telegram had never been told
// the /restart update was decided, the new process started at
// offset 0, and the update was re-delivered and re-executed.
//
// The fix has two halves, both tested here:
//   - the decided watermark is persisted (atomically) on every
//     advance and reloaded at gateway construction, so a restart
//     resumes past every decided update — general command/message
//     replay after a restart ends too, while an in-flight
//     (undecided) update is still re-delivered (at-least-once);
//   - /restart confirms its own update (decided + persisted)
//     BEFORE triggering the restart, so the exit can no longer
//     race the confirmation (exactly-once effect for /restart).

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"net/http/httptest"

	"github.com/irfan/orion/internal/core"
	"github.com/irfan/orion/internal/model"
)

func offsetFileValue(t *testing.T, dir string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, OffsetStateFileName))
	if err != nil {
		t.Fatalf("read offset state file: %v", err)
	}
	return strings.TrimSpace(string(raw))
}

// waitOffsetPersisted polls until g's durable watermark reaches
// want. PollStream deliberately does not wait for turn handlers
// on shutdown, so a test that simulates a crash/restart by
// cancelling polling leaves the "dead" process's handler alive
// in-process; releasing it from a defer lets its markDecided
// persist (CreateTemp+rename inside the data dir) race
// t.TempDir's RemoveAll cleanup — "directory not empty"
// (reproduced 2026-12-15: 19/200 + 15/200 in a -count=200 loop,
// and 1/3 of 5-package parallel runs). offsetPersisted is
// assigned under offsetPersistMu only after persistOffset
// returns, so observing want under the same mutex proves the
// write has finished and no writer remains in the dir.
func waitOffsetPersisted(t *testing.T, g *TelegramGateway, want int64) {
	t.Helper()
	// waitForLong, not waitFor: the persist fsyncs, and under
	// full-suite parallel load that can stall for seconds; the
	// condition, not the deadline, is what makes this exact.
	waitForLong(t, fmt.Sprintf("offset persisted to %d", want), func() bool {
		g.offsetPersistMu.Lock()
		defer g.offsetPersistMu.Unlock()
		return g.offsetPersisted == want
	})
}

// TestRestartUpdateNotReplayedAfterRestart simulates the live
// incident: a /restart update whose handler confirms the update
// and triggers the restart, then the process "exits" (ctx cancel)
// while the handler is still blocked after the confirm — i.e.
// before markDecided's defer and before any confirming poll can
// be relied on. A fresh gateway on the same data dir must resume
// past the /restart update and never dispatch it again, while
// still dispatching the next update.
func TestRestartUpdateNotReplayedAfterRestart(t *testing.T) {
	dir := t.TempDir()
	fake := newW2OffsetFake()
	srv := httptest.NewServer(fake)
	defer srv.Close()

	g1, err := NewTelegramGateway(testToken, WithBaseURL(srv.URL), WithAllowedChats(77), WithOffsetPersistence(dir))
	if err != nil {
		t.Fatal(err)
	}
	confirmed := make(chan error, 1)
	triggered := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseAll := func() { releaseOnce.Do(func() { close(release) }) }
	var restarts atomic.Int32
	handler1 := func(ctx context.Context, chatID int64, text string, images []model.ImageContent, emit func(core.ProgressEvent)) (string, *core.TurnStats, error) {
		// The /restart command path: confirm first, then trigger.
		confirmed <- g1.ConfirmCurrentUpdate(ctx)
		restarts.Add(1)
		close(triggered)
		<-release // process exit races everything after this point
		return "🔄 Restarting…", nil, nil
	}
	fake.enqueue(Update{UpdateID: 100, Message: &TGMessage{
		MessageID: 1, Chat: TGChat{ID: 77}, Text: "/restart", From: &TGUser{ID: 77},
	}})
	cancel1, errCh1 := runPollStream(t, g1, handler1)
	select {
	case err := <-confirmed:
		if err != nil {
			t.Fatalf("ConfirmCurrentUpdate: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("handler never confirmed the /restart update")
	}
	// The watermark past the /restart update is durable NOW, while
	// the handler is still blocked: exit cannot un-decide it.
	if got := offsetFileValue(t, dir); got != "101" {
		t.Fatalf("persisted offset while /restart handler blocked = %q, want 101", got)
	}
	// The handler signals only after restarts.Add(1), so this
	// receive is the happens-before edge the assert below needs:
	// without it the handler can be descheduled between the
	// confirmed send and the Add while the test cancels and
	// stops polling, reading restarts == 0 (CI race run
	// 53222024525).
	select {
	case <-triggered:
	case <-time.After(10 * time.Second):
		t.Fatal("handler never triggered the restart after confirming")
	}
	// Simulate the exit-42 restart: cancel polling, let the
	// handler unwind, then build the post-restart gateway.
	cancel1()
	releaseAll()
	stopPollStream(t, cancel1, errCh1)
	if got := restarts.Load(); got != 1 {
		t.Fatalf("restart triggered %d times before exit, want 1", got)
	}

	g2, err := NewTelegramGateway(testToken, WithBaseURL(srv.URL), WithAllowedChats(77), WithOffsetPersistence(dir))
	if err != nil {
		t.Fatal(err)
	}
	if got := g2.Offset(); got != 101 {
		t.Fatalf("post-restart gateway offset = %d, want 101 (resumed from disk)", got)
	}
	var dispatched []string
	var mu sync.Mutex
	handler2 := func(ctx context.Context, chatID int64, text string, images []model.ImageContent, emit func(core.ProgressEvent)) (string, *core.TurnStats, error) {
		mu.Lock()
		dispatched = append(dispatched, text)
		mu.Unlock()
		return "ok", nil, nil
	}
	fake.enqueue(Update{UpdateID: 101, Message: &TGMessage{
		MessageID: 2, Chat: TGChat{ID: 77}, Text: "hello again", From: &TGUser{ID: 77},
	}})
	cancel2, errCh2 := runPollStream(t, g2, handler2)
	defer stopPollStream(t, cancel2, errCh2)
	waitFor(t, "next update dispatched after restart", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(dispatched) == 1
	})
	mu.Lock()
	got := dispatched[0]
	mu.Unlock()
	if got != "hello again" {
		t.Fatalf("post-restart dispatched %q, want only the new update (the /restart update must not replay)", got)
	}
	// Drain the post-restart turn's markDecided persist before
	// TempDir cleanup (see waitOffsetPersisted).
	waitOffsetPersisted(t, g2, 102)
}

// TestInFlightUpdateStillRedeliveredAfterCrash is the at-least-once
// half: a normal turn still in flight when the process dies must
// NOT be persisted past, so the next gateway re-dispatches it.
func TestInFlightUpdateStillRedeliveredAfterCrash(t *testing.T) {
	dir := t.TempDir()
	fake := newW2OffsetFake()
	srv := httptest.NewServer(fake)
	defer srv.Close()

	g1, err := NewTelegramGateway(testToken, WithBaseURL(srv.URL), WithAllowedChats(77), WithOffsetPersistence(dir))
	if err != nil {
		t.Fatal(err)
	}
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseAll := func() { releaseOnce.Do(func() { close(release) }) }
	handler1 := func(ctx context.Context, chatID int64, text string, images []model.ImageContent, emit func(core.ProgressEvent)) (string, *core.TurnStats, error) {
		entered <- struct{}{}
		<-release
		return "done", nil, nil
	}
	fake.enqueue(Update{UpdateID: 50, Message: &TGMessage{
		MessageID: 1, Chat: TGChat{ID: 77}, Text: "slow turn", From: &TGUser{ID: 77},
	}})
	cancel1, errCh1 := runPollStream(t, g1, handler1)
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("handler never entered")
	}
	// In flight = undecided: the persisted watermark may sit AT
	// the update (confirming only earlier ids) but never past it.
	if got := offsetFileValue(t, dir); got != "50" {
		t.Fatalf("persisted offset while turn in flight = %q, want 50 (not past the undecided update)", got)
	}
	cancel1() // crash: polling stops, handler never completes in this process
	stopPollStream(t, cancel1, errCh1)
	defer releaseAll()

	g2, err := NewTelegramGateway(testToken, WithBaseURL(srv.URL), WithAllowedChats(77), WithOffsetPersistence(dir))
	if err != nil {
		t.Fatal(err)
	}
	if got := g2.Offset(); got != 50 {
		t.Fatalf("post-crash gateway offset = %d, want 50", got)
	}
	var redispatched atomic.Int32
	handler2 := func(ctx context.Context, chatID int64, text string, images []model.ImageContent, emit func(core.ProgressEvent)) (string, *core.TurnStats, error) {
		redispatched.Add(1)
		return "done", nil, nil
	}
	cancel2, errCh2 := runPollStream(t, g2, handler2)
	defer stopPollStream(t, cancel2, errCh2)
	waitFor(t, "in-flight update re-dispatched after crash", func() bool { return redispatched.Load() == 1 })
	waitFor(t, "offset persisted past completed re-run", func() bool {
		raw, err := os.ReadFile(filepath.Join(dir, OffsetStateFileName))
		return err == nil && strings.TrimSpace(string(raw)) == "51"
	})
	waitOffsetPersisted(t, g2, 51)
	// The crashed process's handler is still blocked in-process:
	// release it now and drain its late markDecided persist
	// before TempDir cleanup instead of from the defer above
	// (see waitOffsetPersisted).
	releaseAll()
	waitOffsetPersisted(t, g1, 51)
}

// TestPersistedOffsetStaysBehindSlowTurn pins the contiguous-run
// rule on disk: a fast update completing behind a slow earlier
// one must not move the persisted watermark past the slow one.
func TestPersistedOffsetStaysBehindSlowTurn(t *testing.T) {
	dir := t.TempDir()
	fake := newW2OffsetFake()
	srv := httptest.NewServer(fake)
	defer srv.Close()

	g, err := NewTelegramGateway(testToken, WithBaseURL(srv.URL), WithAllowedChats(77, 78), WithOffsetPersistence(dir))
	if err != nil {
		t.Fatal(err)
	}
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseAll := func() { releaseOnce.Do(func() { close(release) }) }
	handler := func(ctx context.Context, chatID int64, text string, images []model.ImageContent, emit func(core.ProgressEvent)) (string, *core.TurnStats, error) {
		if text == "slow" {
			<-release
		}
		return "done", nil, nil
	}
	fake.enqueue(Update{UpdateID: 60, Message: &TGMessage{
		MessageID: 1, Chat: TGChat{ID: 77}, Text: "slow", From: &TGUser{ID: 77},
	}})
	fake.enqueue(Update{UpdateID: 61, Message: &TGMessage{
		MessageID: 2, Chat: TGChat{ID: 78}, Text: "fast", From: &TGUser{ID: 78},
	}})
	cancel, errCh := runPollStream(t, g, handler)
	defer func() {
		releaseAll()
		stopPollStream(t, cancel, errCh)
	}()
	// The fast turn's reply proves it completed while the slow
	// one is still running, but markDecided (and its persist)
	// runs after the reply send — poll for the persisted state
	// instead of asserting it immediately after the reply.
	waitFor(t, "fast reply sent", func() bool { return len(fake.sentSnapshot()) >= 1 })
	// Watermark 60 (contiguous, behind the slow turn); the fast
	// turn's id persists as decided-ahead so it cannot replay.
	waitFor(t, "persisted watermark 60 with decided-ahead 61", func() bool {
		raw, err := os.ReadFile(filepath.Join(dir, OffsetStateFileName))
		return err == nil && strings.TrimSpace(string(raw)) == "60\n61"
	})
	releaseAll()
	waitFor(t, "persisted offset past both turns", func() bool {
		raw, err := os.ReadFile(filepath.Join(dir, OffsetStateFileName))
		return err == nil && strings.TrimSpace(string(raw)) == "62"
	})
	waitOffsetPersisted(t, g, 62)
}

// TestCorruptOffsetFileStartsFromZero: a torn/tampered offset file
// must fail safe toward replay (offset 0, at-least-once), never
// toward skipping updates, and must say so in the log.
func TestCorruptOffsetFileStartsFromZero(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, OffsetStateFileName), []byte("not-a-number\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	fake := newW2OffsetFake()
	srv := httptest.NewServer(fake)
	defer srv.Close()
	var mu sync.Mutex
	var logs []string
	g, err := NewTelegramGateway(testToken, WithBaseURL(srv.URL), WithAllowedChats(77),
		WithLogger(func(format string, args ...any) {
			mu.Lock()
			logs = append(logs, fmt.Sprintf(format, args...))
			mu.Unlock()
		}),
		WithOffsetPersistence(dir))
	if err != nil {
		t.Fatal(err)
	}
	if got := g.Offset(); got != 0 {
		t.Fatalf("offset with corrupt state file = %d, want 0 (replay-safe)", got)
	}
	handler := func(ctx context.Context, chatID int64, text string, images []model.ImageContent, emit func(core.ProgressEvent)) (string, *core.TurnStats, error) {
		return "ok", nil, nil
	}
	cancel, errCh := runPollStream(t, g, handler)
	stopPollStream(t, cancel, errCh)
	mu.Lock()
	defer mu.Unlock()
	found := false
	for _, l := range logs {
		if strings.Contains(l, OffsetStateFileName) {
			found = true
		}
	}
	if !found {
		t.Fatalf("no log line naming the corrupt offset file; logs: %v", logs)
	}
}

// TestRestartCommandConfirmsBeforeTriggering pins the command-layer
// order: /restart confirms (decides + persists) its own update
// before signalling the restart, and a confirm failure refuses
// the restart instead of risking a replay loop.
func TestRestartCommandConfirmsBeforeTriggering(t *testing.T) {
	var order []string
	env := &CommandEnv{
		ChatID: 77,
		ConfirmCurrentUpdate: func(ctx context.Context) error {
			order = append(order, "confirm")
			return nil
		},
		Restart: func() { order = append(order, "restart") },
	}
	reply, handled, err := DefaultRegistry(env).Dispatch(context.Background(), env, "/restart")
	if err != nil || !handled {
		t.Fatalf("Dispatch /restart: handled=%v err=%v", handled, err)
	}
	if !strings.Contains(reply, "Restarting") {
		t.Fatalf("reply = %q, want the restarting notice", reply)
	}
	if len(order) != 2 || order[0] != "confirm" || order[1] != "restart" {
		t.Fatalf("order = %v, want [confirm restart]", order)
	}

	restarted := false
	env2 := &CommandEnv{
		ChatID:               77,
		ConfirmCurrentUpdate: func(ctx context.Context) error { return errors.New("disk full") },
		Restart:              func() { restarted = true },
	}
	reply, handled, err = DefaultRegistry(env2).Dispatch(context.Background(), env2, "/restart")
	if err != nil || !handled {
		t.Fatalf("Dispatch /restart (confirm fails): handled=%v err=%v", handled, err)
	}
	if restarted {
		t.Fatal("restart triggered despite confirm failure — the update would replay after restart")
	}
	if !strings.Contains(reply, "not restarting") {
		t.Fatalf("reply = %q, want an honest not-restarting refusal", reply)
	}
}

// TestRestartBehindSlowTurnNotReplayed is the hard exactly-once
// case: an earlier turn is still in flight when /restart confirms,
// so the contiguous watermark cannot pass the /restart update.
// The decided-ahead set must persist too — after the restart the
// slow turn replays (at-least-once) but /restart does not.
func TestRestartBehindSlowTurnNotReplayed(t *testing.T) {
	dir := t.TempDir()
	fake := newW2OffsetFake()
	srv := httptest.NewServer(fake)
	defer srv.Close()

	g1, err := NewTelegramGateway(testToken, WithBaseURL(srv.URL), WithAllowedChats(77, 78), WithOffsetPersistence(dir))
	if err != nil {
		t.Fatal(err)
	}
	slowEntered := make(chan struct{}, 1)
	confirmed := make(chan error, 1)
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseAll := func() { releaseOnce.Do(func() { close(release) }) }
	defer releaseAll()
	handler1 := func(ctx context.Context, chatID int64, text string, images []model.ImageContent, emit func(core.ProgressEvent)) (string, *core.TurnStats, error) {
		if text == "slow" {
			slowEntered <- struct{}{}
			<-release
			return "done", nil, nil
		}
		confirmed <- g1.ConfirmCurrentUpdate(ctx)
		return "🔄 Restarting…", nil, nil
	}
	fake.enqueue(Update{UpdateID: 200, Message: &TGMessage{
		MessageID: 1, Chat: TGChat{ID: 78}, Text: "slow", From: &TGUser{ID: 78},
	}})
	fake.enqueue(Update{UpdateID: 201, Message: &TGMessage{
		MessageID: 2, Chat: TGChat{ID: 77}, Text: "/restart", From: &TGUser{ID: 77},
	}})
	cancel1, errCh1 := runPollStream(t, g1, handler1)
	select {
	case <-slowEntered:
	case <-time.After(10 * time.Second):
		t.Fatal("slow handler never entered")
	}
	select {
	case err := <-confirmed:
		if err != nil {
			t.Fatalf("ConfirmCurrentUpdate behind slow turn: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("/restart handler never confirmed")
	}
	// Watermark stays at the slow update; the /restart id rides
	// along as decided-ahead.
	raw, err := os.ReadFile(filepath.Join(dir, OffsetStateFileName))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(raw)); got != "200\n201" {
		t.Fatalf("persisted offset state = %q, want watermark 200 with decided-ahead 201", got)
	}
	cancel1() // exit-42: slow turn never completes in this process
	stopPollStream(t, cancel1, errCh1)

	g2, err := NewTelegramGateway(testToken, WithBaseURL(srv.URL), WithAllowedChats(77, 78), WithOffsetPersistence(dir))
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var dispatched []string
	handler2 := func(ctx context.Context, chatID int64, text string, images []model.ImageContent, emit func(core.ProgressEvent)) (string, *core.TurnStats, error) {
		mu.Lock()
		dispatched = append(dispatched, text)
		mu.Unlock()
		return "done", nil, nil
	}
	cancel2, errCh2 := runPollStream(t, g2, handler2)
	defer stopPollStream(t, cancel2, errCh2)
	// waitForLong: observed once timing out at waitFor's 5s
	// under load (2026-12-15 count loop); re-dispatch involves
	// the poll loop, reply send and card finalisation, none of
	// which has a 5s latency contract.
	waitForLong(t, "slow turn re-dispatched, watermark past both", func() bool {
		mu.Lock()
		n := len(dispatched)
		mu.Unlock()
		return n == 1 && g2.Offset() == 202
	})
	mu.Lock()
	got := dispatched[0]
	mu.Unlock()
	if got != "slow" {
		t.Fatalf("post-restart dispatched %q, want only the slow turn re-run (no /restart replay)", got)
	}
	// Drain both markDecided persists before TempDir cleanup:
	// g2's re-run turn, and the pre-restart slow handler still
	// blocked in-process — release it now instead of from the
	// defer above (see waitOffsetPersisted).
	waitOffsetPersisted(t, g2, 202)
	releaseAll()
	waitOffsetPersisted(t, g1, 202)
}

// TestStaleAdvanceCannotOverwriteConfirmedOffset is the reviewer
// blocker on the first cut of this fix: advanceOffsetToAhead lifted
// next to g.offset BEFORE taking offsetPersistMu and never re-lifted
// inside, so a stale concurrent advance could persist a lower value
// over a confirmed one (via an ahead-merge change, or via the
// dirty-retry flag) — reopening the double-restart. Deterministic:
// hold offsetPersistMu, launch the stale advance, move
// offset/persisted/file to 102 as the winning advance would, then
// release and assert the file stays at 102.
func TestStaleAdvanceCannotOverwriteConfirmedOffset(t *testing.T) {
	dir := t.TempDir()
	g, err := NewTelegramGateway(testToken, WithOffsetPersistence(dir))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, OffsetStateFileName)

	runStale := func(stale func() error, dirty bool) {
		t.Helper()
		// Fresh pre-race state: watermark 100 everywhere.
		g.mu.Lock()
		g.offset = 100
		g.mu.Unlock()
		g.offsetPersistMu.Lock()
		g.offsetPersisted = 100
		g.offsetAhead = map[int64]bool{}
		g.offsetPersistDirty = false
		if err := os.WriteFile(path, []byte("100\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { done <- stale() }()
		// The stale advance lifts g.offset to 101 before blocking
		// on offsetPersistMu; seeing 101 proves its next is captured.
		waitFor(t, "stale advance captured next=101", func() bool { return g.Offset() == 101 })
		// The winning advance confirms 102 while the stale one waits.
		g.mu.Lock()
		g.offset = 102
		g.mu.Unlock()
		g.offsetPersisted = 102
		g.offsetPersistDirty = dirty
		if err := os.WriteFile(path, []byte("102\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		g.offsetPersistMu.Unlock()
		if err := <-done; err != nil {
			t.Fatalf("stale advance: %v", err)
		}
		if got := offsetFileValue(t, dir); got != "102" {
			t.Fatalf("persisted offset after stale advance (dirty=%v) = %q, want 102 (never backwards)", dirty, got)
		}
		g.offsetPersistMu.Lock()
		persisted := g.offsetPersisted
		g.offsetPersistMu.Unlock()
		if persisted != 102 {
			t.Fatalf("offsetPersisted after stale advance (dirty=%v) = %d, want 102", dirty, persisted)
		}
		if got := g.Offset(); got != 102 {
			t.Fatalf("offset after stale advance (dirty=%v) = %d, want 102", dirty, got)
		}
	}

	// Ahead-merge variant: the stale snapshot carries decided id
	// 101, which used to mark the write changed at next=101.
	runStale(func() error { return g.advanceOffsetToAhead(101, []int64{101}) }, false)
	// Dirty-retry variant: a failed later persist sets dirty, which
	// used to force the stale next=101 write.
	runStale(func() error { return g.advanceOffsetTo(101) }, true)
}

// TestDecidedAtWatermarkDoesNotStallPolling is the liveness warning:
// the loader accepts a decided-ahead id equal to the watermark, and
// a gap-jump can land nextConfirm on a seeded decided id. The
// dispatch skip for a decided update made no progress and never
// called markDecided, so with nothing newer in the batch the loop
// re-fetched the same decided updates every second forever. The
// contiguous decided run must be consumed after seeding and after a
// gap-jump, with no re-dispatch.
func TestDecidedAtWatermarkDoesNotStallPolling(t *testing.T) {
	run := func(t *testing.T, state string, decidedID, wantOffset int64) {
		t.Helper()
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, OffsetStateFileName), []byte(state), 0o600); err != nil {
			t.Fatal(err)
		}
		fake := newW2OffsetFake()
		srv := httptest.NewServer(fake)
		defer srv.Close()
		g, err := NewTelegramGateway(testToken, WithBaseURL(srv.URL), WithAllowedChats(77), WithOffsetPersistence(dir))
		if err != nil {
			t.Fatal(err)
		}
		var dispatched atomic.Int32
		handler := func(ctx context.Context, chatID int64, text string, images []model.ImageContent, emit func(core.ProgressEvent)) (string, *core.TurnStats, error) {
			dispatched.Add(1)
			return "ok", nil, nil
		}
		// Only the already-decided update is on offer: polling must
		// consume it and move the watermark past it unaided.
		fake.enqueue(Update{UpdateID: decidedID, Message: &TGMessage{
			MessageID: 1, Chat: TGChat{ID: 77}, Text: "/restart", From: &TGUser{ID: 77},
		}})
		cancel, errCh := runPollStream(t, g, handler)
		defer stopPollStream(t, cancel, errCh)
		waitFor(t, "watermark consumed decided-at-watermark run", func() bool {
			return g.Offset() == wantOffset && offsetFileValue(t, dir) == fmt.Sprint(wantOffset)
		})
		if got := dispatched.Load(); got != 0 {
			t.Fatalf("decided update re-dispatched %d times, want 0", got)
		}
		// And the next real update still flows.
		fake.enqueue(Update{UpdateID: wantOffset, Message: &TGMessage{
			MessageID: 2, Chat: TGChat{ID: 77}, Text: "hello", From: &TGUser{ID: 77},
		}})
		waitFor(t, "next update dispatched", func() bool { return dispatched.Load() == 1 })
		// Drain that turn's markDecided persist before TempDir
		// cleanup (see waitOffsetPersisted).
		waitOffsetPersisted(t, g, wantOffset+1)
	}
	// Seeding: watermark 100 with decided-ahead 100,101 (contiguous
	// run at the watermark) consumes to 102.
	run(t, "100\n100\n101\n", 100, 102)
	// Gap-jump: watermark 100, decided-ahead 105, batch starts at
	// 105 — the jump lands nextConfirm on the decided id.
	run(t, "100\n105\n", 105, 106)
}

// TestOversizedOffsetFileIsCorruptNotLoaded caps the loader: an
// unbounded read / ahead set from a tampered state file must fail
// safe (offset 0, replay) and the corrupt log must not echo the
// whole file.
func TestOversizedOffsetFileIsCorruptNotLoaded(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, OffsetStateFileName)
	if err := os.WriteFile(path, []byte(strings.Repeat("9", 1<<20)), 0o600); err != nil {
		t.Fatal(err)
	}
	g, err := NewTelegramGateway(testToken, WithOffsetPersistence(dir))
	if err != nil {
		t.Fatal(err)
	}
	if got := g.Offset(); got != 0 {
		t.Fatalf("offset with oversized state file = %d, want 0 (replay-safe)", got)
	}
	if g.offsetLoadErr == nil {
		t.Fatal("oversized state file produced no load error")
	}
	if n := len(g.offsetLoadErr.Error()); n > 512 {
		t.Fatalf("corrupt-state error is %d chars, want truncated (<=512)", n)
	}

	// Ahead-count cap: a syntactically valid file with an absurd
	// decided-ahead set is corrupt too, not loaded.
	var b strings.Builder
	b.WriteString("100\n")
	for id := int64(101); id <= 20100; id++ {
		fmt.Fprintf(&b, "%d\n", id)
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	g2, err := NewTelegramGateway(testToken, WithOffsetPersistence(dir))
	if err != nil {
		t.Fatal(err)
	}
	if got := g2.Offset(); got != 0 {
		t.Fatalf("offset with huge decided-ahead set = %d, want 0 (replay-safe)", got)
	}
	if g2.offsetLoadErr == nil {
		t.Fatal("huge decided-ahead set produced no load error")
	}
}
