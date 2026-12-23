package app

// M-I3: the daemon review trigger. Background review existed as an
// engine + CLI (M-D1) and a deterministic mistake ledger (M-D4);
// this file is what makes the loop actually run in the daemon:
//
//   - Session rotation: /new (App.NewSession / NewSessionForChat)
//     hands the rotated-away session to reviewRotatedSession in a
//     goroutine — the old transcript is reviewed once, async, so
//     /new never waits on a model call.
//   - Nightly: StartReviewLoop ticks hourly; at/after 03:00 local,
//     once per day, it sweeps the global + per-chat session dirs
//     for sessions that grew past their reviewed watermark
//     (bounded per sweep) and delivers any pending proposal that
//     was never delivered (created by the CLI, the ledger, or the
//     skill-lifecycle proposer while the daemon was down).
//
// Owner gate unchanged: the trigger only ever STORES pending
// proposals and delivers approve/deny cards (SetReviewNotifier).
// Nothing applies without the owner's tap (review_cards.go) or an
// explicit `orion review apply`. Everything here is a no-op unless
// background_review.enabled (default OFF; the enable decision is
// the owner's) — a disabled daemon creates no review directory,
// makes no model call, and sends no card.
//
// State (<dataDir>/review/trigger-state.json, atomic 0600):
// per-session reviewed-message watermark (a session is re-reviewed
// only after it grows — model cost is bounded by growth, not by
// rotations/nights), delivered proposal ids (a card is sent once;
// a failed send stays undelivered and the nightly sweep retries),
// and the last nightly date. A corrupt state file disables the
// trigger loudly rather than resetting watermarks (which would
// re-review and re-deliver everything).

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/irfan/orion/internal/review"
	"github.com/irfan/orion/internal/session"
)

// reviewNightlyHour is the local hour at/after which the nightly
// sweep runs (once per local day).
const reviewNightlyHour = 3

// reviewNightlyTimeout bounds one nightly sweep (sessions +
// deliveries) so a hung provider/notifier cannot wedge the loop.
const reviewNightlyTimeout = 15 * time.Minute

// Bounds per nightly sweep: model calls and card sends stay small
// even after a long daemon outage with many stale sessions.
const (
	reviewNightlyMaxSessions   = 5
	reviewNightlyMaxDeliveries = 10
	// Safety bound on send attempts per sweep (successes are
	// capped above; failures retry tomorrow).
	reviewNightlyMaxDeliveryAttempts = 50
)

// reviewTriggerState is the persisted trigger bookkeeping.
type reviewTriggerState struct {
	Reviewed     map[string]int `json:"reviewed,omitempty"` // root/session -> message count reviewed
	Delivered    []string       `json:"delivered,omitempty"`
	LastNightly  string         `json:"last_nightly,omitempty"` // local date 2006-01-02
	deliveredSet map[string]bool
}

// maxReviewTriggerStateBytes caps the trigger-state.json read
// (statecap17 r265). The reviewed-watermark map and delivered-id
// list grow by count and are never pruned, so the cap is generous
// (memory.json precedent) while still bounded.
const maxReviewTriggerStateBytes = 16 << 20

// maxReviewTranscriptBytes caps the transcript read in
// readTranscriptTurns (statecap18 r266). Transcripts are
// append-only and one line may reach 16MiB, so the cap is
// generous (4x max line) while still bounded; over-cap is
// refused into the existing error leg, never truncated.
const maxReviewTranscriptBytes = 64 << 20

// reviewLoop is the App's trigger state. Created lazily by
// ensureReviewLoop; nil when disabled or state is unreadable.
type reviewLoop struct {
	mu        sync.Mutex
	state     reviewTriggerState
	statePath string
	notify    func(ctx context.Context, p review.Proposal) error
	// claimed holds proposal ids with a card send in flight
	// (claim-before-send, M-I3 fix 1 P2-4). In-memory only: a
	// crash mid-send leaves the proposal undelivered and the
	// nightly sweep retries (at-least-once across crashes,
	// exactly-once among concurrent in-process deliverers —
	// persisting the claim would instead lose the card forever
	// if the crash landed before the send).
	claimed map[string]bool
	// nightlyRunning guards the nightly sweep against a second
	// tick while the first is still sweeping (the date is only
	// marked after the sweep completes).
	nightlyRunning bool
}

