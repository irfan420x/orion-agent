package messaging

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/irfan/orion/internal/core"
	"github.com/irfan/orion/internal/model"
)

// streamFake is a fake Telegram server for PollStream tests. It records
// sendMessage (plain + HTML), editMessageText, sendChatAction and
// setMyCommands calls, and serves scripted getUpdates.
type streamFake struct {
	mu          sync.Mutex
	sent        []streamSent // every sendMessage call, in order
	edits       []streamEdit // every editMessageText call, in order
	actions     []string     // every sendChatAction action, in order
	commands    []BotCommand // last setMyCommands body seen
	answered    []string     // callback_query_ids answered, in order
	keyboards   []string     // raw sendMessage bodies that carried reply_markup
	updates     []Update
	updateCalls int
	// getUpdatesQueries records the allowed_updates query value of
	// every getUpdates call, in order ("" when the call carried no
	// filter) — the F-A16-2 tests assert the filter is sent on the
	// first fetch only.
	getUpdatesQueries []string
	// failGetUpdates makes the first that many getUpdates calls
	// fail with HTTP 500, to prove a failed filter reset neither
	// kills polling nor loses the reset (it is retried on the
	// next fetch). 0 (the default) fails nothing.
	failGetUpdates int
	// fileBytes serves photo downloads (vision fix): getFile
	// resolves file_id -> "photos/file-<file_id>.jpg" and the
	// /file/bot<token>/... download returns fileBytes[file_id].
	// Absent entries download as empty bytes. failGetFile makes
	// every getFile call fail with HTTP 400. getFileIDs records
	// the file_ids getFile was asked for, in order — the vision
	// tests assert the LARGEST photo size was requested.
	fileBytes   map[string][]byte
	failGetFile bool
	getFileIDs  []string
	nextMsgID   int64
	audios      []string // sendAudio multipart filenames, in order
	// failFirstEdit makes the first editMessageText call fail with a
	// "message to edit not found" error, to exercise the fallback.
	failFirstEdit bool
	// failAllEdits makes every editMessageText call fail (card-UX
	// fallback-cap test).
	failAllEdits bool
	editCalls    int
	// notModified makes editMessageText fail with Telegram's
	// "message is not modified" error.
	notModified bool
	// failHTMLSends makes every terminal-card HTML sendMessage
	// fail with HTTP 400; htmlSendAttempts counts card sends
	// only (final replies are HTML too and must still land).
	failHTMLSends    bool
	htmlSendAttempts int
	// blockFirstHTMLSend, when non-nil, blocks the first card
	// sendMessage until the channel is closed; htmlSendStarted
	// is signalled (non-blocking) when that send begins
	// (async card-sync stall test).
	blockFirstHTMLSend chan struct{}
	htmlSendStarted    chan struct{}
}

type streamSent struct {
	ChatID    int64  `json:"chat_id"`
	Text      string `json:"text"`
	ParseMode string `json:"parse_mode"`
	MsgID     int64  // message_id the fake returned
}

type streamEdit struct {
	ChatID    int64  `json:"chat_id"`
	MessageID int64  `json:"message_id"`
	Text      string `json:"text"`
	ParseMode string `json:"parse_mode"`
}

