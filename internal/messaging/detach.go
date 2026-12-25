// S9-1 (Orion Core): main-turn detach.
//
// A main turn that is still running after the detach window is
// acknowledged once as background work and the surface handler
// returns — the chat stays free (new messages, commands, other chats).
// The turn keeps its FIFO ticket and its per-chat lock; when it ends,
// the body's own sendTurnResult delivers the result to the originating
// chat exactly once (single goroutine, single reply).
//
// Opt-in: WithDetachAfter(d) turns it on for a gateway. Zero (the
// default, and every existing test) is the old synchronous behaviour.
//
// greet1341/detachack1343: a direct single-token turn arms the
// window only when core escapes it to the tool lane
// (EventDirectEscape1343) — a slow direct answer never acks,
// escaped slow work acks exactly once (see telegram_stream.go).
package messaging

import (
	"strings"
	"time"
)

// DefaultDetachAfter is the production detach window wired by the
// oriond/orion gateways: a main turn still running after 1.5s is
// acknowledged as background work (S9-1 proof: ack <2s).
const DefaultDetachAfter = 1500 * time.Millisecond

// detachAckKey is the dedupe key for the one-shot detach ack: a
// redelivered update carries the same update id, so it never acks a
// second time.
type detachAckKey struct {
	chatID   int64
	updateID int64
}

// WithDetachAfter enables main-turn detach (S9-1): a turn still
// running after d is acknowledged as background work and the handler
// returns at once. The result is delivered to the same chat when the
// turn finishes. d <= 0 disables (default).
func WithDetachAfter(d time.Duration) GatewayOption {
	return func(g *TelegramGateway) {
		g.detachAfter = d
	}
}

// claimDetachAck reports whether this (chat, update) may send the
// detach ack — true only the first time. An update with no id
// (updateID 0, synthetic/test dispatches) is never deduped.
func (g *TelegramGateway) claimDetachAck(chatID, updateID int64) bool {
	if g == nil {
		return false
	}
	if updateID == 0 {
		return true
	}
	_, loaded := g.detachAcked.LoadOrStore(detachAckKey{chatID: chatID, updateID: updateID}, struct{}{})
	return !loaded
}

// detachAckText is the one short ack: work started and what it is.
// (How to check/stop it — /status, /stop — becomes true with S9-3's
// command fast-path; promising it before that would be a lie.)
func detachAckText(text string) string {
	what := strings.Join(strings.Fields(text), " ")
	if r := []rune(what); len(r) > 60 {
		what = strings.TrimSpace(string(r[:60])) + "…"
	}
	if what == "" {
		what = "your request"
	}
	return "⏳ Started in the background: " + what + "\nThe chat is free — the result will arrive here when it's done. /status checks it, /stop cancels it, /steer <text> redirects it."
}