// ReviewEnabled reports whether the background-review loop is
// configured on AND wired (ledger/store opened at Build). The
// cmd entrypoints use it to decide whether to register the
// proposal-card handler and start the nightly loop.
func (a *App) ReviewEnabled() bool {
	return a != nil && a.Config != nil &&
		a.Config.BackgroundReviewSettings().Enabled &&
		a.mistakeRecorder != nil && a.mistakeRecorder.store != nil
}

// SetReviewNotifier installs the proposal-card delivery callback
// (the cmd entrypoints send the card to the owner's Telegram
// chat). It also wires the mistake ledger's onProposed hook so a
// threshold-crossing finding delivers its card immediately, not
// at the next nightly sweep. Nil clears delivery (proposals then
// wait for the sweep/CLI). Setup-time only, like the budget
// alert notifier.
func (a *App) SetReviewNotifier(fn func(ctx context.Context, p review.Proposal) error) {
	if a == nil {
		return
	}
	loop := a.ensureReviewLoop()
	if loop == nil {
		return
	}
	loop.mu.Lock()
	loop.notify = fn
	loop.mu.Unlock()
	if a.mistakeRecorder != nil {
		a.mistakeRecorder.setOnProposed(func(p review.Proposal) {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			a.deliverProposal(ctx, p)
		})
	}
}

// ensureReviewLoop returns the trigger loop, creating it (and
// loading its state) on first use. Nil when disabled or the state
// file is corrupt (logged once, left untouched).
func (a *App) ensureReviewLoop() *reviewLoop {
	if !a.ReviewEnabled() {
		return nil
	}
	a.reviewMu.Lock()
	defer a.reviewMu.Unlock()
	if a.reviewLoop != nil {
		return a.reviewLoop
	}
	if a.reviewLoopBroken {
		return nil
	}
	path := filepath.Join(a.Config.DataDir, "review", "trigger-state.json")
	// reviewloop1284: refuse a symlinked/non-directory review
	// dir before the state read follows it outside the data dir
	// (reviewsave1283 covers NewStore at startup; this covers a
	// post-open swap). An absent dir stays fresh state below.
	if err := checkReviewTriggerDir(filepath.Dir(path), false); err != nil {
		a.logReview("review trigger disabled: %v", err)
		a.reviewLoopBroken = true
		return nil
	}
	loop := &reviewLoop{statePath: path, claimed: map[string]bool{}}
	loop.state.Reviewed = map[string]int{}
	loop.state.deliveredSet = map[string]bool{}
	data, err := readAppStateFileBounded(path, maxReviewTriggerStateBytes)
	switch {
	case errors.Is(err, os.ErrNotExist):
		// Fresh state.
	case err != nil:
		a.logReview("review trigger disabled: read %s: %v", path, err)
		a.reviewLoopBroken = true
		return nil
	default:
		// Empty / whitespace / "null" is corrupt, not fresh
		// (M-I3 fix 1 P3): treating it as fresh would silently
		// reset watermarks and re-review/re-deliver everything.
		if trimmed := strings.TrimSpace(string(data)); trimmed == "" || trimmed == "null" {
			a.logReview("review trigger disabled: state %s is corrupt (empty/null, left untouched)", path)
			a.reviewLoopBroken = true
			return nil
		}
		if err := json.Unmarshal(data, &loop.state); err != nil {
			a.logReview("review trigger disabled: state %s is corrupt (left untouched): %v", path, err)
			a.reviewLoopBroken = true
			return nil
		}
		if loop.state.Reviewed == nil {
			loop.state.Reviewed = map[string]int{}
		}
		loop.state.deliveredSet = map[string]bool{}
		for _, id := range loop.state.Delivered {
			loop.state.deliveredSet[id] = true
		}
	}
	a.reviewLoop = loop
	return loop
}

// auditReview appends one line to the review audit log
// (card deliveries, refused taps — M-I3 fix 1 P3). Best-effort:
// a failed append is logged, never blocks the card path. Detail
// must never carry proposal content, only ids/senders.
func (a *App) auditReview(e review.LogEntry) {
	if a == nil || a.mistakeRecorder == nil || a.mistakeRecorder.store == nil {
		return
	}
	if err := a.mistakeRecorder.store.AppendLog(e); err != nil {
		a.logReview("review: audit %s: %v", e.Event, err)
	}
}

