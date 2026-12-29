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
	"sort"
	"strings"
	"sync"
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

// maxDetachAckedKeys is the hard cap on remembered detach acks
// (F14). Confirmed keys leave long before this in normal running;
// the cap only bites when the offset watermark is stuck behind an
// undecided update for a very long run.
const maxDetachAckedKeys = 1024

// detachAckSet is the bounded set of (chat, update) pairs that
// already got their one detach ack (F14). The old sync.Map was
// never pruned, so a long-running daemon accumulated one key per
// detached turn forever. Keys are evicted once their update is
// confirmed — the offset watermark has passed it, so Telegram
// will not redeliver it and the poller's decided set would skip
// a replay anyway — plus a hard cap evicting the oldest update
// ids first as a backstop. A recent, still-unconfirmed update
// always keeps its key, so its replay can never ack twice.
type detachAckSet struct {
	mu   sync.Mutex
	keys map[detachAckKey]struct{}
}

// claim records key and reports whether it was new. confirmedBelow
// is the offset watermark: keys with updateID below it are
// confirmed and evicted before the claim is judged.
func (s *detachAckSet) claim(key detachAckKey, confirmedBelow int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.keys == nil {
		s.keys = map[detachAckKey]struct{}{}
	}
	for k := range s.keys {
		if k.updateID < confirmedBelow {
			delete(s.keys, k)
		}
	}
	if _, ok := s.keys[key]; ok {
		return false
	}
	s.keys[key] = struct{}{}
	if len(s.keys) > maxDetachAckedKeys {
		// Backstop: evict oldest update ids first, never the
		// key just claimed (its replay protection is the
		// freshest there is).
		ordered := make([]detachAckKey, 0, len(s.keys))
		for k := range s.keys {
			if k != key {
				ordered = append(ordered, k)
			}
		}
		sort.Slice(ordered, func(i, j int) bool {
			if ordered[i].updateID != ordered[j].updateID {
				return ordered[i].updateID < ordered[j].updateID
			}
			return ordered[i].chatID < ordered[j].chatID
		})
		for _, k := range ordered[:len(s.keys)-maxDetachAckedKeys] {
			delete(s.keys, k)
		}
	}
	return true
}

func (s *detachAckSet) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.keys)
}

// claimDetachAck reports whether this (chat, update) may send the
// detach ack — true only the first time. An update with no id
// (updateID 0, synthetic/test dispatches) is never deduped.
func (g *TelegramGateway) claimDetachAck(chatID, updateID int64) bool {
	if g == nil {
		return false
	}
	if updateID != 0 && !g.detachAcked.claim(detachAckKey{chatID: chatID, updateID: updateID}, g.Offset()) {
		return false
	}
	// Once per chat session: later detached turns send no notice
	// (the final still arrives; /status /stop /steer keep working).
	g.bgNoticeMu.Lock()
	defer g.bgNoticeMu.Unlock()
	if g.bgNoticeSeen == nil {
		g.bgNoticeSeen = map[int64]bool{}
	}
	if g.bgNoticeSeen[chatID] {
		return false
	}
	g.bgNoticeSeen[chatID] = true
	return true
}

// releaseDetachAckNotice un-marks a chat whose notice send failed,
// so the next detached turn retries the one notice.
func (g *TelegramGateway) releaseDetachAckNotice(chatID int64) {
	g.bgNoticeMu.Lock()
	defer g.bgNoticeMu.Unlock()
	delete(g.bgNoticeSeen, chatID)
}

// F12: detachTransition is the ONE coordinated state transition
// between the detach timer and worker completion. Before it, an
// atomic "detached" flag was stored before the turnjob record
// was persisted and read unlocked by the worker: a worker
// finishing just before the timer (or during the record write)
// skipped its result-store/cleanup, the timer then recorded and
// acked an already-finished turn, and the leftover record was
// reported as a fake interrupted job after a restart. A failed
// record also still acked and advanced the offset, confirming
// an update with no durable record.
//
// States: running -> detached (persist succeeded) |
// persistFailed (persist errored) | finished (worker won).
// persist/store/remove run under mu, so completion can never
// interleave with the record write: a worker finishing during
// persist blocks briefly, then observes detached and stores its
// result into the record; a worker finishing first marks
// finished and the timer never persists or acks. Lock order:
// transition mu before turnJobMu (inside persist/store/remove),
// never the reverse.
type detachTransition struct {
	mu    sync.Mutex
	state detachState
}

type detachState int

const (
	detachRunning detachState = iota
	detachDetached
	detachPersistFailed
	detachFinished
)

// tryDetach is the timer leg: persist the turnjob record
// (file+dir synced, see saveTurnJobs) and only on success mark
// detached. detached=false with err=nil means the worker
// already finished — no record, no ack. An error means the
// record could not be made durable: the caller must keep the
// turn foreground (wait for the worker) so neither the ack nor
// the offset confirms an unrecorded update.
func (d *detachTransition) tryDetach(persist func() error) (detached bool, err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.state != detachRunning {
		return false, nil
	}
	if err := persist(); err != nil {
		d.state = detachPersistFailed
		return false, err
	}
	d.state = detachDetached
	return true, nil
}

// workerResult is the worker's result-ready leg: store the
// result into the durable record only when detached. When the
// worker wins the race it marks finished, which stops the
// timer from recording/acking a completed turn. After a
// persist failure the state is left alone so workerCleanup
// still attempts to remove any partially-renamed record.
func (d *detachTransition) workerResult(store func() error) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	switch d.state {
	case detachDetached:
		return store()
	case detachRunning:
		d.state = detachFinished
	}
	return nil
}

// workerFinal is the F13 final-delivery store leg: the sendable
// final (text, media refs, accounting) is stored under the
// transition mutex in every state — into the detached record,
// into a record created for a foreground finish (marking
// finished first so the timer can never persist/ack over it),
// or as a retry after a persist failure. Unlike workerResult it
// never skips the store: the final is kept until its delivery
// is confirmed, detached or not.
func (d *detachTransition) workerFinal(store func() error) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.state == detachRunning {
		d.state = detachFinished
	}
	return store()
}

// workerKeepDelivery is the cleanup leg when the final delivery
// is not confirmed: the record stays for recovery and only the
// transition is closed, so the timer can never ack afterwards.
func (d *detachTransition) workerKeepDelivery() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.state = detachFinished
}

// workerCleanup is the worker's final leg, after delivery:
// remove the durable record when detached, or attempt removal
// after a persist failure (a rename may have landed before a
// dir-sync error, and leaving it would fake an interrupted job
// on restart). A foreground finish has no record to remove.
func (d *detachTransition) workerCleanup(remove func() error) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	switch d.state {
	case detachDetached, detachPersistFailed:
		d.state = detachFinished
		return remove()
	case detachRunning:
		d.state = detachFinished
	}
	return nil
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
