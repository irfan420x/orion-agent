//go:build !windows

// S3c (multitask harness): idle handoff auto-turn.
//
// S3b records a finished, unfetched child result as a handoff and the
// NEXT main turn drains it into a delimited system block. When the chat
// is IDLE — no turn running, no queued owner message — there is no next
// turn until the owner writes, so the handoff would sit unseen. This
// file closes that: when a subagent task finishes for a chat that is
// idle, the daemon runs ONE automatic turn for that chat with a fixed
// prompt that points at the injected digest, and delivers the reply as
// a SILENT Telegram message (disable_notification).
//
// Bounded by construction:
//   - one turn per trigger, never a loop of its own: after the turn the
//     runner is done until another child finishes;
//   - at most autoMaxConsecutive consecutive auto turns per run chain
//     (a spawn-chain cannot loop forever — the rest waits for the
//     owner's turn);
//   - one auto turn per chat at a time; a trigger that arrives while one
//     is running sets a per-chat re-arm flag and the running chain runs
//     once more when it finishes (fix1: lost-wakeup closed);
//   - a busy chat is not skipped outright: the runner waits (bounded,
//     autoBusyRecheckMax) until the owner's turn ends, then collects —
//     if that turn drained the digest hasPending is false and no
//     synthetic turn runs (drained → no auto turn);
//   - the digest it reads is S3b-bounded (≤5 records × 1200 runes) and
//     the chat's own per-turn budget check still applies
//     (runChatTurnWithImages installs it). There is no separate token
//     cap here — the bound is structural (one bounded turn per chain).
package main

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/irfan/orion/internal/app"
	"github.com/irfan/orion/internal/inbox"
	"github.com/irfan/orion/internal/messaging"
)

// Bounds for the idle auto-turn runner.
const (
	// autoMaxConsecutive caps consecutive auto turns in one run chain
	// (a child finishing during an auto turn re-arms, but the chain
	// stops here and leaves the rest for the owner's turn).
	autoMaxConsecutive = 3
	// autoBusyRecheckMax bounds how long a busy chat waits for its
	// turn to end before the runner gives up (the owner's next turn
	// drains the digest anyway).
	autoBusyRecheckMax = 10 * time.Minute
	// autoBusyRecheckEvery is the busy-recheck poll interval.
	autoBusyRecheckEvery = 5 * time.Second
)

// autoHandoffPrompt is the synthetic user turn the idle auto-turn runs.
// The handoff digest itself arrives as a system block before it (S3b).
const autoHandoffPrompt = "A subagent you spawned finished while this chat was idle. Read the subagent-handoff digest in this turn's context, check its evidence with a tool if needed, and report the result to the owner briefly."

// autoHandoffDeps is the runner's seam — the daemon wires the real
// gateway/app, tests wire fakes.
type autoHandoffDeps struct {
	busy         func(chatID int64) bool
	inboxPending func(chatID int64) int
	collect      func(chatID int64)
	hasPending   func(chatID int64) bool
	runTurn      func(ctx context.Context, chatID int64, prompt string) (string, error)
	sendSilent   func(ctx context.Context, chatID int64, text string) error
	logf         func(format string, args ...any)
	timeout      time.Duration
	// busyRecheckMax/Every bound the busy-chat wait (tests shrink them).
	busyRecheckMax   time.Duration
	busyRecheckEvery time.Duration
}

type autoHandoffRunner struct {
	d     autoHandoffDeps
	mu    sync.Mutex
	buzy  map[int64]bool // a run chain is active for this chat
	rearm map[int64]bool // a trigger arrived while the chain ran
	// busyRecheckMax/Every are the busy-wait bounds (deps may shrink
	// them for tests via d.busyRecheck*).
}

func newAutoHandoffRunner(d autoHandoffDeps) *autoHandoffRunner {
	if d.timeout <= 0 {
		d.timeout = 2 * time.Minute
	}
	if d.busyRecheckMax <= 0 {
		d.busyRecheckMax = autoBusyRecheckMax
	}
	if d.busyRecheckEvery <= 0 {
		d.busyRecheckEvery = autoBusyRecheckEvery
	}
	return &autoHandoffRunner{d: d, buzy: map[int64]bool{}, rearm: map[int64]bool{}}
}

// onFinish is the subagent.Manager onFinish hook: quick, spawns the
// actual work so it never blocks the task's completion.
func (r *autoHandoffRunner) onFinish(taskID string, chatID int64) {
	if r == nil || chatID == 0 {
		return
	}
	go r.maybeRun(chatID)
}