func (a *App) logReview(format string, args ...any) {
	if a != nil && a.Logger != nil {
		a.Logger.Printf(format, args...)
	}
}

// checkReviewTriggerDir refuses a symlinked/non-directory
// <dataDir>/review dir (reviewloop1284): CreateTemp+Rename and
// the bounded state read both followed a planted or
// post-open-swapped symlink, landing trigger-state.json in the
// resolved target outside the intended dir (same class as
// sidesave1268..reviewsave1283). An absent dir is not an error
// unless mustExist. A symlinked ancestor above the review dir,
// including dataDir itself, is still allowed. Behaviour change:
// a legitimately symlinked review dir now disables the trigger
// (read, fail-closed) / refuses the save (logged, fail-open per
// existing callers) instead of writing through the link; point
// dataDir at the real dir.
func checkReviewTriggerDir(dir string, mustExist bool) error {
	info, err := os.Lstat(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) && !mustExist {
			return nil
		}
		return fmt.Errorf("review: stat trigger dir %q: %w", dir, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("review: trigger dir %q is not a directory (symlink refused)", dir)
	}
	return nil
}

// saveStateLocked persists the trigger state atomically at 0600.
// Caller holds loop.mu.
func (l *reviewLoop) saveStateLocked() error {
	l.state.Delivered = l.state.Delivered[:0]
	for id := range l.state.deliveredSet {
		l.state.Delivered = append(l.state.Delivered, id)
	}
	sort.Strings(l.state.Delivered)
	data, err := json.MarshalIndent(l.state, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	dir := filepath.Dir(l.statePath)
	if err := checkReviewTriggerDir(dir, true); err != nil {
		return err
	}
	// reviewloop1284: write through os.OpenRoot so a dir swapped
	// for a symlink after the Lstat check cannot make the
	// temp+rename land outside the intended dir. Rename replaces
	// a symlinked target file itself, never follows it.
	root, err := os.OpenRoot(dir)
	if err != nil {
		return fmt.Errorf("review: open trigger dir %q: %w", dir, err)
	}
	defer root.Close()
	var tmp *os.File
	var tmpName string
	for i := 0; i < 8; i++ {
		var suffix [8]byte
		if _, err := rand.Read(suffix[:]); err != nil {
			return fmt.Errorf("review: temp file suffix: %w", err)
		}
		tmpName = ".trigger-state-" + hex.EncodeToString(suffix[:]) + ".json"
		tmp, err = root.OpenFile(tmpName, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err == nil {
			break
		}
		if !errors.Is(err, os.ErrExist) {
			return err
		}
	}
	if tmp == nil {
		return fmt.Errorf("review: create temp file in %q: %w", dir, err)
	}
	defer root.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return root.Rename(tmpName, filepath.Base(l.statePath))
}

// reviewEngine builds the engine for one trigger run / card
// decision: live provider (provider switches are honoured), the
// M-H5 side tier when configured for the review task, and the
// SAME proposal store the mistake ledger writes to.
func (a *App) reviewEngine() *review.Engine {
	s := a.Config.BackgroundReviewSettings()
	eng := &review.Engine{
		Settings:  review.Settings{Enabled: s.Enabled, TokenBudget: s.TokenBudget, MinTurns: s.MinTurns},
		Provider:  a.provider(),
		Store:     a.mistakeRecorder.store,
		Typed:     a.typedStore,
		SkillsDir: filepath.Join(a.Config.DataDir, "skills"),
	}
	if side, settings, err := BuildSideCallProvider(a.Config); err == nil && side != nil {
		for _, task := range settings.Tasks {
			if task == "review" {
				eng.SideProvider = side
				eng.SideEscalate = settings.Escalate
			}
		}
	} else if err != nil {
		a.logReview("review: side_calls unavailable (%v); reviewing on the main provider", err)
	}
	return eng
}

// onSessionRotated is the rotation hook: fire-and-forget async
// review of the session that just rotated away. No-op disabled.
func (a *App) onSessionRotated(root, oldID string) {
	if !a.ReviewEnabled() || root == "" || oldID == "" {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
		defer cancel()
		a.reviewRotatedSession(ctx, root, oldID)
	}()
}

// reviewRotatedSession reviews one rotated-away session (the
// synchronous core of onSessionRotated; tests call it directly).
func (a *App) reviewRotatedSession(ctx context.Context, root, id string) {
	loop := a.ensureReviewLoop()
	if loop == nil {
		return
	}
	a.reviewSessionFile(ctx, loop, root, id)
}

// reviewSessionFile reviews the transcript at root/id if it grew
// past its watermark, then delivers any new proposals. A run
// error leaves the watermark untouched so the nightly sweep
// retries; every other outcome (proposals/none/skipped) advances
// it — the session content that produced it will not change
// unless the session grows, which re-arms the trigger.
func (a *App) reviewSessionFile(ctx context.Context, loop *reviewLoop, root, id string) {
	if !session.ValidateID(id) {
		return
	}
	turns, err := readTranscriptTurns(root, id)
	if err != nil {
		a.logReview("review: read session %s under %s: %v", id, root, err)
		return
	}
	key := a.reviewStateKey(root, id)
	loop.mu.Lock()
	watermark := loop.state.Reviewed[key]
	loop.mu.Unlock()
	if len(turns) <= watermark {
		return
	}
	res, err := a.reviewEngine().Run(ctx, review.Session{ID: id, Turns: turns})
	if err != nil {
		a.logReview("review: session %s: %v (watermark kept; nightly sweep will retry)", id, err)
		return
	}
	if res.Outcome == review.OutcomeSkippedBusy {
		// Another run holds the run lock; it may be reviewing a
		// different session, so this one stays unreviewed.
		a.logReview("review: session %s skipped (another review run in progress; watermark kept)", id)
		return
	}
	loop.mu.Lock()
	loop.state.Reviewed[key] = len(turns)
	if err := loop.saveStateLocked(); err != nil {
		a.logReview("review: save trigger state: %v", err)
	}
	loop.mu.Unlock()
	if len(res.Proposals) > 0 {
		a.logReview("review: session %s produced %d proposal(s); delivering approve/deny cards", id, len(res.Proposals))
		for _, p := range res.Proposals {
			a.deliverProposal(ctx, p)
		}
	}
}

// reviewStateKey keys the watermark by data-dir-relative root so
// the same session id in two chats never collides.
func (a *App) reviewStateKey(root, id string) string {
	rel, err := filepath.Rel(a.Config.DataDir, root)
	if err != nil || strings.HasPrefix(rel, "..") {
		rel = root
	}
	return filepath.ToSlash(rel) + "/" + id
}

// readTranscriptTurns reads one transcript file directly (no
// flock: the rotated-away session is closed, and a live session
// read by the nightly sweep is append-only JSONL — a torn final
// line is skipped, exactly as session.List tolerates).
func readTranscriptTurns(root, id string) ([]review.Turn, error) {
	data, err := readAppStateFileBounded(filepath.Join(session.SessionsDir(root), id+".jsonl"), maxReviewTranscriptBytes)
	if err != nil {
		return nil, err
	}
	var turns []review.Turn
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var rec session.Record
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			continue
		}
		if rec.Kind == session.KindMessage && rec.Message != nil {
			turns = append(turns, review.Turn{
				Ref: rec.Seq, Role: rec.Message.Role, Content: rec.Message.Content,
			})
		}
	}
	return turns, nil
}