func (f *streamFake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	body, _ := io.ReadAll(r.Body)
	switch {
	case strings.HasSuffix(r.URL.Path, "/sendMessage"):
		var msg streamSent
		if err := json.Unmarshal(body, &msg); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprintf(w, `{"ok":false,"description":"bad json"}`)
			return
		}
		if isCardSend(msg) {
			f.mu.Lock()
			f.htmlSendAttempts++
			attempt := f.htmlSendAttempts
			fail := f.failHTMLSends
			block := f.blockFirstHTMLSend
			started := f.htmlSendStarted
			f.mu.Unlock()
			if fail {
				w.WriteHeader(http.StatusBadRequest)
				fmt.Fprint(w, `{"ok":false,"error_code":400,"description":"Bad Request: chat not found"}`)
				return
			}
			if block != nil && attempt == 1 {
				if started != nil {
					select {
					case started <- struct{}{}:
					default:
					}
				}
				<-block
			}
		}
		f.mu.Lock()
		f.nextMsgID++
		msg.MsgID = f.nextMsgID
		f.sent = append(f.sent, msg)
		if strings.Contains(string(body), "reply_markup") {
			f.keyboards = append(f.keyboards, string(body))
		}
		id := msg.MsgID
		f.mu.Unlock()
		fmt.Fprintf(w, `{"ok":true,"result":{"message_id":%d}}`, id)
	case strings.HasSuffix(r.URL.Path, "/answerCallbackQuery"):
		var req struct {
			CallbackQueryID string `json:"callback_query_id"`
		}
		if err := json.Unmarshal(body, &req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"ok":false,"description":"bad json"}`)
			return
		}
		f.mu.Lock()
		f.answered = append(f.answered, req.CallbackQueryID)
		f.mu.Unlock()
		fmt.Fprint(w, `{"ok":true,"result":true}`)
	case strings.HasSuffix(r.URL.Path, "/editMessageText"):
		var e streamEdit
		if err := json.Unmarshal(body, &e); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"ok":false,"description":"bad json"}`)
			return
		}
		f.mu.Lock()
		f.editCalls++
		call := f.editCalls
		failFirst := (f.failFirstEdit && call == 1) || f.failAllEdits
		notMod := f.notModified
		if !failFirst && !notMod {
			f.edits = append(f.edits, e)
		}
		f.mu.Unlock()
		switch {
		case failFirst:
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"ok":false,"error_code":400,"description":"Bad Request: message to edit not found"}`)
		case notMod:
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"ok":false,"error_code":400,"description":"Bad Request: message is not modified: specified new message content and reply markup are exactly the same as a current content of the message"}`)
		default:
			fmt.Fprint(w, `{"ok":true,"result":true}`)
		}
	case strings.HasSuffix(r.URL.Path, "/sendAudio"):
		// M-J2 voice replies: record the uploaded filename.
		name := ""
		if _, params, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err == nil {
			mr := multipart.NewReader(strings.NewReader(string(body)), params["boundary"])
			for {
				part, err := mr.NextPart()
				if err != nil {
					break
				}
				if part.FormName() == "audio" {
					name = part.FileName()
				}
			}
		}
		f.mu.Lock()
		f.audios = append(f.audios, name)
		f.mu.Unlock()
		fmt.Fprint(w, `{"ok":true,"result":{"message_id":1}}`)
	case strings.HasSuffix(r.URL.Path, "/sendChatAction"):
		var req struct {
			ChatID int64  `json:"chat_id"`
			Action string `json:"action"`
		}
		_ = json.Unmarshal(body, &req)
		f.mu.Lock()
		f.actions = append(f.actions, req.Action)
		f.mu.Unlock()
		fmt.Fprint(w, `{"ok":true,"result":true}`)
	case strings.HasSuffix(r.URL.Path, "/setMyCommands"):
		var req struct {
			Commands []BotCommand `json:"commands"`
		}
		if err := json.Unmarshal(body, &req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"ok":false,"description":"bad json"}`)
			return
		}
		f.mu.Lock()
		f.commands = req.Commands
		f.mu.Unlock()
		fmt.Fprint(w, `{"ok":true,"result":true}`)
	case strings.HasSuffix(r.URL.Path, "/getUpdates"):
		f.mu.Lock()
		f.updateCalls++
		call := f.updateCalls
		f.getUpdatesQueries = append(f.getUpdatesQueries, r.URL.Query().Get("allowed_updates"))
		fail := call <= f.failGetUpdates
		f.mu.Unlock()
		if fail {
			w.WriteHeader(http.StatusInternalServerError)
			fmt.Fprint(w, `{"ok":false,"error_code":500,"description":"simulated getUpdates failure"}`)
			return
		}
		var out []Update
		if call == f.failGetUpdates+1 {
			out = f.updates
		} else {
			out = []Update{}
		}
		data, _ := json.Marshal(map[string]any{"ok": true, "result": out})
		w.Write(data)
	case strings.HasSuffix(r.URL.Path, "/getMe"):
		fmt.Fprint(w, `{"ok":true,"result":{"id":1,"username":"orion_test_bot","first_name":"Orion"}}`)
	case strings.HasSuffix(r.URL.Path, "/getFile"):
		// Vision fix: resolve file_id to a fake file path. The
		// download URL is {base}/file/bot<token>/<path>.
		fileID := r.URL.Query().Get("file_id")
		f.mu.Lock()
		f.getFileIDs = append(f.getFileIDs, fileID)
		fail := f.failGetFile
		f.mu.Unlock()
		if fail {
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"ok":false,"error_code":400,"description":"Bad Request: wrong file_id"}`)
			return
		}
		fmt.Fprintf(w, `{"ok":true,"result":{"file_id":%q,"file_path":"photos/file-%s.jpg"}}`, fileID, fileID)
	case strings.Contains(r.URL.Path, "/file/bot"):
		// Vision fix: serve the bytes getFile resolved. The
		// file_id is the middle of "file-<file_id>.jpg".
		base := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
		fileID := strings.TrimSuffix(strings.TrimPrefix(base, "file-"), ".jpg")
		f.mu.Lock()
		data := f.fileBytes[fileID]
		f.mu.Unlock()
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write(data)
	default:
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprint(w, `{"ok":false,"description":"not found"}`)
	}
}

