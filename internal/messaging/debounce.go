package messaging

// Message debounce coalescing (owner order 2026-12-14, staging
// note 5661ffd): messages arriving within 2 seconds from the
// same chat are ONE message/turn. A big message the Telegram
// client split into parts used to get a separate response per
// part; now the parts coalesce, in order, joined with newlines,
// after a 2s quiet window (each new part resets the window).
//
// All-surfaces rule (f57210d): the coalescer here is the
// surface-agnostic core — keyed buffers, quiet-window timers,
// caps — with no Telegram types in its mechanics beyond the
// Update it carries. Telegram is the first adapter (PollStream
// dispatch in telegram_stream.go); a TUI/UI paste-burst adapter
// reuses the same buffer with its own key. The key is
// (chat, sender), not chat alone: in a group, two members
// typing at once must never merge into one turn under the first
// sender's identity.
//
// Semantics (adapter-enforced, pinned by tests):
//   - Plain text coalesces. Commands bypass immediately — and
//     flush any pending text ahead of themselves first, so
//     "hello" then "/new" runs in that order, unmerged.
//   - Photo/voice/document/other media are never dropped and
//     never merged into a text buffer: their arrival flushes
//     pending text first (ordering), then they take their own
//     existing path (caption+document is already one turn).
//     Cross-type single-turn coalescing is a written remainder,
//     not silently half-done.
//   - Approval callbacks are unaffected: they dispatch in pass 1
//     and never wait on a debounce window.
//   - A typed answer to a pending ask_user_question bypasses:
//     coalescing it with a following message would corrupt the
//     answer the waiting turn is blocked on. Residual race
//     (fix round 1 P3, documented not fixed): the check runs at
//     dispatch, so text buffered just before a question becomes
//     pending still coalesces; at flush, handleTurn's reply-
//     chain check consumes the merged text as the answer if the
//     question is still pending, so a multi-part answer arrives
//     joined rather than first-part-only, and a question that
//     times out inside the window turns the buffer into a
//     normal turn. The window is 2s and no message is dropped;
//     unmerging at flush would need its own ordering proof.
//   - Typing is shown during the window.
//   - Buffered updates stay undecided (offset confirmation is
//     still completion-only, F-A8-2): a crash inside the window
//     re-delivers every part. Close drops pending buffers
//     without flushing for the same reason — shutdown must not
//     run turns nobody will see, and redelivery is safe.
//
// Switchable fallback: WithMessageDebounce(0) disables; the
// production wirings enable DefaultMessageDebounce (2s) unless
// ORION_MESSAGE_DEBOUNCE_MS overrides it (0 disables there too).

