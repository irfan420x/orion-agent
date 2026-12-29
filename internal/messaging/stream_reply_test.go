package messaging

// M-C4 (P2-3) tests: Telegram replies stream via progressive
// plain-text edits of one message (EventTextDelta feed), instead of
// arriving whole when the turn ends. The fake Telegram API is the
// streamFake from telegram_stream_test.go.

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/irfan/orion/internal/core"
	"github.com/irfan/orion/internal/model"
)

func delta(text string) core.ProgressEvent {
	return core.ProgressEvent{Kind: core.EventTextDelta, Text: text}
}

func streamUpdate() []Update {
	return []Update{
		{UpdateID: 1, Message: &TGMessage{MessageID: 1, Chat: TGChat{ID: 77}, Text: "hi", From: &TGUser{ID: 77}}},
	}
}

// plainSends returns the plain-text (no parse_mode) sends: the reply
// path. Card sends carry HTML and are filtered out.
func plainSends(sent []streamSent) []streamSent {
	var out []streamSent
	for _, m := range sent {
		if m.ParseMode == "" {
			out = append(out, m)
		}
	}
	return out
}

// htmlSends/htmlEdits are the FINAL reply path since markdown
// rendering: finals carry parse_mode HTML, progressive streamed
// sends/edits stay plain. Card sends/edits are also HTML; tests
// that must exclude cards assert on text, not mode alone.
func htmlSends(sent []streamSent) []streamSent {
	var out []streamSent
	for _, m := range sent {
		if m.ParseMode == "HTML" {
			out = append(out, m)
		}
	}
	return out
}

func htmlEdits(edits []streamEdit) []streamEdit {
	var out []streamEdit
	for _, e := range edits {
		if e.ParseMode == "HTML" {
			out = append(out, e)
		}
	}
	return out
}

// isCardSend distinguishes terminal-card HTML sends from final
// reply HTML sends (finals are HTML since markdown rendering).
func isCardSend(m streamSent) bool {
	return m.ParseMode == "HTML" && strings.Contains(m.Text, cardHeader)
}

// isCannotSeeHTML pins the cannot-see final at full strength:
// HTML mode, exact converted text, code tag present, no literal
// backticks left.
func isCannotSeeHTML(m streamSent) bool {
	return m.ParseMode == "HTML" &&
		m.Text == MarkdownToTelegramHTML(CannotSeeImagesMessage) &&
		strings.Contains(m.Text, "<code>deepseek-flash</code>") &&
		!strings.Contains(m.Text, "`")
}

func plainEdits(edits []streamEdit) []streamEdit {
	var out []streamEdit
	for _, e := range edits {
		if e.ParseMode == "" {
			out = append(out, e)
		}
	}
	return out
}

// TestPollStreamReplyStreamsProgressively is the P2-3 exit shape: a
// long reply appears as one message that is edited as text arrives
// (send + >=2 intermediate edits), and the final edit is the complete
// reply plus the usage footer, byte-identical to the whole-message
// path. Progressive sends/edits are plain text (no parse_mode),
// so partial markup can never fail an edit; the final edit is
// HTML (markdown rendering).
func TestPollStreamReplyStreamsProgressively(t *testing.T) {
	fake := &streamFake{updates: streamUpdate()}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	g := newTestGateway(t, srv)

	part1 := strings.Repeat("alpha ", 10) // 60 chars: past the first-flush threshold
	part2 := strings.Repeat("beta ", 12)
	part3 := strings.Repeat("gamma ", 10)
	stats := &core.TurnStats{Provider: "or-free", Model: "or-free", Tokens: 1240, Steps: 1, Duration: 4200 * time.Millisecond}
	handler := func(ctx context.Context, chatID int64, text string, images []model.ImageContent, emit func(core.ProgressEvent)) (string, *core.TurnStats, error) {
		emit(delta(part1))
		// Let the edit throttle window pass so the next delta edits.
		time.Sleep(streamEditThrottle + 150*time.Millisecond)
		emit(delta(part2))
		time.Sleep(streamEditThrottle + 150*time.Millisecond)
		emit(delta(part3))
		return part1 + part2 + part3, stats, nil
	}
	cancel, errCh := runPollStream(t, g, handler)
	defer stopPollStream(t, cancel, errCh)

	wantFinal := part1 + part2 + part3 + "\n\n— 1,240 tokens"
	waitFor(t, "final streamed edit with footer", func() bool {
		_, edits, _ := fake.snapshot()
		he := htmlEdits(edits)
		return len(he) > 0 && he[len(he)-1].Text == wantFinal
	})

	sent, edits, _ := fake.snapshot()
	plain := plainSends(sent)
	if len(plain) != 1 {
		t.Fatalf("plain sends = %d (%+v), want exactly 1 (the streamed message)", len(plain), plain)
	}
	if plain[0].Text != part1 {
		t.Fatalf("first send = %q, want first chunk %q", plain[0].Text, part1)
	}
	pe := plainEdits(edits)
	// >=2 intermediate plain edits, then exactly one HTML final
	// edit, all on the streamed message.
	if len(pe) < 2 {
		t.Fatalf("plain edits = %d (%+v), want >=2 intermediate", len(pe), pe)
	}
	he := htmlEdits(edits)
	if len(he) != 1 {
		t.Fatalf("html final edits = %d (%+v), want exactly 1", len(he), he)
	}
	for _, e := range append(append([]streamEdit{}, pe...), he...) {
		if e.MessageID != plain[0].MsgID {
			t.Fatalf("edit on message %d, want streamed message %d", e.MessageID, plain[0].MsgID)
		}
	}
	if pe[0].Text != part1+part2 {
		t.Fatalf("first edit = %q, want %q", pe[0].Text, part1+part2)
	}
	if he[0].Text != wantFinal {
		t.Fatalf("final edit = %q, want %q", he[0].Text, wantFinal)
	}
}

