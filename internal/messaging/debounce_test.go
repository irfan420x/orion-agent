package messaging

import (
	"context"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/irfan/orion/internal/core"
	"github.com/irfan/orion/internal/model"
)

func textUpdate(id, chatID, fromID int64, text string) Update {
	return Update{UpdateID: id, Message: &TGMessage{
		MessageID: id, Chat: TGChat{ID: chatID}, From: &TGUser{ID: fromID}, Text: text,
	}}
}

func TestMergeDebouncedUpdatesOrderAndReplyTo(t *testing.T) {
	a := textUpdate(1, 77, 77, "first part")
	a.Message.ReplyToMessage = &TGReplyMessage{MessageID: 10}
	b := textUpdate(2, 77, 77, "second part")
	merged := mergeDebouncedUpdates([]Update{a, b})
	if merged.Message.Text != "first part\nsecond part" {
		t.Errorf("merged text = %q", merged.Message.Text)
	}
	if merged.UpdateID != 1 || merged.Message.ReplyToID() != 10 {
		t.Errorf("merged id/reply = %d/%d, want 1/10", merged.UpdateID, merged.Message.ReplyToID())
	}
	// A later part's reply target wins (follow-up about the run).
	b.Message.ReplyToMessage = &TGReplyMessage{MessageID: 20}
	if got := mergeDebouncedUpdates([]Update{a, b}).Message.ReplyToID(); got != 20 {
		t.Errorf("merged reply = %d, want 20", got)
	}
	// Originals are not mutated.
	if a.Message.Text != "first part" {
		t.Errorf("original mutated: %q", a.Message.Text)
	}
}

func TestDebouncerQuietWindowResetsAndCloseDrops(t *testing.T) {
	var mu sync.Mutex
	var flushed [][]Update
	d := newDebouncer(200*time.Millisecond, func(key debounceKey, parts []Update) {
		mu.Lock()
		flushed = append(flushed, parts)
		mu.Unlock()
	}, nil)
	key := debounceKey{chatID: 77, senderID: 77}
	if !d.add(key, textUpdate(1, 77, 77, "one")) {
		t.Fatal("add refused")
	}
	time.Sleep(120 * time.Millisecond)
	d.add(key, textUpdate(2, 77, 77, "two"))
	time.Sleep(120 * time.Millisecond) // 240ms after first, 120 after second: still quiet-waiting
	mu.Lock()
	n := len(flushed)
	mu.Unlock()
	if n != 0 {
		t.Fatalf("flushed %d times before quiet window elapsed", n)
	}
	waitFor(t, "debounce flush", func() bool { mu.Lock(); defer mu.Unlock(); return len(flushed) == 1 })
	mu.Lock()
	parts := flushed[0]
	mu.Unlock()
	if len(parts) != 2 || parts[0].Message.Text != "one" || parts[1].Message.Text != "two" {
		t.Errorf("flushed parts = %+v", parts)
	}
	// Close drops pending without flushing (undecided: redelivered).
	d.add(key, textUpdate(3, 77, 77, "three"))
	d.close()
	time.Sleep(300 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if len(flushed) != 1 {
		t.Errorf("close flushed pending: %d flushes", len(flushed))
	}
}

func TestMessageDebounceEnv(t *testing.T) {
	t.Setenv("ORION_MESSAGE_DEBOUNCE_MS", "")
	if got := MessageDebounceFromEnv(); got != DefaultMessageDebounce {
		t.Errorf("unset env = %v, want default %v", got, DefaultMessageDebounce)
	}
	if DefaultMessageDebounce != 2*time.Second {
		t.Errorf("DefaultMessageDebounce = %v, want 2s (owner spec)", DefaultMessageDebounce)
	}
	t.Setenv("ORION_MESSAGE_DEBOUNCE_MS", "0")
	if got := MessageDebounceFromEnv(); got != 0 {
		t.Errorf("0 env = %v, want disabled", got)
	}
	t.Setenv("ORION_MESSAGE_DEBOUNCE_MS", "500")
	if got := MessageDebounceFromEnv(); got != 500*time.Millisecond {
		t.Errorf("500 env = %v", got)
	}
	t.Setenv("ORION_MESSAGE_DEBOUNCE_MS", "bogus")
	if got := MessageDebounceFromEnv(); got != DefaultMessageDebounce {
		t.Errorf("bogus env = %v, want default", got)
	}
}

type debounceTurnRecorder struct {
	mu    sync.Mutex
	texts []string
}

func (r *debounceTurnRecorder) handler() TurnFunc {
	return func(ctx context.Context, chatID int64, text string, images []model.ImageContent, emit func(core.ProgressEvent)) (string, *core.TurnStats, error) {
		r.mu.Lock()
		r.texts = append(r.texts, text)
		r.mu.Unlock()
		return "ok", nil, nil
	}
}
func (r *debounceTurnRecorder) snapshot() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.texts...)
}