// audioSnapshot returns the sendAudio filenames seen so far.
func (f *streamFake) audioSnapshot() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.audios...)
}

// visible863 is the chat's visible state under turnmsg863: sent
// messages in position order with every edit applied by MsgID
// (the first final replaces the owner progress message in place,
// so finals are edits, not fresh sends).
func visible863(sent []streamSent, edits []streamEdit) []streamSent {
	out := append([]streamSent(nil), sent...)
	for _, e := range edits {
		for i := range out {
			if out[i].MsgID == e.MessageID {
				out[i].Text = e.Text
				out[i].ParseMode = e.ParseMode
			}
		}
	}
	return out
}

func (f *streamFake) snapshot() (sent []streamSent, edits []streamEdit, actions []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	sent = append([]streamSent(nil), f.sent...)
	edits = append([]streamEdit(nil), f.edits...)
	actions = append([]string(nil), f.actions...)
	return sent, edits, actions
}

// getUpdatesQueriesSnapshot returns the recorded allowed_updates
// query values, in call order.
func (f *streamFake) getUpdatesQueriesSnapshot() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.getUpdatesQueries...)
}

// keyboardsSnapshot returns the raw sendMessage bodies that carried
// reply_markup, in order.
func (f *streamFake) keyboardsSnapshot() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.keyboards...)
}

// scaledTimeout lengthens a test-only wait deadline for -race builds
// (F-A22-5, F-A22-4): raceTimeoutMultiplier is 5 under -race, 1 plain
// (test_timeout_race_test.go / test_timeout_norace_test.go). The
// multiplier is CockroachDB's verified 5x race scaling for
// SucceedsSoon-style waits. It applies to deadlines only — never to
// poll intervals or assertions.
func scaledTimeout(d time.Duration) time.Duration {
	return d * time.Duration(raceTimeoutMultiplier)
}

// waitFor polls cond until it is true or the deadline passes. The
// deadline is race-scaled (F-A22-5): 5s plain, 25s under -race, because
// -race instrumentation + full-suite contention on a small VM can keep
// a condition from becoming true for far longer than 5s of wall clock.
func waitFor(t *testing.T, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(scaledTimeout(5 * time.Second))
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", desc)
}

// waitForLong is waitFor with a 30s deadline (150s under -race, via
// scaledTimeout — F-A22-5), for the tests whose eventual state needs
// a full long-poll cycle to arrive under full-suite load (F-A20-4:
// TestOffsetNoDoubleExecutionAfterRelease failed 1/3 in the full
// suite on the 5s waits, never in isolation; Audit 22 reproduced it
// again at the 30s deadline under -race + full-suite load,
// rc13_w2_test.go:425, 31.01s). The assertions are unchanged — only
// the time allowed to reach them grows — so a longer deadline never
// weakens the test; it only stops load from masquerading as a
// failure. Use it only where a single test names it, never as a
// replacement for the shared waitFor.
func waitForLong(t *testing.T, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(scaledTimeout(30 * time.Second))
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", desc)
}

// runPollStream starts PollStream in a goroutine and returns a cancel
// func plus an error channel for its result.
func runPollStream(t *testing.T, g *TelegramGateway, handler TurnFunc) (context.CancelFunc, chan error) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() { errCh <- g.PollStream(ctx, handler) }()
	return cancel, errCh
}

