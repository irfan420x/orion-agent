package messaging

// Progressive reply streaming for Telegram turns (M-C4, P2-3).
//
// A turn's provider text arrives as core.EventTextDelta events on
// PollStream's emit channel. replyStreamer turns that feed into one
// plain-text message that is edited in place as text grows, so a
// long reply is readable while the turn still runs instead of
// arriving whole at the end. The terminal card (tool progress) is
// a separate HTML message and is untouched by this.
//
// Safety shape — every failure degrades to today's behaviour:
//   - The final content is exactly what the whole-message path
//     sends (reply + usage footer + delivery report, split at
//     4096 UTF-16 units by splitMessage): chunk 1 lands as the final edit
//     of the streamed message, later chunks as new messages.
//   - A short/fast reply never creates a streamed message: the
//     first flush waits for streamFirstFlushRunes of text or
//     streamFirstFlushDelay of age, so a turn that completes
//     before either sends one whole message, no edit spam.
//   - Edits are throttled to at most one per streamEditThrottle
//     (Telegram flood limits; the terminal card already uses 1s)
//     and coalesce: only the latest text is ever sent. A ticker
//     flushes a slow trickle that stops arriving inside the
//     throttle window, so shown text never lags a full window
//     behind a paused stream.
//   - Any send/edit failure marks the streamer broken and stops
//     streaming; the caller then sends the final reply as a new
//     whole message. A streaming failure never fails the turn.
//   - Text is per provider step: EventStepStarted resets the
//     buffer, so a tool-call preamble (or a discarded premature
//     answer) is replaced by the next step's text instead of
//     being concatenated into the reply. The last non-empty step
//     text is kept as the partial for error finalisation.
//   - Intermediate display is capped at MaxMessageLength UTF-16 units
//     (first chunk, with a trailing ellipsis line when truncated)
//     so an edit can never fail for length; the final split is
//     the whole-path split, identical chunks.

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/irfan/orion/internal/core"
)

const (
	// streamEditThrottle is the minimum interval between edits of
	// the streamed reply message. Telegram rate-limits edits per
	// chat; 1s matches the terminal card's cardEditThrottle, and
	// the two together stay within a sustained ~2 API calls/s/chat
	// worst case while a turn runs.
	streamEditThrottle = time.Second
	// streamFirstFlushRunes is the buffered-text threshold for
	// creating the streamed message immediately: below it, a
	// reply is short enough that whole-message arrival is better
	// than a send plus edits.
	streamFirstFlushRunes = 48
	// streamFirstFlushDelay creates the streamed message anyway
	// once the first text is this old, so a slow-starting long
	// reply (small first chunks, then a pause) still appears
	// promptly instead of waiting for 48 runes.
	streamFirstFlushDelay = 700 * time.Millisecond
	// streamTickInterval is how often the flush ticker checks for
	// text held back by the throttle or the first-flush delay.
	streamTickInterval = 250 * time.Millisecond
)

// replyStreamer is one turn's progressive-reply state. All methods
// are safe for concurrent use: deltas arrive on the turn goroutine,
// the ticker flushes from its own, and finalisation runs on the
// handler goroutine after the turn returns.
type replyStreamer struct {
	g      *TelegramGateway
	ctx    context.Context
	chatID int64

	// Tunables, defaulted from the consts above; tests shrink them.
	throttle   time.Duration
	firstRunes int
	firstDelay time.Duration
	tick       time.Duration

	mu      sync.Mutex
	buf     strings.Builder // current step's text
	partial string          // last non-empty step text (error finalisation)
	firstAt time.Time       // first delta of the current step
	msgID   int64           // 0 until the streamed message exists
	// onMessageID, when set, is told the id of the streamed message
	// as soon as it exists (S2: a reply to it steers the run).
	onMessageID func(int64)
	// owner863, when set, is the turn's single message owner
	// (turnmsg863): creation/edits go through it so streamed text
	// and the terminal card share ONE message, and finalisation
	// never edits it after the owner final landed.
	owner863   *turnMessage863
	shown      string    // text last successfully shown
	lastFlush  time.Time // last successful send/edit
	broken     bool      // a send/edit failed: stop streaming
	done       bool      // finalised: no more flushes
	tickerStop chan struct{}
	tickerDone chan struct{}
}