func debounceGateway(t *testing.T, srv *httptest.Server, window time.Duration) *TelegramGateway {
	t.Helper()
	g, err := NewTelegramGateway(testToken, WithBaseURL(srv.URL), WithAllowAll(time.Hour), WithMessageDebounce(window))
	if err != nil {
		t.Fatalf("NewTelegramGateway: %v", err)
	}
	return g
}

func TestPollStreamDebounceCoalescesRapidTextsIntoOneTurn(t *testing.T) {
	fake := &streamFake{updates: []Update{
		textUpdate(1, 77, 77, "big message part one"),
		textUpdate(2, 77, 77, "part two"),
	}}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	rec := &debounceTurnRecorder{}
	cancel, errCh := runPollStream(t, debounceGateway(t, srv, 200*time.Millisecond), rec.handler())
	defer stopPollStream(t, cancel, errCh)
	waitFor(t, "one coalesced turn", func() bool { return len(rec.snapshot()) == 1 })
	// Give a wrong second turn a chance to appear.
	time.Sleep(400 * time.Millisecond)
	got := rec.snapshot()
	if len(got) != 1 || got[0] != "big message part one\npart two" {
		t.Errorf("turns = %q, want one coalesced turn in order", got)
	}
	// Typing indicator shown during the window.
	_, _, actions := fake.snapshot()
	if len(actions) == 0 {
		t.Error("no typing action during debounce window")
	}
}

func TestPollStreamDebounceCommandBypassesAndFlushesFirst(t *testing.T) {
	fake := &streamFake{updates: []Update{
		textUpdate(1, 77, 77, "hello there"),
		textUpdate(2, 77, 77, "/new"),
	}}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	rec := &debounceTurnRecorder{}
	cancel, errCh := runPollStream(t, debounceGateway(t, srv, 5*time.Second), rec.handler())
	defer stopPollStream(t, cancel, errCh)
	// Both turns must run promptly despite the 5s window: the
	// command bypasses, and the pending text flushes ahead of it.
	waitFor(t, "pending + command turns", func() bool { return len(rec.snapshot()) == 2 })
	got := rec.snapshot()
	if got[0] != "hello there" || got[1] != "/new" {
		t.Errorf("turn order = %q, want [hello there /new] unmerged", got)
	}
}

func TestPollStreamDebounceDoesNotMergeDifferentSenders(t *testing.T) {
	fake := &streamFake{updates: []Update{
		textUpdate(1, 77, 100, "from alice"),
		textUpdate(2, 77, 200, "from bob"),
	}}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	rec := &debounceTurnRecorder{}
	cancel, errCh := runPollStream(t, debounceGateway(t, srv, 200*time.Millisecond), rec.handler())
	defer stopPollStream(t, cancel, errCh)
	waitFor(t, "two sender turns", func() bool { return len(rec.snapshot()) == 2 })
	for _, text := range rec.snapshot() {
		if strings.Contains(text, "\n") {
			t.Errorf("different senders merged into one turn: %q", text)
		}
	}
}

func TestPollStreamDebounceTextThenDocumentNeitherDropped(t *testing.T) {
	fake := &streamFake{
		updates: []Update{
			textUpdate(1, 77, 77, "read this"),
			documentUpdate(2, 77, 77, "audit.md", "text/markdown", "", 10),
		},
		fileBytes: map[string][]byte{"doc-1": []byte("# Audit body")},
	}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	rec := &debounceTurnRecorder{}
	cancel, errCh := runPollStream(t, debounceGateway(t, srv, 5*time.Second), rec.handler())
	defer stopPollStream(t, cancel, errCh)
	waitFor(t, "text + document turns", func() bool { return len(rec.snapshot()) == 2 })
	got := rec.snapshot()
	if got[0] != "read this" || !strings.Contains(got[1], "# Audit body") {
		t.Errorf("turns = %q, want text first then document", got)
	}
}