// TestPollStreamShortReplySingleMessage: a reply that completes
// before the first-flush threshold is one whole message, no edits —
// streaming must not spam short turns.
func TestPollStreamShortReplySingleMessage(t *testing.T) {
	fake := &streamFake{updates: streamUpdate()}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	g := newTestGateway(t, srv)

	stats := &core.TurnStats{Provider: "or-free", Model: "or-free", Tokens: 10, Steps: 1, Duration: time.Second}
	handler := func(ctx context.Context, chatID int64, text string, images []model.ImageContent, emit func(core.ProgressEvent)) (string, *core.TurnStats, error) {
		emit(delta("ok"))
		emit(delta(" done"))
		return "ok done", stats, nil
	}
	cancel, errCh := runPollStream(t, g, handler)
	defer stopPollStream(t, cancel, errCh)

	waitFor(t, "whole reply", func() bool {
		sent, _, _ := fake.snapshot()
		return len(htmlSends(sent)) == 1
	})
	// Settle: no edit may follow.
	time.Sleep(300 * time.Millisecond)
	sent, edits, _ := fake.snapshot()
	final := htmlSends(sent)
	if len(final) != 1 || final[0].Text != "ok done\n\n— 10 tokens" {
		t.Fatalf("html final sends = %+v, want one whole reply with footer", final)
	}
	if plain := plainSends(sent); len(plain) != 0 {
		t.Fatalf("plain sends = %+v, want none (final is HTML)", plain)
	}
	if len(edits) != 0 {
		t.Fatalf("edits = %+v, want none for a short reply", edits)
	}
}

// TestPollStreamMidStreamErrorKeepsPartial: the provider fails after
// text already streamed — the streamed message's final state is the
// partial text plus the error note, never a dangling half message,
// and no second apology message is sent.
func TestPollStreamMidStreamErrorKeepsPartial(t *testing.T) {
	fake := &streamFake{updates: streamUpdate()}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	g := newTestGateway(t, srv)

	partial := strings.Repeat("partial answer ", 5) // 75 chars
	handler := func(ctx context.Context, chatID int64, text string, images []model.ImageContent, emit func(core.ProgressEvent)) (string, *core.TurnStats, error) {
		emit(delta(partial))
		return "", nil, errors.New("provider exploded")
	}
	cancel, errCh := runPollStream(t, g, handler)
	defer stopPollStream(t, cancel, errCh)

	waitFor(t, "partial + error edit", func() bool {
		_, edits, _ := fake.snapshot()
		he := htmlEdits(edits)
		return len(he) > 0 && strings.Contains(he[len(he)-1].Text, "Sorry, I hit an error: provider exploded")
	})
	sent, edits, _ := fake.snapshot()
	if plain := plainSends(sent); len(plain) != 1 {
		t.Fatalf("plain sends = %+v, want only the streamed message", plain)
	}
	if hs := htmlSends(sent); len(hs) != 0 {
		t.Fatalf("html sends = %+v, want no second apology message", hs)
	}
	he := htmlEdits(edits)
	final := he[len(he)-1].Text
	if !strings.HasPrefix(final, partial) {
		t.Fatalf("final edit = %q, want partial text %q first", final, partial)
	}
}

