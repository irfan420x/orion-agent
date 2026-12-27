package messaging

// F13 (stability 2026-12-26): final answer delivery. The final
// send returns delivered/partial/failed/unknown, the sendable
// text + media refs + sent-parts accounting stay durable until
// delivery is confirmed, and a network drop + restart redelivers
// only the unconfirmed parts — the tool/turn never reruns, a
// confirmed part is never resent, and an unknown outcome (server
// gave no reply) is explicit, never silently treated as failed.

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/irfan/orion/internal/accessmode"
	"github.com/irfan/orion/internal/config"
	"github.com/irfan/orion/internal/core"
	"github.com/irfan/orion/internal/model"
)

// f13Fake wraps queueFake with send failure injection: while
// failOn is set, a sendMessage whose text contains marker gets a
// definite server rejection (HTTP 500 apiError — the server
// replied, so the message was NOT accepted).
type f13Fake struct {
	inner  *queueFake
	marker string
	failOn atomic.Bool
}

func (f *f13Fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	r.Body = io.NopCloser(bytes.NewReader(body))
	if f.failOn.Load() && strings.HasSuffix(r.URL.Path, "/sendMessage") &&
		strings.Contains(string(body), f.marker) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		io.WriteString(w, `{"ok":false,"error_code":500,"description":"f13 injected failure"}`)
		return
	}
	f.inner.ServeHTTP(w, r)
}

func (f *f13Fake) countSent(marker string) int {
	f.inner.mu.Lock()
	defer f.inner.mu.Unlock()
	n := 0
	for _, s := range f.inner.sent {
		if strings.Contains(s.Text, marker) {
			n++
		}
	}
	return n
}

func (f *f13Fake) clearQueue() {
	f.inner.mu.Lock()
	defer f.inner.mu.Unlock()
	f.inner.queue = nil
}

func f13Gateway(t *testing.T, srv *httptest.Server, dir string, detach time.Duration) *TelegramGateway {
	t.Helper()
	opts := []GatewayOption{WithBaseURL(srv.URL), WithAllowedChats(77), WithInboxPersistence(dir)}
	if detach > 0 {
		opts = append(opts, WithDetachAfter(detach))
	}
	gw, err := NewTelegramGateway(testToken, opts...)
	if err != nil {
		t.Fatal(err)
	}
	return gw
}

// Detached turn, final answer in two chunks: chunk 1 confirmed,
// chunk 2 definite-fails (network/server drop). The record must
// be KEPT with the sendable text and sent-parts accounting; after
// a restart only chunk 2 is sent, chunk 1 is not resent, and the
// turn handler does not rerun.
func TestF13DetachedPartialFinalKeptAndRecoveredNoRerun(t *testing.T) {
	dir := t.TempDir()
	fake := &f13Fake{inner: newQueueFake(), marker: "F13-CHUNK2"}
	fake.failOn.Store(true)
	srv := httptest.NewServer(fake)
	defer srv.Close()

	gw := f13Gateway(t, srv, dir, 50*time.Millisecond)
	release := make(chan struct{})
	var releaseOnce sync.Once
	defer releaseOnce.Do(func() { close(release) })
	reply := "F13-CHUNK1 " + strings.Repeat("a", 5000) + " F13-CHUNK2"
	var handlerCalls atomic.Int32
	cancel, errCh := runPollStream(t, gw, func(ctx context.Context, chatID int64, text string, images []model.ImageContent, emit func(core.ProgressEvent)) (string, *core.TurnStats, error) {
		handlerCalls.Add(1)
		<-release
		return reply, nil, nil
	})
	defer cancel()
	fake.inner.enqueue(busyMsg(1, "long task"))
	waitFor(t, "detach ack", func() bool { return fake.countSent("background") == 1 })
	releaseOnce.Do(func() { close(release) })
	waitFor(t, "chunk1 sent", func() bool { return fake.countSent("F13-CHUNK1") == 1 })
	waitFor(t, "offset past update", func() bool { return gw.Offset() >= 2 })
	// Give the worker cleanup leg its chance to (wrongly) delete
	// the record, as the old code did unconditionally.
	time.Sleep(300 * time.Millisecond)
	jobs, err := loadTurnJobsE(turnJobPath(dir, 77))
	if err != nil || len(jobs) != 1 {
		t.Fatalf("after partial final: jobs=%v err=%v, want the record kept for recovery", jobs, err)
	}
	if !jobs[0].Done || !strings.Contains(jobs[0].Result, "F13-CHUNK2") {
		t.Fatalf("kept job = %+v, want Done with the sendable final text", jobs[0])
	}
	if jobs[0].Delivery != deliveryPartial.String() || jobs[0].SentParts != 1 || jobs[0].TotalParts != 2 {
		t.Fatalf("kept accounting = %s %d/%d, want partial 1/2", jobs[0].Delivery, jobs[0].SentParts, jobs[0].TotalParts)
	}
	if got := fake.countSent("F13-CHUNK2"); got != 0 {
		t.Fatalf("chunk2 sent %d times during outage, want 0", got)
	}
	stopPollStream(t, cancel, errCh)

	// Restart: network back, Telegram has confirmed the update
	// (detach ack returned), so the queue is empty. Recovery must
	// send only the unconfirmed part, without rerunning the turn.
	fake.clearQueue()
	fake.failOn.Store(false)
	gw2 := f13Gateway(t, srv, dir, 50*time.Millisecond)
	cancel2, errCh2 := runPollStream(t, gw2, func(ctx context.Context, chatID int64, text string, images []model.ImageContent, emit func(core.ProgressEvent)) (string, *core.TurnStats, error) {
		handlerCalls.Add(1)
		return "rerun", nil, nil
	})
	defer cancel2()
	defer stopPollStream(t, cancel2, errCh2)
	waitFor(t, "chunk2 recovered", func() bool { return fake.countSent("F13-CHUNK2") == 1 })
	waitFor(t, "record cleaned after confirmed recovery", func() bool {
		jobs, err := loadTurnJobsE(turnJobPath(dir, 77))
		return err == nil && len(jobs) == 0
	})
	if got := fake.countSent("F13-CHUNK1"); got != 1 {
		t.Fatalf("confirmed chunk1 sent %d times total, want exactly 1 (never resent)", got)
	}
	if got := handlerCalls.Load(); got != 1 {
		t.Fatalf("handler ran %d times, want 1 (recovery must not rerun the turn/tool)", got)
	}
}