func TestPollStreamDebounceTextThenPhotoNeitherDropped(t *testing.T) {
	fake := &streamFake{updates: []Update{
		textUpdate(1, 77, 77, "look at this"),
		photoUpdate(2, 77, 77),
	}}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	rec := &debounceTurnRecorder{}
	cancel, errCh := runPollStream(t, debounceGateway(t, srv, 5*time.Second), rec.handler())
	defer stopPollStream(t, cancel, errCh)
	waitFor(t, "text turn", func() bool { return len(rec.snapshot()) == 1 })
	// No vision model wired: photo gets the honest cannot-see reply.
	waitFor(t, "photo cannot-see reply", func() bool {
		sent, _, _ := fake.snapshot()
		for _, m := range sent {
			if isCannotSeeHTML(m) {
				return true
			}
		}
		return false
	})
}

func TestPollStreamDebounceCallbackUnaffected(t *testing.T) {
	fake := &streamFake{updates: []Update{
		textUpdate(1, 77, 77, "slow turn please"),
		{UpdateID: 2, CallbackQuery: &TGCallbackQuery{ID: "cb1", From: &TGUser{ID: 77}, Data: "x"}},
	}}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	g := debounceGateway(t, srv, 600*time.Millisecond)
	var mu sync.Mutex
	taps := 0
	if err := g.SetCallbackHandler(func(ctx context.Context, q TGCallbackQuery) error {
		mu.Lock()
		taps++
		mu.Unlock()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	rec := &debounceTurnRecorder{}
	cancel, errCh := runPollStream(t, g, rec.handler())
	defer stopPollStream(t, cancel, errCh)
	waitFor(t, "callback handled during window", func() bool { mu.Lock(); defer mu.Unlock(); return taps == 1 })
	if n := len(rec.snapshot()); n != 0 {
		t.Errorf("turn ran %d times before window elapsed", n)
	}
	waitFor(t, "debounced turn after window", func() bool { return len(rec.snapshot()) == 1 })
}

func TestDebouncerStaleTimerGenerationDoesNotFlushNewBuffer(t *testing.T) {
	// Fix round 1 P2-2: flushKey deletes the buffer; a stale
	// timer (gen 1) that lost the Stop race must not flush the
	// NEXT buffer for the same key early just because the new
	// buffer's generation restarted at 1.
	var mu sync.Mutex
	var flushed [][]Update
	d := newDebouncer(time.Hour, func(key debounceKey, parts []Update) {
		mu.Lock()
		flushed = append(flushed, parts)
		mu.Unlock()
	}, nil)
	defer d.close()
	key := debounceKey{chatID: 77, senderID: 77}
	d.add(key, textUpdate(1, 77, 77, "one"))
	d.flushKey(key) // manual flush; its timer may already be firing
	d.add(key, textUpdate(2, 77, 77, "two"))
	d.flushGen(key, 1) // the stale gen-1 timer lands now
	mu.Lock()
	n := len(flushed)
	mu.Unlock()
	if n != 1 {
		t.Fatalf("flushes = %d, want 1 (stale timer flushed the new buffer early)", n)
	}
	d.flushKey(key)
	mu.Lock()
	defer mu.Unlock()
	if len(flushed) != 2 || flushed[1][0].Message.Text != "two" {
		t.Errorf("flushed = %+v, want second flush to carry %q", flushed, "two")
	}
}

func TestTypingGateBoundedAndRateLimited(t *testing.T) {
	gate := newTypingGate(4 * time.Second)
	now := time.Now()
	key := debounceKey{chatID: 77, senderID: 77}
	if !gate.due(key, true, now) {
		t.Fatal("first part not due for typing")
	}
	if gate.due(key, false, now.Add(time.Second)) {
		t.Error("typing due again inside the interval")
	}
	if !gate.due(key, false, now.Add(5*time.Second)) {
		t.Error("typing not due after the interval")
	}
	// Bounded: far more distinct keys than the cap must not
	// grow the map past it.
	for i := range maxTypingGateEntries * 3 {
		gate.due(debounceKey{chatID: int64(i + 1000), senderID: 1}, true, now)
	}
	gate.mu.Lock()
	n := len(gate.last)
	gate.mu.Unlock()
	if n > maxTypingGateEntries {
		t.Errorf("typing gate entries = %d, want <= %d", n, maxTypingGateEntries)
	}
}