import (
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// DefaultMessageDebounce is the owner-specified quiet window.
const DefaultMessageDebounce = 2 * time.Second

// maxMessageDebounce caps the env override: a typo'd huge window
// must not mute the bot for minutes.
const maxMessageDebounce = 30 * time.Second

// Buffer caps: past either, the buffer flushes immediately
// instead of growing (a flood must not become a memory sink or
// an unbounded single turn). 32 Telegram-sized parts is already
// ~128k characters.
const (
	maxDebounceParts = 32
	maxDebounceRunes = 128 << 10
)

// MessageDebounceFromEnv resolves the production debounce window:
// ORION_MESSAGE_DEBOUNCE_MS when set to a valid non-negative
// millisecond count (0 disables, clamped to maxMessageDebounce),
// DefaultMessageDebounce otherwise (unset or invalid — a typo
// must not silently disable the owner's coalescing).
func MessageDebounceFromEnv() time.Duration {
	raw := strings.TrimSpace(os.Getenv("ORION_MESSAGE_DEBOUNCE_MS"))
	if raw == "" {
		return DefaultMessageDebounce
	}
	ms, err := strconv.Atoi(raw)
	if err != nil || ms < 0 {
		return DefaultMessageDebounce
	}
	// Clamp BEFORE converting: time.Duration(ms)*time.Millisecond
	// overflows int64 nanoseconds for ms > ~9.22e12 and wraps
	// negative/small, which would slip past the cap and silently
	// disable (or shrink) coalescing instead of capping at 30s.
	if ms > int(maxMessageDebounce/time.Millisecond) {
		return maxMessageDebounce
	}
	return time.Duration(ms) * time.Millisecond
}

// WithMessageDebounce sets the per-(chat,sender) quiet window
// for coalescing rapid plain-text messages into one turn (see
// the file comment). Zero or negative disables coalescing.
// Production wirings pass MessageDebounceFromEnv(); embedders
// and tests that never pass it keep immediate dispatch.
func WithMessageDebounce(d time.Duration) GatewayOption {
	return func(g *TelegramGateway) {
		if d < 0 {
			d = 0
		}
		g.debounceWindow = d
	}
}

// debounceKey identifies one coalescing stream: a chat AND a
// sender (group members never merge into each other).
type debounceKey struct {
	chatID   int64
	senderID int64
}

type debouncePending struct {
	parts []Update
	runes int
	timer *time.Timer
	gen   int64
}

// debouncer is the coalescing core. onFlush runs the merged
// turn dispatch for a taken buffer; it is called serialised
// (flushMu) so two flushes can never stamp/dispatch out of
// order, and it must be quick (spawn, don't run the turn).
// onBuffer, when set, is notified on each buffered part with
// whether it opened the buffer (the typing indicator seam); it
// too must be quick/non-blocking.
type debouncer struct {
	window   time.Duration
	onFlush  func(key debounceKey, parts []Update)
	onBuffer func(key debounceKey, first bool)

	flushMu sync.Mutex
	mu      sync.Mutex
	pending map[debounceKey]*debouncePending
	// seq is the monotonic generation source for every buffer:
	// generations never repeat, even after flushKey deletes a
	// buffer and a new one opens for the same key, so a stale
	// timer that lost the Stop race can never match (and early-
	// flush) the next buffer (fix round 1 P2-2).
	seq    int64
	closed bool
}

func newDebouncer(window time.Duration, onFlush func(debounceKey, []Update), onBuffer func(debounceKey, bool)) *debouncer {
	return &debouncer{window: window, onFlush: onFlush, onBuffer: onBuffer, pending: map[debounceKey]*debouncePending{}}
}

// enabled reports whether coalescing is on at all.
func (d *debouncer) enabled() bool { return d != nil && d.window > 0 }

// add buffers upd under key and (re)arms the quiet window. It
// reports false when coalescing is disabled/closed — the caller
// then dispatches immediately, exactly as before debounce
// existed. Hitting a cap flushes the buffer (including this
// part) at once and still reports true: the part was taken.
func (d *debouncer) add(key debounceKey, upd Update) bool {
	if !d.enabled() {
		return false
	}
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return false
	}
	p, ok := d.pending[key]
	first := !ok
	if !ok {
		p = &debouncePending{}
		d.pending[key] = p
	}
	p.parts = append(p.parts, upd)
	p.runes += len([]rune(upd.Message.Text))
	d.seq++
	p.gen = d.seq
	gen := p.gen
	full := len(p.parts) >= maxDebounceParts || p.runes >= maxDebounceRunes
	if p.timer != nil {
		p.timer.Stop()
	}
	if !full {
		p.timer = time.AfterFunc(d.window, func() { d.flushGen(key, gen) })
	}
	d.mu.Unlock()
	if d.onBuffer != nil {
		d.onBuffer(key, first)
	}
	if full {
		d.flushKey(key)
	}
	return true
}

// flushGen flushes only when gen is still the buffer's current
// generation — a timer that lost the race with a newer part (or
// a manual flush) must not flush the newer buffer early.
func (d *debouncer) flushGen(key debounceKey, gen int64) {
	d.flushMu.Lock()
	defer d.flushMu.Unlock()
	d.mu.Lock()
	p, ok := d.pending[key]
	if !ok || d.closed || p.gen != gen {
		d.mu.Unlock()
		return
	}
	parts := p.parts
	delete(d.pending, key)
	d.mu.Unlock()
	d.onFlush(key, parts)
}