// maybeRun runs the idle auto-turn chain for chatID: at most
// autoMaxConsecutive turns, one at a time per chat. A trigger that
// arrives while the chain is active is NOT dropped — it sets the
// re-arm flag and the chain loops once more (S3c fix round 1: lost
// wakeup when a second child finished during the first auto turn).
func (r *autoHandoffRunner) maybeRun(chatID int64) {
	if r == nil {
		return
	}
	r.mu.Lock()
	if r.buzy[chatID] {
		r.rearm[chatID] = true
		r.mu.Unlock()
		return
	}
	r.buzy[chatID] = true
	r.mu.Unlock()

	for attempt := 0; attempt < autoMaxConsecutive; attempt++ {
		r.runOnce(chatID)
		// The exit check and the release are ONE critical section
		// (S3c P3): a trigger arriving after this unlock sees buzy
		// cleared and starts a fresh chain; a trigger arriving before
		// it sets rearm and is seen here — no lost wakeup in the gap.
		r.mu.Lock()
		more := r.rearm[chatID]
		r.rearm[chatID] = false
		if !more {
			delete(r.buzy, chatID)
			r.mu.Unlock()
			return
		}
		r.mu.Unlock()
		// Re-armed: another trigger arrived during the turn. Loop —
		// runOnce re-checks pending, so a drained/empty queue stops it.
	}
	// Bound hit: release atomically, dropping any pending rearm — the
	// rest waits for the owner's turn.
	r.mu.Lock()
	delete(r.buzy, chatID)
	delete(r.rearm, chatID)
	r.mu.Unlock()
}

// runOnce is one attempt of the chain: wait out a busy chat (bounded),
// collect, and if a handoff is pending run ONE auto turn + silent reply.
func (r *autoHandoffRunner) runOnce(chatID int64) {
	// A busy chat is waited out, not skipped (S3c fix round 1): the
	// owner's turn may have passed its digest-injection point, so a
	// child that finished mid-turn is not seen by it. After the turn
	// ends we collect and check pending — if the owner turn DID drain
	// the digest, hasPending is false and no synthetic turn runs.
	if r.d.busy != nil && r.d.busy(chatID) {
		deadline := time.Now().Add(r.d.busyRecheckMax)
		for r.d.busy(chatID) {
			if !time.Now().Before(deadline) {
				return // bounded: the owner's next turn drains it
			}
			time.Sleep(r.d.busyRecheckEvery)
		}
	}
	// A queued owner message drains the digest itself.
	if r.d.inboxPending != nil && r.d.inboxPending(chatID) > 0 {
		return
	}
	if r.d.collect != nil {
		r.d.collect(chatID)
	}
	if r.d.hasPending != nil && !r.d.hasPending(chatID) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), r.d.timeout)
	defer cancel()
	reply, err := r.d.runTurn(ctx, chatID, autoHandoffPrompt)
	if err != nil {
		if r.d.logf != nil {
			r.d.logf("oriond: idle handoff auto-turn for chat %d failed: %v", chatID, err)
		}
		return
	}
	if strings.TrimSpace(reply) == "" {
		return
	}
	if r.d.sendSilent != nil {
		// Fresh short ctx for the send: the turn may have eaten the
		// whole turn timeout (S3c fix round 1, P3).
		sctx, scancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer scancel()
		if serr := r.d.sendSilent(sctx, chatID, reply); serr != nil && r.d.logf != nil {
			r.d.logf("oriond: idle handoff reply to chat %d failed: %v", chatID, serr)
		}
	}
}

// daemonAutoHandoff builds the runner for the running daemon.
func daemonAutoHandoff(a *app.App, gw *messaging.TelegramGateway) *autoHandoffRunner {
	if a == nil || gw == nil {
		return nil
	}
	dataDir := ""
	if a.Config != nil {
		dataDir = a.Config.DataDir
	}
	return newAutoHandoffRunner(autoHandoffDeps{
		busy: func(chatID int64) bool { return gw.Busy(chatID) },
		inboxPending: func(chatID int64) int {
			if dataDir == "" {
				return 0
			}
			st := inbox.New(dataDir, chatID)
			if !st.Exists() {
				return 0
			}
			n, err := st.Pending()
			if err != nil {
				// Fail closed (S3c fix round 1, P3): an unreadable
				// inbox is treated as "owner messages may be queued"
				// so no auto turn races them.
				return 1
			}
			return n
		},
		collect:    a.CollectHandoffs,
		hasPending: a.HasPendingHandoffs,
		runTurn: func(ctx context.Context, chatID int64, prompt string) (string, error) {
			return a.HandleForChat(ctx, chatID, prompt)
		},
		sendSilent: func(ctx context.Context, chatID int64, text string) error {
			_, err := gw.SendMessageSilentReturningID(ctx, chatID, text)
			return err
		},
		logf: a.Logf,
	})
}