func newReplyStreamer(g *TelegramGateway, ctx context.Context, chatID int64) *replyStreamer {
	return &replyStreamer{
		g:          g,
		ctx:        ctx,
		chatID:     chatID,
		throttle:   streamEditThrottle,
		firstRunes: streamFirstFlushRunes,
		firstDelay: streamFirstFlushDelay,
		tick:       streamTickInterval,
	}
}

// onEvent feeds one progress event. Only text deltas and step
// boundaries matter here; everything else is the card's business.
func (s *replyStreamer) onEvent(ev core.ProgressEvent) {
	switch ev.Kind {
	case core.EventStepStarted:
		s.mu.Lock()
		if s.buf.Len() > 0 {
			s.partial = s.buf.String()
			s.buf.Reset()
		}
		s.firstAt = time.Time{}
		s.mu.Unlock()
	case core.EventTextDelta:
		if ev.Text == "" {
			return
		}
		s.mu.Lock()
		if s.done || s.broken {
			s.mu.Unlock()
			return
		}
		if s.buf.Len() == 0 {
			s.firstAt = time.Now()
		}
		s.buf.WriteString(ev.Text)
		s.startTickerLocked()
		s.mu.Unlock()
		s.flush(false)
	}
}

// startTickerLocked launches the flush ticker on first use. The
// ticker exists only while a turn streams and is stopped by
// finish; it never outlives the turn.
func (s *replyStreamer) startTickerLocked() {
	if s.tickerStop != nil {
		return
	}
	s.tickerStop = make(chan struct{})
	s.tickerDone = make(chan struct{})
	stop, done, tick := s.tickerStop, s.tickerDone, s.tick
	go func() {
		defer close(done)
		t := time.NewTicker(tick)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				s.flush(false)
			}
		}
	}()
}

// displayLocked renders the intermediate text: the current step's
// buffer capped at MaxMessageLength UTF-16 code units (Telegram's
// limit unit, utf16split638), with an ellipsis line when
// truncated. "" means nothing worth showing yet.
func (s *replyStreamer) displayLocked() string {
	text := s.buf.String()
	if strings.TrimSpace(text) == "" {
		return ""
	}
	runes := []rune(text)
	if telegramUTF16Units(runes) > MaxMessageLength {
		return string(runes[:telegramPrefixRunes(runes, MaxMessageLength-2)]) + "\n…"
	}
	return text
}

// flush pushes the current display text to Telegram when the
// first-flush gate and the edit throttle allow. force (final
// catch-up before finish decides) is not used by the ticker path;
// finish does its own final edit. Best-effort: any failure marks
// the streamer broken and the final reply goes out whole.
func (s *replyStreamer) flush(force bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.done || s.broken {
		return
	}
	display := s.displayLocked()
	if display == "" || display == s.shown {
		return
	}
	now := time.Now()
	if s.msgID == 0 {
		// First flush gate: enough text, or old enough text.
		if !force && len([]rune(s.buf.String())) < s.firstRunes && now.Sub(s.firstAt) < s.firstDelay {
			return
		}
		send := s.g.SendMessageReturningID
		if s.owner863 != nil {
			send = func(_ context.Context, _ int64, text string) (int64, error) { return s.owner863.sendPlain(text) }
		}
		id, err := send(s.ctx, s.chatID, display)
		if err != nil {
			s.broken = true
			return
		}
		s.msgID = id
		if s.onMessageID != nil {
			s.onMessageID(id)
		}
	} else {
		if !force && now.Sub(s.lastFlush) < s.throttle {
			return // coalesce; the ticker or a later delta catches up
		}
		edit := s.g.EditMessageTextPlain
		if s.owner863 != nil {
			edit = func(_ context.Context, _ int64, id int64, text string) error { return s.owner863.editPlain(id, text) }
		}
		if err := edit(s.ctx, s.chatID, s.msgID, display); err != nil {
			s.broken = true
			return
		}
	}
	s.shown = display
	s.lastFlush = now
}