func stopPollStream(t *testing.T, cancel context.CancelFunc, errCh chan error) {
	t.Helper()
	cancel()
	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("PollStream after cancel: %v, want nil", err)
		}
	case <-time.After(scaledTimeout(5 * time.Second)):
		t.Fatal("PollStream did not return after ctx cancel")
	}
}

// scriptedTurn is the fake end-to-end TurnFunc: shell_exec,
// file_write, the same shell_exec twice, calculator — with finishes.
func scriptedTurn(stats *core.TurnStats) TurnFunc {
	return func(ctx context.Context, chatID int64, text string, images []model.ImageContent, emit func(core.ProgressEvent)) (string, *core.TurnStats, error) {
		shell := func(cmd string) {
			args := mustJSONArgsForTest("command", cmd)
			emit(started("shell_exec", args))
			emit(finished("shell_exec", args, nil))
		}
		shell("echo hello")
		fw := mustJSONArgsForTest("path", "/home/irfan/bin/pulse.sh", "content", "x")
		emit(started("file_write", fw))
		emit(finished("file_write", fw, nil))
		shell("chmod +x ~/bin/pulse.sh && ~/bin/pulse.sh")
		shell("chmod +x ~/bin/pulse.sh && ~/bin/pulse.sh")
		calc := mustJSONArgsForTest("expression", "17*23+5")
		emit(started("calculator", calc))
		emit(finished("calculator", calc, nil))
		return "done: 396", stats, nil
	}
}

func mustJSONArgsForTest(pairs ...string) string {
	var b strings.Builder
	b.WriteByte('{')
	for i := 0; i < len(pairs); i += 2 {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, "%q:%q", pairs[i], pairs[i+1])
	}
	b.WriteByte('}')
	return b.String()
}

// TestPollStreamCardEndToEnd is the fake end-to-end: a scripted turn
// drives PollStream and the exact final card HTML the fake server
// received is asserted.
func TestPollStreamCardEndToEnd(t *testing.T) {
	fake := &streamFake{updates: []Update{
		{UpdateID: 1, Message: &TGMessage{MessageID: 1, Chat: TGChat{ID: 77}, Text: "hi", From: &TGUser{ID: 77}}},
	}}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	g := newTestGateway(t, srv)

	stats := &core.TurnStats{Provider: "deepseek", Model: "deepseek-chat", Tokens: 1240, Steps: 3, Duration: 4200 * time.Millisecond}
	cancel, errCh := runPollStream(t, g, scriptedTurn(stats))
	defer stopPollStream(t, cancel, errCh)

	// turnmsg863: the final replaces the owner progress message
	// in place — wait for it in the visible state, not as a
	// fresh send.
	waitFor(t, "final reply", func() bool {
		sent, edits, _ := fake.snapshot()
		for _, m := range visible863(sent, edits) {
			if m.ParseMode == "HTML" && strings.HasPrefix(m.Text, "done: 396") {
				return true
			}
		}
		return false
	})

	sent, edits, actions := fake.snapshot()

	// Typing actions were sent.
	if len(actions) == 0 || actions[0] != "typing" {
		t.Fatalf("chat actions = %v, want at least one %q", actions, "typing")
	}

	// The card was created via sendMessage with parse_mode HTML.
	var cardSends []streamSent
	for _, m := range sent {
		if isCardSend(m) {
			cardSends = append(cardSends, m)
		}
	}
	if len(cardSends) == 0 {
		t.Fatal("no card message was sent")
	}

	// The progress card render was shown during the turn (send
	// or edit), then the final replaced it: ONE visible message,
	// only the response + footer (owner order 2026-12-16).
	wantCard := "💻 <b>terminal</b> · 5 tools\n" +
		"🖥 <code>echo hello</code>\n" +
		"✍️ Writing /home/irfan/bin/pulse.sh\n" +
		"🖥 <code>chmod +x ~/bin/pulse.sh &amp;&amp; ~/bin/pulse.sh</code> (×2)\n" +
		"🧮 17*23+5"
	shown := false
	for _, m := range cardSends {
		shown = shown || m.Text == wantCard
	}
	for _, e := range edits {
		shown = shown || e.Text == wantCard
	}
	if !shown {
		t.Fatalf("progress card %q never shown; sent=%+v edits=%+v", wantCard, sent, edits)
	}
	vis := visible863(sent, edits)
	if len(vis) != 1 {
		t.Fatalf("visible messages = %d, want exactly 1 (one task, one message): %+v", len(vis), vis)
	}
	if want := "done: 396\n\n— 1,240 tokens"; vis[0].Text != want {
		t.Fatalf("final visible = %q, want %q", vis[0].Text, want)
	}
}