// Foreground turn (no detach): a definite final-send failure must
// not lose the answer when the offset advances — the sendable
// final stays durable and recovery delivers it after restart.
func TestF13ForegroundFinalFailureKeptAndRecovered(t *testing.T) {
	dir := t.TempDir()
	fake := &f13Fake{inner: newQueueFake(), marker: "F13-FG-RESULT"}
	fake.failOn.Store(true)
	srv := httptest.NewServer(fake)
	defer srv.Close()

	gw := f13Gateway(t, srv, dir, 0)
	var handlerCalls atomic.Int32
	cancel, errCh := runPollStream(t, gw, func(ctx context.Context, chatID int64, text string, images []model.ImageContent, emit func(core.ProgressEvent)) (string, *core.TurnStats, error) {
		handlerCalls.Add(1)
		return "F13-FG-RESULT", nil, nil
	})
	defer cancel()
	fake.inner.enqueue(busyMsg(1, "quick task"))
	waitFor(t, "offset past update", func() bool { return gw.Offset() >= 2 })
	time.Sleep(300 * time.Millisecond)
	jobs, err := loadTurnJobsE(turnJobPath(dir, 77))
	if err != nil || len(jobs) != 1 || !jobs[0].Done || !strings.Contains(jobs[0].Result, "F13-FG-RESULT") {
		t.Fatalf("after foreground final failure: jobs=%v err=%v, want kept Done record with the final text", jobs, err)
	}
	if jobs[0].Delivery != deliveryFailed.String() || jobs[0].SentParts != 0 || jobs[0].TotalParts != 1 {
		t.Fatalf("kept accounting = %s %d/%d, want failed 0/1", jobs[0].Delivery, jobs[0].SentParts, jobs[0].TotalParts)
	}
	stopPollStream(t, cancel, errCh)

	fake.clearQueue()
	fake.failOn.Store(false)
	gw2 := f13Gateway(t, srv, dir, 0)
	cancel2, errCh2 := runPollStream(t, gw2, func(ctx context.Context, chatID int64, text string, images []model.ImageContent, emit func(core.ProgressEvent)) (string, *core.TurnStats, error) {
		handlerCalls.Add(1)
		return "rerun", nil, nil
	})
	defer cancel2()
	defer stopPollStream(t, cancel2, errCh2)
	waitFor(t, "foreground result recovered", func() bool { return fake.countSent("F13-FG-RESULT") == 1 })
	waitFor(t, "record cleaned", func() bool {
		jobs, err := loadTurnJobsE(turnJobPath(dir, 77))
		return err == nil && len(jobs) == 0
	})
	if got := handlerCalls.Load(); got != 1 {
		t.Fatalf("handler ran %d times, want 1", got)
	}
}