// TestPollStreamErrorBeforeTextWholeApology: an error before any
// delta keeps today's whole-message apology path exactly.
func TestPollStreamErrorBeforeTextWholeApology(t *testing.T) {
	fake := &streamFake{updates: streamUpdate()}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	g := newTestGateway(t, srv)

	handler := func(ctx context.Context, chatID int64, text string, images []model.ImageContent, emit func(core.ProgressEvent)) (string, *core.TurnStats, error) {
		return "", nil, errors.New("budget refused")
	}
	cancel, errCh := runPollStream(t, g, handler)
	defer stopPollStream(t, cancel, errCh)

	waitFor(t, "apology", func() bool {
		sent, _, _ := fake.snapshot()
		return len(htmlSends(sent)) == 1
	})
	sent, edits, _ := fake.snapshot()
	if got := htmlSends(sent)[0].Text; got != "Sorry, I hit an error: budget refused" {
		t.Fatalf("apology = %q", got)
	}
	if plain := plainSends(sent); len(plain) != 0 {
		t.Fatalf("plain sends = %+v, want none (apology final is HTML)", plain)
	}
	if len(edits) != 0 {
		t.Fatalf("edits = %+v, want none", edits)
	}
}

// TestPollStreamLongReplySplitsLikeWholePath: a final reply over
// 4096 runes ends as the same split the whole-message path sends:
// chunk 1 in the streamed message (final edit), the rest as new
// messages in order; concatenation is byte-identical to the reply
// plus footer.
func TestPollStreamLongReplySplitsLikeWholePath(t *testing.T) {
	fake := &streamFake{updates: streamUpdate()}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	g := newTestGateway(t, srv)

	reply := strings.Repeat("x", 9000)
	stats := &core.TurnStats{Provider: "or-free", Model: "or-free", Tokens: 10, Steps: 1, Duration: time.Second}
	handler := func(ctx context.Context, chatID int64, text string, images []model.ImageContent, emit func(core.ProgressEvent)) (string, *core.TurnStats, error) {
		emit(delta(strings.Repeat("x", 100)))
		emit(delta(strings.Repeat("x", 8900)))
		return reply, stats, nil
	}
	cancel, errCh := runPollStream(t, g, handler)
	defer stopPollStream(t, cancel, errCh)

	want := reply + "\n\n— 10 tokens"
	wantChunks := splitMessage(want)
	waitFor(t, "long reply chunks", func() bool {
		sent, edits, _ := fake.snapshot()
		// streamed plain send + (chunks-1) HTML follow-up sends,
		// HTML final edit landed
		return len(plainSends(sent)) == 1 && len(htmlSends(sent)) == len(wantChunks)-1 && len(htmlEdits(edits)) >= 1
	})
	sent, edits, _ := fake.snapshot()
	followUps := htmlSends(sent)
	he := htmlEdits(edits)
	// No edit ever exceeds the Telegram limit.
	for _, e := range edits {
		if len([]rune(e.Text)) > MaxMessageLength {
			t.Fatalf("edit of %d runes exceeds %d", len([]rune(e.Text)), MaxMessageLength)
		}
	}
	if he[len(he)-1].Text != wantChunks[0] {
		t.Fatalf("final edit is not chunk 1 of the whole-path split")
	}
	var joined strings.Builder
	joined.WriteString(he[len(he)-1].Text)
	for _, m := range followUps {
		joined.WriteString(m.Text)
	}
	if joined.String() != want {
		t.Fatalf("joined chunks differ from whole-path reply+footer (len %d vs %d)", joined.Len(), len(want))
	}
}

// --- replyStreamer unit tests (shrunk tunables) ---

func testStreamer(t *testing.T, fake *streamFake) *replyStreamer {
	t.Helper()
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	g := newTestGateway(t, srv)
	s := newReplyStreamer(g, context.Background(), 77)
	s.throttle = 200 * time.Millisecond
	s.tick = 10 * time.Millisecond
	return s
}