// TestPollStreamNoFooterWhenStatsNil verifies no footer is appended
// when the handler returns nil stats.
func TestPollStreamNoFooterWhenStatsNil(t *testing.T) {
	fake := &streamFake{updates: []Update{
		{UpdateID: 1, Message: &TGMessage{MessageID: 1, Chat: TGChat{ID: 9}, Text: "hi", From: &TGUser{ID: 9}}},
	}}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	g := newTestGateway(t, srv)

	handler := func(ctx context.Context, chatID int64, text string, images []model.ImageContent, emit func(core.ProgressEvent)) (string, *core.TurnStats, error) {
		return "plain reply", nil, nil
	}
	cancel, errCh := runPollStream(t, g, handler)
	defer stopPollStream(t, cancel, errCh)

	waitFor(t, "reply", func() bool {
		sent, _, _ := fake.snapshot()
		for _, m := range sent {
			if m.Text == "plain reply" {
				return true
			}
		}
		return false
	})
	sent, _, _ := fake.snapshot()
	if sent[0].Text != "plain reply" {
		t.Fatalf("reply = %q, want %q (no footer)", sent[0].Text, "plain reply")
	}
	if strings.Contains(sent[0].Text, "—") {
		t.Fatalf("reply = %q, must not contain a footer", sent[0].Text)
	}
}

// TestPollStreamNoToolCallsSendsNoCard verifies a turn with no tool
// calls sends no card message at all.
func TestPollStreamNoToolCallsSendsNoCard(t *testing.T) {
	fake := &streamFake{updates: []Update{
		{UpdateID: 1, Message: &TGMessage{MessageID: 1, Chat: TGChat{ID: 9}, Text: "hi", From: &TGUser{ID: 9}}},
	}}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	g := newTestGateway(t, srv)

	handler := func(ctx context.Context, chatID int64, text string, images []model.ImageContent, emit func(core.ProgressEvent)) (string, *core.TurnStats, error) {
		return "just text", nil, nil
	}
	cancel, errCh := runPollStream(t, g, handler)
	defer stopPollStream(t, cancel, errCh)

	waitFor(t, "reply", func() bool {
		sent, _, _ := fake.snapshot()
		for _, m := range sent {
			if m.Text == "just text" {
				return true
			}
		}
		return false
	})
	sent, edits, _ := fake.snapshot()
	// The final reply itself is HTML now (markdown rendering);
	// a card would be an extra HTML message with card markers.
	if len(sent) != 1 || sent[0].ParseMode != "HTML" || sent[0].Text != "just text" {
		t.Fatalf("sent = %+v, want exactly one HTML final, no card", sent)
	}
	if len(edits) != 0 {
		t.Fatalf("edits = %d, want 0 for a turn with no tool calls", len(edits))
	}
}