// The send path itself returns the four outcomes with exact
// sent-parts accounting: a server reply rejecting a chunk is
// failed/partial (definitely not accepted), a dropped connection
// with no reply is unknown (may have landed) — never conflated.
func TestF13SendPartsOutcomes(t *testing.T) {
	var mode atomic.Int32 // 0 ok, 1 fail 2nd send, 2 fail 1st send, 3 drop connection
	var sends atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := sends.Add(1)
		switch mode.Load() {
		case 1:
			if n == 2 {
				w.WriteHeader(http.StatusInternalServerError)
				io.WriteString(w, `{"ok":false,"error_code":500,"description":"boom"}`)
				return
			}
		case 2:
			w.WriteHeader(http.StatusInternalServerError)
			io.WriteString(w, `{"ok":false,"error_code":500,"description":"boom"}`)
			return
		case 3:
			if hj, ok := w.(http.Hijacker); ok {
				conn, _, err := hj.Hijack()
				if err == nil {
					conn.Close()
					return
				}
			}
		}
		io.WriteString(w, `{"ok":true,"result":{"message_id":1}}`)
	}))
	defer srv.Close()
	gw, err := NewTelegramGateway(testToken, WithBaseURL(srv.URL))
	if err != nil {
		t.Fatal(err)
	}
	long := strings.Repeat("a", 5000) // two chunks

	sends.Store(0)
	if res := gw.sendTextParts(context.Background(), 77, long, 0, nil); res.Outcome != deliveryDelivered || res.SentParts != 2 || res.TotalParts != 2 {
		t.Fatalf("ok send = %+v, want delivered 2/2", res)
	}
	mode.Store(1)
	sends.Store(0)
	if res := gw.sendTextParts(context.Background(), 77, long, 0, nil); res.Outcome != deliveryPartial || res.SentParts != 1 || res.TotalParts != 2 {
		t.Fatalf("second chunk rejected = %+v, want partial 1/2", res)
	}
	// Resuming from the accounting sends only the unconfirmed part.
	mode.Store(0)
	sends.Store(0)
	if res := gw.sendTextParts(context.Background(), 77, long, 1, nil); res.Outcome != deliveryDelivered || sends.Load() != 1 {
		t.Fatalf("resume from part 1 = %+v sends=%d, want delivered with exactly 1 send", res, sends.Load())
	}
	mode.Store(2)
	if res := gw.sendTextParts(context.Background(), 77, "short", 0, nil); res.Outcome != deliveryFailed || res.SentParts != 0 {
		t.Fatalf("rejected send = %+v, want failed 0/1", res)
	}
	mode.Store(3)
	if res := gw.sendTextParts(context.Background(), 77, "short", 0, nil); res.Outcome != deliveryUnknown || res.SentParts != 0 {
		t.Fatalf("dropped connection = %+v, want unknown 0/1 (may have landed)", res)
	}
}

// An unknown final kept in the record is resent on recovery only
// after an explicit may-be-a-duplicate warning, then cleaned up.
func TestF13UnknownRecoveryWarnsBeforeResend(t *testing.T) {
	dir := t.TempDir()
	fake := &f13Fake{inner: newQueueFake(), marker: "never"}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	job := turnJob{UpdateID: 5, ChatID: 77, Text: "task", StartedAt: time.Now(),
		Done: true, Result: "F13-UNKNOWN-RESULT", Delivery: deliveryUnknown.String(),
		SentParts: 0, TotalParts: 1}
	if err := saveTurnJobs(turnJobPath(dir, 77), []turnJob{job}); err != nil {
		t.Fatal(err)
	}
	gw := f13Gateway(t, srv, dir, 0)
	gw.recoverTurnJobs(context.Background())
	fake.inner.mu.Lock()
	sent := append([]queueSent(nil), fake.inner.sent...)
	fake.inner.mu.Unlock()
	if len(sent) != 2 {
		t.Fatalf("recovery sent %d messages, want warning + result: %v", len(sent), sent)
	}
	if !strings.Contains(sent[0].Text, "may already have arrived") {
		t.Fatalf("first recovery message = %q, want the explicit unknown warning", sent[0].Text)
	}
	if !strings.Contains(sent[1].Text, "F13-UNKNOWN-RESULT") {
		t.Fatalf("second recovery message = %q, want the kept result", sent[1].Text)
	}
	jobs, err := loadTurnJobsE(turnJobPath(dir, 77))
	if err != nil || len(jobs) != 0 {
		t.Fatalf("after confirmed recovery: jobs=%v err=%v, want record removed", jobs, err)
	}
}