// TestReplyStreamerThrottleCoalesces: bursts inside the throttle
// window produce no edit; the ticker flushes the coalesced latest
// text once the window passes. At most one edit per window.
func TestReplyStreamerThrottleCoalesces(t *testing.T) {
	fake := &streamFake{}
	s := testStreamer(t, fake)
	s.onEvent(delta(strings.Repeat("a", 60))) // creates the message
	for i := 0; i < 20; i++ {
		s.onEvent(delta("b"))
	}
	sent, edits, _ := fake.snapshot()
	if len(plainSends(sent)) != 1 {
		t.Fatalf("sends = %+v, want 1", sent)
	}
	if pe := plainEdits(edits); len(pe) != 0 {
		t.Fatalf("edits inside throttle window = %+v, want none", pe)
	}
	waitFor(t, "ticker flush after throttle window", func() bool {
		_, edits, _ := fake.snapshot()
		return len(plainEdits(edits)) == 1
	})
	_, edits, _ = fake.snapshot()
	want := strings.Repeat("a", 60) + strings.Repeat("b", 20)
	if got := plainEdits(edits)[0].Text; got != want {
		t.Fatalf("coalesced edit = %q, want %q", got, want)
	}
	if !s.finish(want + "\n\n— footer") {
		t.Fatal("finish returned false, want streamed final")
	}
}

// TestReplyStreamerEditFailureFallsBackWhole: an edit API failure
// (message deleted / flood) stops streaming; finish declines so the
// caller sends the final reply as a new whole message.
func TestReplyStreamerEditFailureFallsBackWhole(t *testing.T) {
	fake := &streamFake{failFirstEdit: true}
	s := testStreamer(t, fake)
	s.throttle = 0
	s.onEvent(delta(strings.Repeat("a", 60))) // send ok
	s.onEvent(delta(strings.Repeat("b", 60))) // edit fails
	if s.finish("final reply") {
		t.Fatal("finish returned true after edit failure, want false (whole-message fallback)")
	}
	sent, edits, _ := fake.snapshot()
	if len(plainSends(sent)) != 1 || len(plainEdits(edits)) != 0 {
		t.Fatalf("sent=%+v edits=%+v, want 1 send 0 successful edits", sent, edits)
	}
}

// TestReplyStreamerStepResetReplacesPreamble: text from a tool-call
// step is replaced by the next step's text, never concatenated; the
// error partial is the latest step text.
func TestReplyStreamerStepResetReplacesPreamble(t *testing.T) {
	fake := &streamFake{}
	s := testStreamer(t, fake)
	s.throttle = 0
	s.onEvent(core.ProgressEvent{Kind: core.EventStepStarted, Step: 1})
	s.onEvent(delta("preamble: checking that for you now, one moment please"))
	s.onEvent(core.ProgressEvent{Kind: core.EventStepStarted, Step: 2})
	s.onEvent(delta("the actual final answer, which replaces the preamble text"))
	_, edits, _ := fake.snapshot()
	pe := plainEdits(edits)
	if len(pe) != 1 || !strings.HasPrefix(pe[0].Text, "the actual final answer") {
		t.Fatalf("edits = %+v, want one edit with only the final-step text", pe)
	}
	if got := s.partialText(); !strings.HasPrefix(got, "the actual final answer") {
		t.Fatalf("partial = %q", got)
	}
	s.finishStopped()
}

// TestReplyStreamerFirstFlushDelay: small first text appears after
// the first-flush delay even below the rune threshold (slow-starting
// long reply), via the ticker.
func TestReplyStreamerFirstFlushDelay(t *testing.T) {
	fake := &streamFake{}
	s := testStreamer(t, fake)
	s.firstDelay = 50 * time.Millisecond
	s.onEvent(delta("hi")) // below 48 runes: no immediate send
	sent, _, _ := fake.snapshot()
	if len(sent) != 0 {
		t.Fatalf("sent immediately = %+v, want gated", sent)
	}
	waitFor(t, "delayed first flush", func() bool {
		sent, _, _ := fake.snapshot()
		return len(plainSends(sent)) == 1
	})
	s.finishStopped()
	_, edits, _ := fake.snapshot()
	pe := plainEdits(edits)
	if len(pe) != 1 || pe[0].Text != "hi\n\n⏹ (stopped)" {
		t.Fatalf("stopped edit = %+v", pe)
	}
}

// TestReplyStreamerStoppedNothingShown: a suppressed turn that
// never showed text sends nothing.
func TestReplyStreamerStoppedNothingShown(t *testing.T) {
	fake := &streamFake{}
	s := testStreamer(t, fake)
	s.onEvent(delta("tiny"))
	s.finishStopped()
	sent, edits, _ := fake.snapshot()
	if len(sent) != 0 || len(edits) != 0 {
		t.Fatalf("sent=%+v edits=%+v, want silence", sent, edits)
	}
}