// TestPollStreamEditFailureFallsBackToFreshCard verifies a failed card
// edit sends a fresh card message and the turn still completes.
func TestPollStreamEditFailureFallsBackToFreshCard(t *testing.T) {
	fake := &streamFake{
		failFirstEdit:      true,
		blockFirstHTMLSend: make(chan struct{}),
		htmlSendStarted:    make(chan struct{}, 1),
		updates: []Update{
			{UpdateID: 1, Message: &TGMessage{MessageID: 1, Chat: TGChat{ID: 11}, Text: "hi", From: &TGUser{ID: 11}}},
		},
	}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	g := newTestGateway(t, srv)

	// Hold the initial send in flight while both calculator events accrue.
	// This forces an edit with the full render even on a slow race runner.
	release := sync.OnceFunc(func() { close(fake.blockFirstHTMLSend) })
	defer release()
	handler := func(ctx context.Context, chatID int64, text string, images []model.ImageContent, emit func(core.ProgressEvent)) (string, *core.TurnStats, error) {
		args := mustJSONArgsForTest("command", "echo hello")
		emit(started("shell_exec", args))
		emit(finished("shell_exec", args, nil))
		defer release()
		select {
		case <-fake.htmlSendStarted:
		case <-ctx.Done():
			return "", nil, ctx.Err()
		case <-time.After(4 * time.Second):
			return "", nil, errors.New("initial card send did not start")
		}
		calc := mustJSONArgsForTest("expression", "17*23+5")
		emit(started("calculator", calc))
		emit(finished("calculator", calc, nil))
		emit(started("calculator", calc))
		emit(finished("calculator", calc, nil))
		return "done: 396", nil, nil
	}
	cancel, errCh := runPollStream(t, g, handler)
	defer stopPollStream(t, cancel, errCh)

	waitFor(t, "reply after edit failure", func() bool {
		sent, edits, _ := fake.snapshot()
		for _, m := range visible863(sent, edits) {
			if m.ParseMode == "HTML" && strings.HasPrefix(m.Text, "done: 396") {
				return true
			}
		}
		return false
	})
	sent, edits, _ := fake.snapshot()
	var cardSends []streamSent
	for _, m := range sent {
		if isCardSend(m) {
			cardSends = append(cardSends, m)
		}
	}
	// One card from creation, one fresh card after the edit failed.
	if len(cardSends) < 2 {
		t.Fatalf("card sends = %d, want >= 2 (creation + fallback after edit failure)", len(cardSends))
	}
	if cardSends[0].MsgID == cardSends[len(cardSends)-1].MsgID {
		t.Fatalf("fallback card reused message id %d, want a fresh message", cardSends[0].MsgID)
	}
	// The fallback card carries the full final render, then the
	// final replaces the fallback owner message in place
	// (turnmsg863; the stale first card is the named residual).
	last := cardSends[len(cardSends)-1].Text
	if !strings.Contains(last, "🧮 17*23+5") || !strings.Contains(last, "(×2)") {
		t.Fatalf("fallback card = %q, want the full final render", last)
	}
	vis := visible863(sent, edits)
	if got := vis[len(vis)-1].Text; got != "done: 396" {
		t.Fatalf("final visible = %q, want %q", got, "done: 396")
	}
}

// TestPollStreamHandlerError verifies a handler error sends the
// redacted apology and the card gets a final edit showing the failure.
func TestPollStreamHandlerError(t *testing.T) {
	fake := &streamFake{updates: []Update{
		{UpdateID: 1, Message: &TGMessage{MessageID: 1, Chat: TGChat{ID: 13}, Text: "boom", From: &TGUser{ID: 13}}},
	}}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	g := newTestGateway(t, srv)

	handler := func(ctx context.Context, chatID int64, text string, images []model.ImageContent, emit func(core.ProgressEvent)) (string, *core.TurnStats, error) {
		args := mustJSONArgsForTest("command", "false")
		emit(started("shell_exec", args))
		emit(finished("shell_exec", args, errors.New("exit status 1")))
		return "", nil, errors.New("kaboom")
	}
	cancel, errCh := runPollStream(t, g, handler)
	defer stopPollStream(t, cancel, errCh)

	waitFor(t, "error reply", func() bool {
		sent, edits, _ := fake.snapshot()
		for _, m := range visible863(sent, edits) {
			if strings.Contains(m.Text, "Sorry, I hit an error: kaboom") {
				return true
			}
		}
		return false
	})
	sent, edits, _ := fake.snapshot()
	// The card's failed state was shown during the turn (send or
	// edit) before the apology replaced the owner message
	// (turnmsg863).
	failedShown := false
	for _, m := range sent {
		failedShown = failedShown || strings.Contains(m.Text, " — failed")
	}
	for _, e := range edits {
		failedShown = failedShown || strings.Contains(e.Text, " — failed")
	}
	if !failedShown {
		t.Fatalf("failed card state never shown; sent=%+v edits=%+v", sent, edits)
	}
	vis := visible863(sent, edits)
	if len(vis) != 1 || !strings.Contains(vis[0].Text, "Sorry, I hit an error: kaboom") {
		t.Fatalf("visible = %+v, want one message with the apology", vis)
	}
}

// TestPollStreamNilHandler verifies PollStream rejects a nil handler.
func TestPollStreamNilHandler(t *testing.T) {
	g, err := NewTelegramGateway(testToken)
	if err != nil {
		t.Fatalf("NewTelegramGateway: %v", err)
	}
	if err := g.PollStream(context.Background(), nil); err == nil {
		t.Fatal("PollStream(nil handler): expected error, got nil")
	}
}