// Media accounting: a confirmed file is never resent on recovery;
// only the pending reference uploads, then the text, then cleanup.
func TestF13MediaRecoverySkipsConfirmed(t *testing.T) {
	dir := t.TempDir()
	mediaDir := t.TempDir()
	sentPath := filepath.Join(mediaDir, "f13-sent.txt")
	pendingPath := filepath.Join(mediaDir, "f13-pending.txt")
	for _, p := range []string{sentPath, pendingPath} {
		if err := os.WriteFile(p, []byte("data"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var uploadsMu sync.Mutex
	var uploads []string
	inner := newQueueFake()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(body))
		if strings.HasSuffix(r.URL.Path, "/sendDocument") {
			uploadsMu.Lock()
			uploads = append(uploads, string(body))
			uploadsMu.Unlock()
			io.WriteString(w, `{"ok":true,"result":{"message_id":9}}`)
			return
		}
		inner.ServeHTTP(w, r)
	}))
	defer srv.Close()
	job := turnJob{UpdateID: 6, ChatID: 77, Text: "send files", StartedAt: time.Now(),
		Done: true, Result: "F13-MEDIA-RESULT", Delivery: deliveryPartial.String(),
		SentParts: 0, TotalParts: 1,
		Media: []turnJobMedia{
			{Path: sentPath, Method: "sendDocument", State: mediaStateSent},
			{Path: pendingPath, Method: "sendDocument", State: mediaStatePending},
		}}
	if err := saveTurnJobs(turnJobPath(dir, 77), []turnJob{job}); err != nil {
		t.Fatal(err)
	}
	mc := config.MediaDeliveryConfig{Enabled: true, AllowDirs: []string{mediaDir}, MaxFiles: 5, MaxBytes: 50 << 20}
	gw, err := NewTelegramGateway(testToken, WithBaseURL(srv.URL), WithAllowedChats(77),
		WithInboxPersistence(dir), WithMediaDelivery(mc, accessmode.Default))
	if err != nil {
		t.Fatal(err)
	}
	gw.recoverTurnJobs(context.Background())
	uploadsMu.Lock()
	got := append([]string(nil), uploads...)
	uploadsMu.Unlock()
	if len(got) != 1 || !strings.Contains(got[0], "f13-pending.txt") {
		t.Fatalf("recovery uploads = %d, want exactly the pending file once", len(got))
	}
	if strings.Contains(got[0], "f13-sent.txt") {
		t.Fatal("confirmed file was resent on recovery")
	}
	inner.mu.Lock()
	texts := 0
	for _, s := range inner.sent {
		if strings.Contains(s.Text, "F13-MEDIA-RESULT") {
			texts++
		}
	}
	inner.mu.Unlock()
	if texts != 1 {
		t.Fatalf("result text sent %d times, want 1", texts)
	}
	jobs, err := loadTurnJobsE(turnJobPath(dir, 77))
	if err != nil || len(jobs) != 0 {
		t.Fatalf("after confirmed media recovery: jobs=%v err=%v, want record removed", jobs, err)
	}
}

// Owner-message final edit: a definite rejection degrades to the
// fresh whole-message send, but an unknown edit outcome (no
// reply, may have landed) must NOT resend fresh — it is handled
// as unknown for the kept record's warned recovery.
func TestF13OwnerFinalUnknownEditNoFreshResend(t *testing.T) {
	var drop atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if drop.Load() {
			if hj, ok := w.(http.Hijacker); ok {
				conn, _, err := hj.Hijack()
				if err == nil {
					conn.Close()
					return
				}
			}
		}
		w.WriteHeader(http.StatusBadRequest)
		io.WriteString(w, `{"ok":false,"error_code":400,"description":"message to edit not found"}`)
	}))
	defer srv.Close()
	gw, err := NewTelegramGateway(testToken, WithBaseURL(srv.URL))
	if err != nil {
		t.Fatal(err)
	}
	owner := newTurnMessage863(gw, context.Background(), 77)
	owner.msgID = 42
	if handled, _ := owner.finalPlainTracked("hello", nil); handled {
		t.Fatal("definite edit rejection: handled=true, want false (fresh send degradation)")
	}
	drop.Store(true)
	owner2 := newTurnMessage863(gw, context.Background(), 77)
	owner2.msgID = 43
	handled, res := owner2.finalPlainTracked("hello", nil)
	if !handled || res.Outcome != deliveryUnknown || res.SentParts != 0 || res.TotalParts != 1 {
		t.Fatalf("unknown edit: handled=%v res=%+v, want handled unknown 0/1 (no fresh resend)", handled, res)
	}
}