// deliverProposal sends one proposal card through the notifier,
// exactly once among concurrent deliverers: the id is CLAIMED
// under loop.mu before sending (M-I3 fix 1, P2-4 — previously
// the delivered check and the send were separate, so ledger +
// nightly + rotation could each send the same card). A failed
// send releases the claim (the nightly sweep retries); success
// marks delivered, persists, and audit-logs the delivery.
// Returns true only when this call delivered the card.
func (a *App) deliverProposal(ctx context.Context, p review.Proposal) bool {
	loop := a.ensureReviewLoop()
	if loop == nil || p.Status != review.StatusPending {
		return false
	}
	// Stale-snapshot guard (M-I3 fix 2, P2): callers pass the
	// proposal as stored/created, but the owner may have decided
	// it since (CLI, or a card from an earlier delivery). Re-read
	// the status from the store before claiming — a decided
	// proposal sends no card — and deliver the fresh record, not
	// the snapshot. An unreadable store also sends nothing: the
	// nightly sweep retries once it can be read.
	fresh, err := a.mistakeRecorder.store.Get(p.ID)
	if err != nil || fresh.Status != review.StatusPending {
		if err != nil {
			a.logReview("review: deliver proposal %s: re-read before claiming failed: %v (no card sent)", p.ID, err)
		}
		return false
	}
	p = fresh
	loop.mu.Lock()
	if loop.state.deliveredSet[p.ID] || loop.claimed[p.ID] {
		loop.mu.Unlock()
		return false
	}
	notify := loop.notify
	if notify == nil {
		loop.mu.Unlock()
		return false
	}
	loop.claimed[p.ID] = true
	loop.mu.Unlock()
	if err := notify(ctx, p); err != nil {
		loop.mu.Lock()
		delete(loop.claimed, p.ID)
		loop.mu.Unlock()
		a.logReview("review: deliver proposal %s card: %v (claim released; will retry on the nightly sweep)", p.ID, err)
		return false
	}
	loop.mu.Lock()
	delete(loop.claimed, p.ID)
	loop.state.deliveredSet[p.ID] = true
	if err := loop.saveStateLocked(); err != nil {
		a.logReview("review: save trigger state: %v", err)
	}
	loop.mu.Unlock()
	a.auditReview(review.LogEntry{Event: "card-delivered", ProposalID: p.ID})
	return true
}