// TestSetMyCommands verifies the setMyCommands wire shape.
func TestSetMyCommands(t *testing.T) {
	fake := &streamFake{}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	g := newTestGateway(t, srv)

	cmds := []BotCommand{
		{Name: "help", Description: "Show help"},
		{Name: "new", Description: "Start a new conversation"},
	}
	if err := g.SetMyCommands(context.Background(), cmds); err != nil {
		t.Fatalf("SetMyCommands: %v", err)
	}
	fake.mu.Lock()
	got := append([]BotCommand(nil), fake.commands...)
	fake.mu.Unlock()
	if len(got) != 2 || got[0] != cmds[0] || got[1] != cmds[1] {
		t.Fatalf("setMyCommands = %+v, want %+v", got, cmds)
	}
}

// TestSendMessageHTMLAndEdit verifies SendMessageHTML returns the
// message id and EditMessageText edits it; "message is not modified"
// is treated as success.
func TestSendMessageHTMLAndEdit(t *testing.T) {
	fake := &streamFake{}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	g := newTestGateway(t, srv)

	id, err := g.SendMessageHTML(context.Background(), 42, "💻 <b>terminal</b>")
	if err != nil {
		t.Fatalf("SendMessageHTML: %v", err)
	}
	if id != 1 {
		t.Fatalf("SendMessageHTML message_id = %d, want 1", id)
	}
	sent, _, _ := fake.snapshot()
	if len(sent) != 1 || sent[0].ParseMode != "HTML" || sent[0].Text != "💻 <b>terminal</b>" {
		t.Fatalf("sendMessage = %+v, want one HTML message", sent)
	}
	if err := g.EditMessageText(context.Background(), 42, id, "💻 <b>terminal</b>\nmore"); err != nil {
		t.Fatalf("EditMessageText: %v", err)
	}

	// "message is not modified" must not fail the turn.
	fake.mu.Lock()
	fake.notModified = true
	fake.mu.Unlock()
	if err := g.EditMessageText(context.Background(), 42, id, "same"); err != nil {
		t.Fatalf("EditMessageText(not modified) = %v, want nil", err)
	}
}

// TestSendChatAction verifies the sendChatAction wire call.
func TestSendChatAction(t *testing.T) {
	fake := &streamFake{}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	g := newTestGateway(t, srv)

	if err := g.SendChatAction(context.Background(), 42, "typing"); err != nil {
		t.Fatalf("SendChatAction: %v", err)
	}
	_, _, actions := fake.snapshot()
	if len(actions) != 1 || actions[0] != "typing" {
		t.Fatalf("chat actions = %v, want [typing]", actions)
	}
}

// TestPollWrapperStillStreams verifies Poll still works as a thin
// wrapper over PollStream (no card, no footer).
func TestPollWrapperStillStreams(t *testing.T) {
	fake := &streamFake{updates: []Update{
		{UpdateID: 1, Message: &TGMessage{MessageID: 1, Chat: TGChat{ID: 77}, Text: "hi", From: &TGUser{ID: 77}}},
	}}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	g := newTestGateway(t, srv)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errCh := make(chan error, 1)
	go func() {
		errCh <- g.Poll(ctx, func(ctx context.Context, chatID int64, text string) (string, error) {
			return "pong: " + text, nil
		})
	}()
	waitFor(t, "Poll reply", func() bool {
		sent, _, _ := fake.snapshot()
		for _, m := range sent {
			if m.Text == "pong: hi" {
				return true
			}
		}
		return false
	})
	sent, _, _ := fake.snapshot()
	if sent[0].Text != "pong: hi" {
		t.Fatalf("Poll reply = %q, want %q", sent[0].Text, "pong: hi")
	}
	// T3 (F-V1): Poll's legacy contract is pinned — the reply
	// carries NO footer (stats nil), unlike PollStream turns.
	// The exact-equality check above already pins this; the
	// marker check names it, so a future footer leak fails here
	// with its cause attached instead of a bare mismatch.
	if strings.Contains(sent[0].Text, "tokens") {
		t.Errorf("Poll reply %q carries a footer marker, want none (Poll returns stats nil)", sent[0].Text)
	}
	cancel()
	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("Poll after cancel: %v, want nil", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Poll did not return after ctx cancel")
	}
}