// started reports whether the streamed message exists (the user can
// already see partial text).
func (s *replyStreamer) started() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.msgID != 0
}

// partialText returns the best partial reply text: the current
// step's buffer, or the last completed step's text.
func (s *replyStreamer) partialText() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.buf.Len() > 0 {
		return s.buf.String()
	}
	return s.partial
}

// stopLocked ends streaming: no ticker, no further flushes.
func (s *replyStreamer) stopLocked() {
	s.done = true
	if s.tickerStop != nil {
		close(s.tickerStop)
		s.tickerStop = nil
	}
}

// finish delivers finalText as the streamed message's final state;
// see finishTracked. It returns false when the caller must send
// finalText whole as a new message.
func (s *replyStreamer) finish(finalText string) bool {
	handled, _ := s.finishTracked(finalText, nil)
	return handled
}

// finishTracked is finish with the F13 delivery outcome: chunk 1
// as an edit, any further splitMessage chunks as new messages —
// the same chunks, in the same order, as the whole-message
// SendMessage path — each confirmed part accounted via
// onConfirmed. It returns handled=false when nothing was
// streamed, streaming broke, or the final edit definitely failed
// (server replied, not accepted): the caller sends finalText
// whole as a new message and the partial message, if any, stays
// above it. An edit with an unknown outcome (no reply: it may
// have landed) is handled=true with an unknown result — resending
// whole could duplicate it, so recovery warns first instead. A
// follow-up chunk failure after chunk 1 landed is handled with a
// partial/unknown result: re-sending the whole reply would
// duplicate chunk 1.
func (s *replyStreamer) finishTracked(finalText string, onConfirmed func(sent int) error) (bool, deliveryResult) {
	if s.owner863 != nil && s.owner863.isFinalised() {
		s.stopOnly863()
		return false, deliveryResult{}
	}
	s.mu.Lock()
	s.stopLocked()
	msgID, broken, shown := s.msgID, s.broken, s.shown
	s.mu.Unlock()
	if msgID == 0 || broken || finalText == "" {
		return false, deliveryResult{}
	}
	chunks := splitMessage(finalText)
	total := len(chunks)
	if chunks[0] != shown {
		if err := s.g.EditMessageTextPlain(s.ctx, s.chatID, msgID, chunks[0]); err != nil {
			if classifyDeliveryError(err) == deliveryUnknown {
				return true, deliveryResult{Outcome: deliveryUnknown, SentParts: 0, TotalParts: total, Err: err}
			}
			return false, deliveryResult{}
		}
	}
	sent := 1
	if onConfirmed != nil {
		if err := onConfirmed(sent); err != nil {
			return true, deliveryResult{Outcome: deliveryUnknown, SentParts: 0, TotalParts: total, Err: err}
		}
	}
	for _, chunk := range chunks[1:] {
		if err := s.g.sendMessageOnce(s.ctx, s.chatID, chunk); err != nil {
			outcome := classifyDeliveryError(err)
			if outcome == deliveryFailed {
				outcome = deliveryPartial
			}
			s.g.logf("telegram stream: follow-up chunk send to chat %d %s: %v", s.chatID, outcome, err)
			return true, deliveryResult{Outcome: outcome, SentParts: sent, TotalParts: total, Err: err}
		}
		if onConfirmed != nil {
			if err := onConfirmed(sent + 1); err != nil {
				return true, deliveryResult{Outcome: deliveryUnknown, SentParts: sent, TotalParts: total, Err: err}
			}
		}
		sent++
	}
	return true, deliveryResult{Outcome: deliveryDelivered, SentParts: sent, TotalParts: total}
}