// deliverPendingProposals sweeps pending-but-undelivered
// proposals — CLI/lifecycle/ledger proposals created while no
// notifier was attached. The cap counts only SUCCESSFUL sends
// (M-I3 fix 1 P3): failures do not eat the delivery budget.
// Attempts are separately bounded so a dead notifier cannot make
// the sweep hammer every pending proposal.
func (a *App) deliverPendingProposals(ctx context.Context) {
	loop := a.ensureReviewLoop()
	if loop == nil {
		return
	}
	pending, err := a.mistakeRecorder.store.List(review.StatusPending)
	if err != nil {
		a.logReview("review: list pending proposals: %v", err)
		return
	}
	sent, attempts := 0, 0
	for _, p := range pending {
		if sent >= reviewNightlyMaxDeliveries || attempts >= reviewNightlyMaxDeliveryAttempts {
			break
		}
		loop.mu.Lock()
		already := loop.state.deliveredSet[p.ID] || loop.claimed[p.ID]
		loop.mu.Unlock()
		if already {
			continue
		}
		attempts++
		if a.deliverProposal(ctx, p) {
			sent++
		}
	}
}

// StartReviewLoop starts the nightly sweep goroutine and one
// immediate delivery sweep (pending cards from while the daemon
// was down). Returns false — and starts nothing — when disabled.
// The goroutine ends with ctx (daemon shutdown).
func (a *App) StartReviewLoop(ctx context.Context) bool {
	loop := a.ensureReviewLoop()
	if loop == nil {
		return false
	}
	a.logReview("review: background review trigger on (session rotation + nightly %02d:00 local; proposals are owner-gated cards, nothing applies without a tap)", reviewNightlyHour)
	go func() {
		a.deliverPendingProposals(ctx)
		ticker := time.NewTicker(time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-ticker.C:
				a.reviewNightlyTick(ctx, now)
			}
		}
	}()
	return true
}