// flushKey flushes key's pending buffer now, if any (command /
// media arrival: pending text runs ahead of them, in order).
func (d *debouncer) flushKey(key debounceKey) {
	if !d.enabled() {
		return
	}
	d.flushMu.Lock()
	defer d.flushMu.Unlock()
	d.mu.Lock()
	p, ok := d.pending[key]
	if !ok || d.closed {
		d.mu.Unlock()
		return
	}
	if p.timer != nil {
		p.timer.Stop()
	}
	parts := p.parts
	delete(d.pending, key)
	d.mu.Unlock()
	d.onFlush(key, parts)
}

// close stops every timer and drops pending buffers unflushed:
// their updates stay undecided and Telegram re-delivers them to
// the next poller (at-least-once), which is safer than running
// turns during shutdown.
func (d *debouncer) close() {
	if d == nil {
		return
	}
	d.mu.Lock()
	d.closed = true
	for key, p := range d.pending {
		if p.timer != nil {
			p.timer.Stop()
		}
		delete(d.pending, key)
	}
	d.mu.Unlock()
	// Wait out a flush already in progress (flushGen/flushKey hold
	// flushMu across onFlush): after close returns, no onFlush can
	// spawn a turn behind shutdown's back — a timer that lost the
	// Stop race sees closed and drops its buffer undecided
	// (pollerlock855). onFlush only spawns, so this never blocks
	// on a turn itself.
	d.flushMu.Lock()
	d.flushMu.Unlock()
}

// mergeDebouncedUpdates folds buffered parts into the single
// update the merged turn runs as: the first part's identity
// (update/message ids, chat, sender — the tool-journal and
// inbox identity), texts joined with newlines in arrival order,
// and the last non-empty reply target any part carried (a
// split message's first part may reply to something; a later
// follow-up replying to the running turn's own message is the
// related/steer signal and must not be lost by merging).
// Originals are never mutated.
func mergeDebouncedUpdates(parts []Update) Update {
	merged := parts[0]
	msg := *parts[0].Message
	texts := make([]string, 0, len(parts))
	for _, p := range parts {
		texts = append(texts, p.Message.Text)
		if p.Message.ReplyToMessage != nil {
			msg.ReplyToMessage = p.Message.ReplyToMessage
		}
	}
	msg.Text = strings.Join(texts, "\n")
	merged.Message = &msg
	return merged
}

// questionPendingFor reports whether an ask_user_question is
// waiting on a typed answer in this chat. Such an answer
// bypasses debounce (see the file comment).
func (g *TelegramGateway) questionPendingFor(chatID int64) bool {
	if g == nil {
		return false
	}
	g.mu.Lock()
	q := g.questions
	g.mu.Unlock()
	if q == nil {
		return false
	}
	_, ok := q.PendingForChat(chatID)
	return ok
}

// maxTypingGateEntries bounds the typing-indicator bookkeeping:
// one entry per (chat,sender) ever seen would grow without
// limit over a long-lived poller (fix round 1 P3). Typing is
// cosmetic, so at the cap stale entries are pruned and, if the
// map is still full of fresh entries, it is cleared outright —
// the worst case is one extra typing action per key.
const maxTypingGateEntries = 1024

// typingGate rate-limits the debounce window's typing indicator
// per key: due on a buffer's first part, then at most every
// interval. It owns its mutex; the map is bounded (see above).
type typingGate struct {
	mu       sync.Mutex
	interval time.Duration
	last     map[debounceKey]time.Time
}

func newTypingGate(interval time.Duration) *typingGate {
	return &typingGate{interval: interval, last: map[debounceKey]time.Time{}}
}

// due reports whether a typing action should be sent for key
// now, recording the send when it returns true.
func (t *typingGate) due(key debounceKey, first bool, now time.Time) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !first && now.Sub(t.last[key]) < t.interval {
		return false
	}
	if _, ok := t.last[key]; !ok && len(t.last) >= maxTypingGateEntries {
		for k, at := range t.last {
			if now.Sub(at) >= t.interval {
				delete(t.last, k)
			}
		}
		if len(t.last) >= maxTypingGateEntries {
			clear(t.last)
		}
	}
	t.last[key] = now
	return true
}