// finishError finalises a failed turn; see finishErrorTracked.
// It returns false when the caller sends the plain apology.
func (s *replyStreamer) finishError(note string) bool {
	handled, _ := s.finishErrorTracked(note, nil)
	return handled
}

// finishErrorTracked is finishError with the F13 tracker: when
// text already streamed (shown or merely buffered), the final
// state is the partial text plus the error note — never a
// dangling half message — kept durably before sending and
// delivered by edit when the streamed message exists, or as one
// whole message when it does not. With no partial text it
// returns handled=false and the caller sends the plain apology,
// exactly as before streaming existed.
func (s *replyStreamer) finishErrorTracked(note string, tracker *finalDelivery) (bool, deliveryResult) {
	partial := s.partialText()
	if strings.TrimSpace(partial) == "" {
		s.mu.Lock()
		s.stopLocked()
		s.mu.Unlock()
		return false, deliveryResult{}
	}
	text := partial + "\n\n⚠️ " + note
	tracker.storeFinal(text)
	if handled, res := s.finishTracked(text, tracker.partConfirmed); handled {
		tracker.finish(res)
		return true, res
	}
	// Not streamed (below the first-flush gate) or the final edit
	// definitely failed: one whole message carrying partial + note.
	res := s.g.sendFinalReplyParts(s.ctx, s.chatID, "error reply", text, tracker.partConfirmed)
	tracker.finish(res)
	return true, res
}

// finishStopped finalises a turn whose reply was suppressed;
// see finishStoppedTracked.
func (s *replyStreamer) finishStopped() {
	s.finishStoppedTracked(nil)
}

// finishStoppedTracked is finishStopped with the F13 tracker:
// if partial text is already visible, mark it stopped instead of
// leaving it dangling, keeping the stopped note durably until
// its delivery is confirmed; if nothing was shown, send nothing,
// exactly as before streaming existed.
func (s *replyStreamer) finishStoppedTracked(tracker *finalDelivery) deliveryResult {
	if s.owner863 != nil && s.owner863.isFinalised() {
		s.stopOnly863()
		return deliveryResult{}
	}
	if !s.started() {
		s.mu.Lock()
		s.stopLocked()
		s.mu.Unlock()
		return deliveryResult{}
	}
	partial := s.partialText()
	text := "⏹ (stopped)"
	if strings.TrimSpace(partial) != "" {
		text = partial + "\n\n" + text
	}
	tracker.storeFinal(text)
	if handled, res := s.finishTracked(text, tracker.partConfirmed); handled {
		tracker.finish(res)
		return res
	}
	res := s.g.sendFinalReplyParts(s.ctx, s.chatID, "stopped reply", text, tracker.partConfirmed)
	tracker.finish(res)
	return res
}

// stopOnly863 ends streaming without touching the message: the
// turn-message owner (or a fresh final) owns the final state.
func (s *replyStreamer) stopOnly863() {
	s.mu.Lock()
	s.stopLocked()
	s.mu.Unlock()
}

// retireToPointer ends streaming and, when a streamed message is
// visible, edits it down to a short pointer. It is the card-UX
// final-reply-last path: when a terminal card exists, the final
// reply is sent as a FRESH message after the card's final edit —
// editing the early streamed message in place would leave the
// answer buried above the card/approval messages that landed after
// it. The pointer keeps the early message honest (it was a partial)
// without duplicating the full answer above the card.
func (s *replyStreamer) retireToPointer() {
	if s.owner863 != nil {
		// turnmsg863: no pointer message — the owner message
		// becomes the final response itself.
		s.stopOnly863()
		return
	}
	s.mu.Lock()
	s.stopLocked()
	msgID, broken, shown := s.msgID, s.broken, s.shown
	s.mu.Unlock()
	const pointer = "⬇️ Final answer below."
	if msgID == 0 || broken || shown == pointer {
		return
	}
	_ = s.g.EditMessageTextPlain(s.ctx, s.chatID, msgID, pointer) // best-effort; the fresh final reply follows regardless
}