// reviewNightlyTick is one hourly check: at/after the nightly
// hour, once per local day, sweep sessions + deliveries. The
// date is marked only AFTER the sweep completes (M-I3 fix 1
// P3): marking first meant a crash/timeout mid-sweep silently
// skipped the whole night. A running guard stops a second tick
// double-sweeping while the first is in flight, the sweep runs
// under a bounded timeout, and candidates go oldest-first so a
// steady stream of new sessions cannot starve old ones past the
// per-sweep cap forever.
func (a *App) reviewNightlyTick(ctx context.Context, now time.Time) {
	loop := a.ensureReviewLoop()
	if loop == nil || now.Hour() < reviewNightlyHour {
		return
	}
	today := now.Format("2006-01-02")
	loop.mu.Lock()
	if loop.state.LastNightly == today || loop.nightlyRunning {
		loop.mu.Unlock()
		return
	}
	loop.nightlyRunning = true
	loop.mu.Unlock()
	defer func() {
		loop.mu.Lock()
		loop.nightlyRunning = false
		loop.mu.Unlock()
	}()

	ctx, cancel := context.WithTimeout(ctx, reviewNightlyTimeout)
	defer cancel()

	type candidate struct {
		root, id string
		updated  time.Time
	}
	var candidates []candidate
	for _, root := range a.reviewSessionRoots() {
		infos, err := session.List(root)
		if err != nil {
			a.logReview("review: nightly list sessions under %s: %v", root, err)
			continue
		}
		for _, info := range infos {
			loop.mu.Lock()
			watermark := loop.state.Reviewed[a.reviewStateKey(root, info.ID)]
			loop.mu.Unlock()
			if info.Messages > watermark {
				candidates = append(candidates, candidate{root, info.ID, info.UpdatedAt})
			}
		}
	}
	sort.Slice(candidates, func(i, j int) bool {
		return candidates[i].updated.Before(candidates[j].updated)
	})
	if len(candidates) > reviewNightlyMaxSessions {
		a.logReview("review: nightly sweep reviewing %d of %d grown session(s), oldest first; the rest wait for tomorrow", reviewNightlyMaxSessions, len(candidates))
		candidates = candidates[:reviewNightlyMaxSessions]
	}
	for _, c := range candidates {
		if ctx.Err() != nil {
			a.logReview("review: nightly sweep timed out; date not marked, will retry")
			return
		}
		sctx, scancel := context.WithTimeout(ctx, 120*time.Second)
		a.reviewSessionFile(sctx, loop, c.root, c.id)
		scancel()
	}
	a.deliverPendingProposals(ctx)
	if ctx.Err() != nil {
		a.logReview("review: nightly sweep timed out; date not marked, will retry")
		return
	}
	loop.mu.Lock()
	loop.state.LastNightly = today
	if err := loop.saveStateLocked(); err != nil {
		a.logReview("review: save trigger state: %v", err)
	}
	loop.mu.Unlock()
}

// refuseSymlinkReviewChatsDir refuses a symlinked/non-directory
// <dataDir>/chats final component (reviewroots1321): plain
// os.ReadDir followed a planted chats symlink and adopted every
// outside subdir as a nightly-review session root, so outside
// transcripts were read and sent to the review provider. Only
// the final component is Lstat'ed (Clean first, so a
// trailing-slash/dot spelling cannot make Lstat follow the
// link), so a symlinked dataDir ancestor stays allowed; an
// absent chats dir is not an error (global-root-only sweep, as
// before). Behaviour change: a legitimately symlinked chats
// dir is now refused at the sweep (logged, global root still
// swept); point dataDir at the real dir.
func refuseSymlinkReviewChatsDir(dataDir string) error {
	chatsDir := filepath.Join(dataDir, "chats")
	info, err := os.Lstat(filepath.Clean(chatsDir))
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("review: stat chats dir %q: %w", chatsDir, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("review: chats dir %q is not a directory (symlink refused)", chatsDir)
	}
	return nil
}

// reviewSessionRoots is every root holding session transcripts:
// the data dir (CLI/global) plus each chat dir.
func (a *App) reviewSessionRoots() []string {
	roots := []string{a.Config.DataDir}
	if err := refuseSymlinkReviewChatsDir(a.Config.DataDir); err != nil {
		a.logReview("review: nightly sweep skipping per-chat roots: %v", err)
		return roots
	}
	// Enumerate through an os.OpenRoot anchored at dataDir so a
	// chats dir swapped for a symlink after the Lstat check
	// cannot make the listing escape either.
	root, err := os.OpenRoot(a.Config.DataDir)
	if err != nil {
		return roots
	}
	defer root.Close()
	chats, err := root.Open("chats")
	if err != nil {
		return roots
	}
	defer chats.Close()
	entries, err := chats.ReadDir(-1)
	if err != nil {
		return roots
	}
	for _, e := range entries {
		if e.IsDir() {
			roots = append(roots, filepath.Join(a.Config.DataDir, "chats", e.Name()))
		}
	}
	return roots
}

// ReviewProposalByID loads one proposal for card rendering /
// decisions (cmd wiring + handler share it).
func (a *App) ReviewProposalByID(id string) (review.Proposal, error) {
	if !a.ReviewEnabled() {
		return review.Proposal{}, fmt.Errorf("app: background review is not enabled")
	}
	return a.mistakeRecorder.store.Get(id)
}
