// Package budget enforces a per-chat daily token budget (P2-O9).
//
// One Telegram chat must not be able to spend the daemon's whole
// allowance: each chat gets its own token budget per budget day
// (the calendar day in the injected location, UTC by default), and
// turns are refused once the chat is over it. The budget is
// standalone — it keeps no provider, session or config state and
// imports nothing from Orion — so it can be constructed from the
// config value (config.PerChatDailyTokenBudget) and consulted at the
// turn boundary by the daemon (see the call-site snippet in the rc8
// report; the coordinator wires it into runTurn).
//
// Semantics: Check is a pre-flight test — "would recording
// tokens more for this chat today exceed the budget?" — and Record
// is the enforcing commit. With a file set, Check re-reads the
// latest state under the same flock Record writes under (F28), so
// a second instance's spend is never invisible to a stale
// snapshot; Reserve goes further and persists a hold on the
// projected tokens under that flock (read latest, check, reserve
// atomically), so concurrent instances racing for the last
// allocation cannot both be approved. The hold counts against
// Check/Reserve until ReleaseReservation reconciles it — after
// the result is recorded, on cancel, or by TTL expiry after a
// crash/restart (a persisted hold is never silently lost, and
// never blocks forever). Record ALWAYS accounts the tokens
// (accounting must reflect reality, including a turn that pushed a
// chat over the budget) and returns a *BudgetExceededError when the
// new total is over the limit, so the caller can refuse the NEXT
// turn. A limit <= 0 means unlimited: Check always passes and
// Record never errors.
//
// The day is the calendar date in the budget location (UTC unless
// SetLocation injects another zone, F-08); usage resets at midnight
// in that location.
//
// Usage is persisted when a file is set with SetFile (F-A5-P2-19):
// every record rebases its delta onto fresh disk state under the
// shared filelock flock (budget.json.lock, locks contract r58 S2),
// so daemon + CLI records sum instead of last-rename-wins, and a
// new Budget on the same file reloads today's totals. Without a
// file the budget stays in-memory only. A stale file (a previous
// budget day) loads as empty; a future-dated file is adopted, never
// discarded (clock skew must not erase spend). A record whose
// persist fails pre-rename stays pending (day-stamped) and Save /
// the next op retries only the pending deltas; a post-rename
// dir-fsync failure is landed: nil + warning log, never re-applied.
//
// RecordUsage additionally keeps the prompt/completion/subagent
// split for the day, so the USD estimate (internal/cost) can price
// the day's spend: prompt at the input rate, completion and
// subagent tokens at the output rate. RecordUsageForModel keeps the
// same split per (provider, model) (F-A5-P2-18), so /usage prices
// each model's tokens at that model's own rate instead of repricing
// the whole day at the chat's current model. The split is
// accounting only; the budget meter is always the total, and Record
// (total only) stays the simple path for callers without a split.
//
// The usage alert threshold (F-A18-11) reads the same meter with a
// different consequence: CheckAlert reports when a chat's usage
// today reaches a configured absolute token count, once per chat
// per day, and MarkAlerted records the delivery — persisted with
// the usage, so a restart never re-alerts for the same day. The
// alert fires whether the budget limit is finite or unlimited; it
// never refuses a turn, it only notifies the owner (the App layer
// owns the Telegram send — the Budget type has no sender).
package budget

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/irfan/orion/internal/filelock"
	"github.com/irfan/orion/internal/model"
)

// ErrBudgetExceeded is the sentinel for a breached per-chat daily
// budget; errors.Is(err, ErrBudgetExceeded) matches it.
var ErrBudgetExceeded = errors.New("budget: per-chat daily token budget exceeded")

// BudgetExceededError describes a breach: which chat, how much it
// had already used today, how much was requested/recorded, and the
// limit. It unwraps to ErrBudgetExceeded.
type BudgetExceededError struct {
	ChatID    int64
	Used      int // tokens already consumed today (before this request)
	Requested int // tokens the request would add (Check) or added (Record)
	Limit     int
	// Zone is the budget location name the day resets in ("UTC"
	// or "" keeps the legacy wording).
	Zone string
}

func (e *BudgetExceededError) Error() string {
	reset := "resets at UTC midnight"
	if e.Zone != "" && e.Zone != "UTC" {
		reset = "resets at midnight " + e.Zone
	}
	return fmt.Sprintf("budget: chat %d exceeded its daily token budget: %d used + %d requested > %d limit (%s)", e.ChatID, e.Used, e.Requested, e.Limit, reset)
}

// Unwrap lets errors.Is(err, ErrBudgetExceeded) match.
func (e *BudgetExceededError) Unwrap() error { return ErrBudgetExceeded }

// modelDay is one (provider, model) slice of a chatDay: the same
// split as chatDay, so /usage can price each model's tokens at that
// model's own rate (F-A5-P2-18). The "" provider / "" model bucket
// holds records made without a model (RecordUsage); it is priced at
// the chat's current model by the caller.
type modelDay struct {
	used       int
	prompt     int
	completion int
	subagent   int
	// cacheHit is the prompt tokens the provider reported serving
	// from its prompt cache today (sum of Usage.CacheHit() over
	// records that reported a split). It is inside prompt, never
	// additional — it exists so the USD estimate can price those
	// tokens at the cache-hit rate instead of the cache-miss rate.
	cacheHit int
}

// modelKey identifies one (provider, model) bucket. Provider and
// Model are normalised (lowercase, trimmed) at record time, so
// "DeepSeek" and "deepseek" never split a bucket.
type modelKey struct {
	Provider string
	Model    string
}

// normalizeModelKey lowercases and trims a (provider, model) pair.
func normalizeModelKey(provider, modelName string) modelKey {
	return modelKey{
		Provider: strings.ToLower(strings.TrimSpace(provider)),
		Model:    strings.ToLower(strings.TrimSpace(modelName)),
	}
}

// chatDay is one chat's usage for one budget day. prompt/completion
// are the provider-reported split for the day's turns; subagent is
// the subagent tokens consumed by those turns (already included in
// used — the agent adds them to the turn's TotalTokens — and kept
// separately only so the USD estimate can price them at the output
// rate, since their own split is unknown). used is the budget
// meter: the sum of TotalTokens as reported, subagent included.
// cacheHit is the day's prompt tokens reported served from cache
// (inside prompt, never additional); byModel always sums to it.
// byModel is the same split per (provider, model); it always sums
// to the day totals.
type chatDay struct {
	day        string // "2006-01-02" in the budget location
	used       int
	prompt     int
	completion int
	subagent   int
	cacheHit   int
	byModel    map[modelKey]*modelDay
	// alerted records that the owner has already been alerted
	// about this chat's usage today (F-A18-11): the alert fires
	// once per chat per day, never once per turn after the
	// threshold is crossed. It resets with the day (see
	// entryLocked) and is persisted with the usage, so a daemon
	// restart does not re-alert for a day that already alerted.
	alerted bool
}

// DayUsage is one chat's token usage for today, with the split the
// USD estimate needs. Total is the budget meter (used); Prompt +
// Completion + Subagent need not sum to Total: a provider that
// reports no split leaves Prompt/Completion at 0 while Total still
// counts, and subagent tokens are already inside Total. CacheHit is
// the prompt tokens reported served from the provider's prompt
// cache (inside Prompt, never additional); 0 when no turn today
// reported a cache split.
type DayUsage struct {
	Prompt     int
	Completion int
	Subagent   int
	Total      int
	CacheHit   int
}

// Budget is a per-chat daily token budget. The zero value is not
// usable (use New); it is safe for concurrent use.
type Budget struct {
	mu    sync.Mutex
	limit int
	// alertThreshold is the per-chat daily usage threshold
	// (F-A18-11) in tokens: when a chat's recorded usage for
	// today reaches it, CheckAlert reports a crossing (once per
	// chat per day — see chatDay.alerted). 0 or negative means
	// disabled. It is an absolute count, independent of limit:
	// it fires with an unlimited budget (limit <= 0) exactly as
	// with a finite one, and may be above a finite limit.
	alertThreshold int
	// loc is the budget-day location (F-08): the calendar day
	// usage is counted against. Nil means UTC (the legacy day).
	loc   *time.Location
	now   func() time.Time
	usage map[int64]*chatDay
	// file is the persistence path set with SetFile ("" means
	// in-memory only); loadedChats counts the chats restored by
	// the last SetFile load, so the caller can log the reload.
	file        string
	loadedChats int
	// adoptedDay is a future file day adopted at load/flush
	// (S2): entries live on max(today, adoptedDay) until the
	// clock reaches it. "" means no adoption.
	adoptedDay string
	// pending holds day-stamped deltas/alerts whose persist
	// failed pre-rename; Save/next op retries only these.
	pending []pendingBudgetOp
	// reservations holds live F28 holds by ID. With a file set
	// the disk copy is the truth (Reserve persists before it
	// returns); every flock read adopts it, pruning expired or
	// past-day holds.
	reservations map[string]reservation
}

// reservationTTL bounds an F28 hold: long enough for the longest
// turn (config timeout caps at 3600s), short enough that a
// crashed owner's unreconciled hold frees the chat the same day.
const reservationTTL = 2 * time.Hour

// reservation is one persisted pending-usage hold (F28).
type reservation struct {
	id        string
	chatID    int64
	tokens    int
	day       string
	expiresAt time.Time
}

// Reservation is a live budget hold returned by Reserve. Release
// it with ReleaseReservation once the actual spend is recorded
// (result) or the work is abandoned (cancel).
type Reservation struct {
	ID        string
	ChatID    int64
	Tokens    int
	ExpiresAt time.Time
}

// pendingBudgetOp is one Record/MarkAlerted delta, rebased onto
// fresh disk state at flush. day is the stamp: the entry day at
// op time. A stamp before today at retry is expired (dropped,
// logged, never counted into the new day).
type pendingBudgetOp struct {
	chatID int64
	day    string
	delta  modelDay
	key    modelKey
	alert  bool
}

// New returns a Budget with the given per-chat daily token limit. A
// limit <= 0 means unlimited.
func New(limit int) *Budget {
	return NewWithClock(limit, time.Now)
}

// NewWithClock is New with an injectable clock (for tests that need
// to cross midnight without waiting for it). A nil clock means
// time.Now.
func NewWithClock(limit int, now func() time.Time) *Budget {
	if now == nil {
		now = time.Now
	}
	return &Budget{limit: limit, now: now, usage: map[int64]*chatDay{}, reservations: map[string]reservation{}}
}

// Limit returns the configured per-chat daily token limit (<= 0
// means unlimited).
func (b *Budget) Limit() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.limit
}

// SetLimit changes the per-chat daily token limit. A limit <= 0
// means unlimited. Usage already recorded is kept: lowering the
// limit below current usage makes the next Check fail until the day
// rolls over, it does not erase the usage.
func (b *Budget) SetLimit(limit int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.limit = limit
}

// SetLocation sets the budget-day location (F-08): the calendar
// day usage is counted against and resets at midnight in. A nil
// location means UTC (the legacy day). Wiring sets it after New
// and before SetFile, so a persisted day is compared in the new
// zone (switch-day rule: equal carries over, different loads
// empty). The zone is injected as a *time.Location; this package
// never reads config.
func (b *Budget) SetLocation(loc *time.Location) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.loc = loc
}

// Location returns the budget-day location. A nil receiver or an
// unset location means UTC. Every owner-visible budget-day
// surface reads the zone through here, never by re-parsing config
// or hardcoding a zone.
func (b *Budget) Location() *time.Location {
	if b == nil {
		return time.UTC
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.locationLocked()
}

// locationLocked returns the effective location; caller holds mu.
func (b *Budget) locationLocked() *time.Location {
	if b.loc == nil {
		return time.UTC
	}
	return b.loc
}

// SetAlertThreshold changes the per-chat daily usage alert
// threshold (F-A18-11) in tokens. A threshold <= 0 disables the
// alert. The threshold is an absolute token count, independent of
// the budget limit: it fires with an unlimited budget exactly as
// with a finite one. Changing the threshold never clears an
// "alerted today" flag — a chat already alerted today is not
// re-alerted even if the threshold is lowered below its usage.
func (b *Budget) SetAlertThreshold(threshold int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.alertThreshold = threshold
}

// AlertThreshold returns the configured per-chat daily usage alert
// threshold in tokens (<= 0 means the alert is disabled).
func (b *Budget) AlertThreshold() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.alertThreshold
}

// CheckAlert reports whether chatID's usage today has reached the
// alert threshold and the owner has not been alerted about this
// chat today yet. It returns the chat's usage today, the threshold
// it was evaluated against, and whether the alert should fire. It
// is a pure check: it never marks the chat alerted — the caller
// marks it with MarkAlerted only after the alert was actually
// delivered, so a failed delivery is retried on the next record
// instead of silently lost for the day. With the alert disabled
// (threshold <= 0) it never fires, whatever the usage is; a chat
// already alerted today never fires again until the budget day rolls
// over; usage below the threshold never fires. The threshold is
// an absolute count, so the budget limit (finite or unlimited)
// plays no part in the decision.
func (b *Budget) CheckAlert(chatID int64) (used, threshold int, crossed bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	threshold = b.alertThreshold
	e := b.entryLocked(chatID)
	if threshold <= 0 {
		return e.used, threshold, false
	}
	if e.alerted {
		return e.used, threshold, false
	}
	if e.used < threshold {
		return e.used, threshold, false
	}
	return e.used, threshold, true
}

// MarkAlerted records that the owner has been alerted about
// chatID's usage today, so CheckAlert stays silent for this chat
// until the budget day rolls over. The flag is persisted with the
// usage (when a file is set), so a daemon restart does not
// re-alert for a day that already alerted. A save failure is
// returned — the in-memory flag is already set, so the alert
// still fires at most once for this process's lifetime; the
// caller logs the error.
func (b *Budget) MarkAlerted(chatID int64) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	e := b.entryLocked(chatID)
	e.alerted = true
	if b.file == "" {
		return nil
	}
	// Own rebase op (S2): never writes counters from snapshot, so
	// a stale MarkAlerted cannot erase a concurrent Record. A
	// not-landed error returns with the flag set in-memory and
	// the op pending; landed returns nil (see flushLocked).
	ops := append(append([]pendingBudgetOp{}, b.pending...),
		pendingBudgetOp{chatID: chatID, day: e.day, alert: true})
	return b.flushLocked(ops)
}

// today returns the current calendar date in the budget location
// as "2006-01-02".
func (b *Budget) today() string {
	return b.now().In(b.locationLocked()).Format("2006-01-02")
}

// effectiveDayLocked is the day entries live on: today, or the
// adopted future day while the clock is behind it (S2).
func (b *Budget) effectiveDayLocked() string {
	today := b.today()
	if b.adoptedDay > today {
		return b.adoptedDay
	}
	return today
}

// entryLocked returns the chat's entry for the effective day,
// resetting it only when the stored day is in the past. A future
// entry (adopted day) is returned as-is, counters/alerted intact;
// no reader resets, re-dates or discards it. Caller holds b.mu.
func (b *Budget) entryLocked(chatID int64) *chatDay {
	today := b.today()
	eff := b.effectiveDayLocked()
	e, ok := b.usage[chatID]
	if !ok {
		e = &chatDay{day: eff, byModel: map[modelKey]*modelDay{}}
		b.usage[chatID] = e
		return e
	}
	switch {
	case e.day < today:
		e.day = eff
		e.used = 0
		e.prompt = 0
		e.completion = 0
		e.subagent = 0
		e.cacheHit = 0
		e.byModel = map[modelKey]*modelDay{}
		// The alert flag resets with the day: a chat alerted
		// yesterday may alert again today (F-A18-11).
		e.alerted = false
	case e.day < eff:
		// Recorded today before a future day was adopted:
		// the counters belong to the adopted period.
		e.day = eff
	case e.day > eff:
		b.adoptedDay = e.day
	}
	if e.byModel == nil {
		e.byModel = map[modelKey]*modelDay{}
	}
	return e
}

// Check reports whether recording tokens more for chatID today would
// exceed the budget, counting recorded usage plus live F28
// reservations. It does not record anything. With a file set it
// first re-reads the latest state under flock (F28), so another
// instance's spend or hold is seen, never a stale snapshot; a
// refresh failure refuses (fail closed — the cap cannot be
// verified). A negative tokens value is a caller error. With an
// unlimited budget (limit <= 0) Check always passes and does no IO.
func (b *Budget) Check(chatID int64, tokens int) error {
	return b.CheckExcluding(chatID, tokens, "")
}

// CheckExcluding is Check ignoring one reservation (the caller's
// own hold): the mid-turn abort check compares cumulative actual
// usage against the limit, and counting the turn's own projected
// hold as well would double-count the same spend. Other
// instances' holds still count.
func (b *Budget) CheckExcluding(chatID int64, tokens int, excludeReservationID string) error {
	if tokens < 0 {
		return fmt.Errorf("budget: tokens must not be negative, got %d", tokens)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.limit <= 0 {
		return nil
	}
	if err := b.refreshLocked(); err != nil {
		return err
	}
	e := b.entryLocked(chatID)
	used := e.used + b.reservedLocked(chatID, excludeReservationID)
	if used+tokens > b.limit {
		return &BudgetExceededError{ChatID: chatID, Used: used, Requested: tokens, Limit: b.limit, Zone: b.locationLocked().String()}
	}
	return nil
}

// reservedLocked sums live holds for chatID, ignoring excludeID.
// Expired/past-day holds never count (pruned on adoption; the
// day/expiry re-check here covers a hold ageing in memory).
// Caller holds b.mu.
func (b *Budget) reservedLocked(chatID int64, excludeID string) int {
	today := b.today()
	now := b.now()
	total := 0
	for id, r := range b.reservations {
		if id == excludeID || r.chatID != chatID {
			continue
		}
		if r.day < today || !r.expiresAt.After(now) {
			continue
		}
		total += r.tokens
	}
	return total
}

// Reserve atomically checks and holds tokens for chatID (F28):
// under the same flock Record writes under, it re-reads the
// latest state, validates recorded + reserved + tokens against
// the limit, and persists the hold before returning — so two
// instances racing for the last allocation cannot both be
// approved, and a crash leaves a hold that reconciles by TTL
// expiry instead of vanishing. With an unlimited budget it is a
// no-op hold (empty ID, no IO). Without a file the hold is
// in-memory only (single-process). A persist failure refuses:
// no hold, no spend. Release with ReleaseReservation after
// recording the result, or on cancel.
func (b *Budget) Reserve(chatID int64, tokens int) (Reservation, error) {
	if tokens < 0 {
		return Reservation{}, fmt.Errorf("budget: tokens must not be negative, got %d", tokens)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.limit <= 0 {
		return Reservation{ChatID: chatID, Tokens: tokens}, nil
	}
	id, err := newReservationID()
	if err != nil {
		return Reservation{}, err
	}
	hold := reservation{id: id, chatID: chatID, tokens: tokens, day: b.effectiveDayLocked(), expiresAt: b.now().Add(reservationTTL)}
	if b.file == "" {
		if err := b.checkHoldLocked(hold); err != nil {
			return Reservation{}, err
		}
		b.reservations[id] = hold
		return Reservation{ID: id, ChatID: chatID, Tokens: tokens, ExpiresAt: hold.expiresAt}, nil
	}
	release, key, err := lockBudgetPath(b.file)
	if err != nil {
		return Reservation{}, err
	}
	defer release()
	f, err := readBudgetFile(key)
	if err != nil {
		return Reservation{}, err
	}
	b.adoptLocked(f)
	hold.day = b.effectiveDayLocked()
	if err := b.checkHoldLocked(hold); err != nil {
		return Reservation{}, err
	}
	b.reservations[id] = hold
	if err := b.persistLocked(key); err != nil {
		delete(b.reservations, id)
		return Reservation{}, err
	}
	return Reservation{ID: id, ChatID: chatID, Tokens: tokens, ExpiresAt: hold.expiresAt}, nil
}

// checkHoldLocked validates a prospective hold against recorded
// plus already-reserved tokens. Caller holds b.mu and has
// adopted the latest state.
func (b *Budget) checkHoldLocked(hold reservation) error {
	e := b.entryLocked(hold.chatID)
	used := e.used + b.reservedLocked(hold.chatID, "")
	if used+hold.tokens > b.limit {
		return &BudgetExceededError{ChatID: hold.chatID, Used: used, Requested: hold.tokens, Limit: b.limit, Zone: b.locationLocked().String()}
	}
	return nil
}

// ReleaseReservation reconciles a hold (F28): call it after the
// actual spend is recorded (result) or the work is abandoned
// (cancel). It removes the hold from the persisted state under
// flock, adopting the latest state first so a concurrent
// instance's spend is kept. Idempotent: an empty, unknown or
// already-expired ID is a no-op success. A persist failure
// returns the error and the hold stays on disk until its TTL —
// bounded, never permanent.
func (b *Budget) ReleaseReservation(id string) error {
	if id == "" {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.file == "" {
		delete(b.reservations, id)
		return nil
	}
	release, key, err := lockBudgetPath(b.file)
	if err != nil {
		return err
	}
	defer release()
	f, err := readBudgetFile(key)
	if err != nil {
		return err
	}
	b.adoptLocked(f)
	if _, ok := b.reservations[id]; !ok {
		return nil
	}
	delete(b.reservations, id)
	return b.persistLocked(key)
}

func newReservationID() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("budget: reservation id: %w", err)
	}
	return hex.EncodeToString(raw[:]), nil
}

// refreshLocked adopts the latest persisted state under flock
// (F28). No file = nothing to refresh. Caller holds b.mu.
func (b *Budget) refreshLocked() error {
	if b.file == "" {
		return nil
	}
	release, key, err := lockBudgetPath(b.file)
	if err != nil {
		return err
	}
	defer release()
	f, err := readBudgetFile(key)
	if err != nil {
		return err
	}
	b.adoptLocked(f)
	return nil
}

// adoptLocked replaces in-memory usage/reservations with the
// persisted state f (F28): disk is the truth for recorded spend
// and holds. Two in-memory-only remainders are re-applied on
// top, never persisted by adoption itself: pending deltas whose
// flush failed pre-rename (not on disk by construction), and
// never-persisted entries of the resulting day absent on disk
// (recorded before SetFile — the flushLocked preserve rule).
// Expired/past-day holds are pruned. Caller holds b.mu.
func (b *Budget) adoptLocked(f budgetFile) {
	today := b.today()
	resulting := today
	merged := map[int64]*chatDay{}
	if f.Day >= today {
		resulting = f.Day
		merged = budgetFileUsage(f)
		for _, e := range merged {
			e.day = resulting
		}
	}
	for chatID, e := range b.usage {
		if e.day != resulting {
			continue
		}
		if _, ok := merged[chatID]; ok {
			continue
		}
		if e.used == 0 && e.prompt == 0 && e.completion == 0 && e.subagent == 0 && e.cacheHit == 0 && !e.alerted {
			continue
		}
		cp := *e
		cp.byModel = map[modelKey]*modelDay{}
		for k, md := range e.byModel {
			mdCp := *md
			cp.byModel[k] = &mdCp
		}
		merged[chatID] = &cp
	}
	for _, op := range b.pending {
		if op.day < today {
			continue
		}
		e, ok := merged[op.chatID]
		if !ok {
			e = &chatDay{day: resulting, byModel: map[modelKey]*modelDay{}}
			merged[op.chatID] = e
		}
		e.used += op.delta.used
		e.prompt += op.delta.prompt
		e.completion += op.delta.completion
		e.subagent += op.delta.subagent
		e.cacheHit += op.delta.cacheHit
		if op.delta != (modelDay{}) {
			md := e.byModel[op.key]
			if md == nil {
				md = &modelDay{}
				e.byModel[op.key] = md
			}
			md.used += op.delta.used
			md.prompt += op.delta.prompt
			md.completion += op.delta.completion
			md.subagent += op.delta.subagent
			md.cacheHit += op.delta.cacheHit
		}
		if op.alert {
			e.alerted = true
		}
	}
	b.usage = merged
	if resulting > today {
		b.adoptedDay = resulting
	} else {
		b.adoptedDay = ""
	}
	b.reservations = liveReservations(f, today, b.now())
}

// liveReservations filters persisted holds to live ones: stamped
// today or later (a future adopted day counts) and unexpired.
// Invalid rows (empty ID, negative tokens) are dropped.
func liveReservations(f budgetFile, today string, now time.Time) map[string]reservation {
	out := map[string]reservation{}
	for _, fr := range f.Reservations {
		if fr.ID == "" || fr.Tokens < 0 || fr.Day < today {
			continue
		}
		expires := time.Unix(fr.ExpiresUnix, 0)
		if !expires.After(now) {
			continue
		}
		out[fr.ID] = reservation{id: fr.ID, chatID: fr.ChatID, tokens: fr.Tokens, day: fr.Day, expiresAt: expires}
	}
	return out
}

// persistLocked writes the adopted in-memory state (usage +
// holds) to key. Caller holds b.mu and the flock. A landed
// dir-fsync failure is success with a warning, matching
// flushLocked; a pre-rename failure is returned. The adopted
// state already includes pending deltas (adoptLocked re-applies
// them), so a landed write clears pending — otherwise the next
// adopt re-applies them on top of the persisted total. A
// not-landed write keeps pending for retry.
func (b *Budget) persistLocked(key string) error {
	day := b.effectiveDayLocked()
	usage := map[int64]*chatDay{}
	for chatID, e := range b.usage {
		if e.day == day {
			usage[chatID] = e
		}
	}
	live := map[string]reservation{}
	today := b.today()
	now := b.now()
	for id, r := range b.reservations {
		if r.day >= today && r.expiresAt.After(now) {
			live[id] = r
		}
	}
	data, err := marshalBudgetFile(day, usage, live)
	if err != nil {
		return err
	}
	landed, err := writeBudgetFileAtomic(key, data)
	if err != nil && !landed {
		return err
	}
	if err != nil {
		log.Printf("budget: %q write landed but dir fsync failed: %v", b.file, err)
	}
	b.pending = nil
	return nil
}

// Record adds tokens to chatID's usage for today and reports whether
// the new total exceeds the budget. The tokens are always recorded —
// even when they push the chat over the limit — because the spend
// already happened and the next Check must see it. A negative tokens
// value is a caller error and records nothing. It is RecordUsage
// without a split (prompt/completion/subagent stay 0); the budget
// meter is identical either way.
func (b *Budget) Record(chatID int64, tokens int) error {
	return b.RecordUsage(chatID, model.Usage{TotalTokens: tokens}, 0)
}

// RecordUsage adds a turn's reported usage to chatID's usage for
// today and reports whether the new total exceeds the budget. It is
// Record with the split kept: u.TotalTokens is the budget meter
// (the agent already folds subagent tokens into TotalTokens, so
// they are NOT added again), while u.PromptTokens,
// u.CompletionTokens and subagentTokens are recorded separately for
// the USD estimate. The tokens are always recorded — even when they
// push the chat over the limit — because the spend already happened
// and the next Check must see it. A negative count in any field is
// a caller error and records nothing.
func (b *Budget) RecordUsage(chatID int64, u model.Usage, subagentTokens int) error {
	return b.RecordUsageForModel(chatID, "", "", u, subagentTokens)
}

// RecordUsageForModel is RecordUsage with the (provider, model)
// the tokens were spent on, so the day's USD estimate can price
// each model's tokens at that model's own rate (F-A5-P2-18). The
// per-model buckets always sum to the day totals; the budget meter
// is unchanged. An empty provider/model records into the "" bucket,
// priced by the caller at the chat's current model. The same
// negative-count and over-limit rules as RecordUsage apply.
func (b *Budget) RecordUsageForModel(chatID int64, provider, modelName string, u model.Usage, subagentTokens int) error {
	if u.PromptTokens < 0 || u.CompletionTokens < 0 || u.TotalTokens < 0 || subagentTokens < 0 ||
		u.PromptCacheHitTokens < 0 || u.PromptCacheMissTokens < 0 {
		return fmt.Errorf("budget: token counts must not be negative, got prompt=%d completion=%d total=%d subagent=%d cacheHit=%d cacheMiss=%d", u.PromptTokens, u.CompletionTokens, u.TotalTokens, subagentTokens, u.PromptCacheHitTokens, u.PromptCacheMissTokens)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	e := b.entryLocked(chatID)
	e.used += u.TotalTokens
	e.prompt += u.PromptTokens
	e.completion += u.CompletionTokens
	e.subagent += subagentTokens
	// The cache hit is trusted only when the provider reported a
	// split (CacheReported): a hit count without a report is not a
	// measurement, and CacheHit() clamps it into [0, prompt], so a
	// malformed report can never record more cached tokens than
	// the prompt contained. Cached tokens stay inside prompt —
	// the meter (used) never double-counts them.
	hit := 0
	if u.CacheReported {
		hit = u.CacheHit()
	}
	e.cacheHit += hit
	key := normalizeModelKey(provider, modelName)
	md := e.byModel[key]
	if md == nil {
		md = &modelDay{}
		e.byModel[key] = md
	}
	md.used += u.TotalTokens
	md.prompt += u.PromptTokens
	md.completion += u.CompletionTokens
	md.subagent += subagentTokens
	md.cacheHit += hit
	// Rebase the delta onto fresh disk state under flock (S2).
	// A failed persist must never lose the in-memory accounting
	// or fail the turn that just completed — the spend is
	// recorded either way (D6 budget shape), the delta stays
	// pending for Save/next-op retry, and the failure is logged.
	if b.file != "" {
		delta := modelDay{used: u.TotalTokens, prompt: u.PromptTokens, completion: u.CompletionTokens, subagent: subagentTokens, cacheHit: hit}
		ops := append(append([]pendingBudgetOp{}, b.pending...),
			pendingBudgetOp{chatID: chatID, day: e.day, delta: delta, key: key})
		if err := b.flushLocked(ops); err != nil {
			log.Printf("budget: persist record for chat %d failed, delta pending retry: %v", chatID, err)
		}
		e = b.entryLocked(chatID)
	}
	if b.limit > 0 && e.used > b.limit {
		return &BudgetExceededError{ChatID: chatID, Used: e.used - u.TotalTokens, Requested: u.TotalTokens, Limit: b.limit, Zone: b.locationLocked().String()}
	}
	return nil
}

// DayUsage returns chatID's token usage for today, with the
// prompt/completion/subagent split. It is zero for a chat with no
// usage, and it resets at midnight in the budget location.
func (b *Budget) DayUsage(chatID int64) DayUsage {
	b.mu.Lock()
	defer b.mu.Unlock()
	e := b.entryLocked(chatID)
	return DayUsage{Prompt: e.prompt, Completion: e.completion, Subagent: e.subagent, Total: e.used, CacheHit: e.cacheHit}
}

// DayUsageByModel returns chatID's token usage for today split by
// (provider, model), so the caller can price each model's tokens at
// that model's own rate. It is empty for a chat with no usage; the
// buckets always sum to DayUsage. The "" provider / "" model bucket
// holds records made without a model (RecordUsage); the caller
// prices that bucket at the chat's current model.
func (b *Budget) DayUsageByModel(chatID int64) map[modelKey]DayUsage {
	b.mu.Lock()
	defer b.mu.Unlock()
	e := b.entryLocked(chatID)
	out := make(map[modelKey]DayUsage, len(e.byModel))
	for k, md := range e.byModel {
		out[k] = DayUsage{Prompt: md.prompt, Completion: md.completion, Subagent: md.subagent, Total: md.used, CacheHit: md.cacheHit}
	}
	return out
}

// ModelKey is the exported form of the (provider, model) bucket key
// returned by DayUsageByModel. Provider and Model are normalised
// (lowercase, trimmed).
type ModelKey = modelKey

// Usage returns the tokens chatID has consumed today. It is 0 for a
// chat with no usage, and it resets at midnight in the budget
// location.
func (b *Budget) Usage(chatID int64) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.entryLocked(chatID).used
}

// Remaining returns how many tokens chatID may still consume today.
// It is 0 when the chat is at or over its limit, and -1 when the
// budget is unlimited.
func (b *Budget) Remaining(chatID int64) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.limit <= 0 {
		return -1
	}
	// Best-effort latest state (F28): display must not fail on
	// a refresh error, but it must not show another instance's
	// spend/holds as still available either.
	_ = b.refreshLocked()
	rem := b.limit - b.entryLocked(chatID).used - b.reservedLocked(chatID, "")
	if rem < 0 {
		return 0
	}
	return rem
}

// ResetAt returns the midnight in the budget location at which
// the effective day's usage resets (adopted future day F: F+1).
func (b *Budget) ResetAt() time.Time {
	b.mu.Lock()
	loc := b.locationLocked()
	adopted := b.adoptedDay
	today := b.today()
	b.mu.Unlock()
	now := b.now().In(loc)
	if adopted > today {
		// Adopted future day F resets at F+1 00:00, not
		// tomorrow (S2): entryLocked will not reset while
		// F is still future.
		if f, err := time.ParseInLocation("2006-01-02", adopted, loc); err == nil {
			return time.Date(f.Year(), f.Month(), f.Day()+1, 0, 0, 0, 0, loc)
		}
	}
	return time.Date(now.Year(), now.Month(), now.Day()+1, 0, 0, 0, 0, loc)
}

// --- Persistence (F-A5-P2-19) -------------------------------------------
//
// The budget is a rate control, but an in-memory-only counter is a
// bypass: any daemon restart (crash, /restart, VM reboot) reset
// every chat to zero spend. With a file set, every record
// rebases its delta onto fresh disk state under flock (S2) and a
// fresh Budget reloads totals on SetFile, so spend survives
// restarts and daemon+CLI records sum. The file holds one budget
// day only; a previous day loads as empty, a future day is
// adopted (compared in the budget location).
//
// Wiring (coordinator: app.Build): after budget.New,
// if cfg.DataDir != "" {
//     if n, err := b.SetFile(filepath.Join(cfg.DataDir, "budget.json")); err != nil {
//         logger.Printf("budget: persist disabled (%v); usage is in-memory only", err)
//     } else if n > 0 {
//         logger.Printf("budget: restored today's usage for %d chat(s) from %s", n, filepath.Join(cfg.DataDir, "budget.json"))
//     }
// }
// Records rebase+persist at once; App.Close calls Save() to
// retry any pending delta (locks S2).

// budgetFile is the on-disk shape: one budget day, per-chat totals
// plus the per-model split. The limit is config, never persisted.
type budgetFile struct {
	Version int                       `json:"version"`
	Day     string                    `json:"day"`
	Chats   map[string]budgetFileChat `json:"chats"`
	// Reservations are live F28 pending-usage holds. omitempty
	// so files written before F28 load as no holds, and a file
	// with no live holds stays byte-shaped as before.
	Reservations []budgetFileReservation `json:"reservations,omitempty"`
}

// budgetFileReservation is one persisted F28 hold.
type budgetFileReservation struct {
	ID          string `json:"id"`
	ChatID      int64  `json:"chat_id"`
	Tokens      int    `json:"tokens"`
	Day         string `json:"day"`
	ExpiresUnix int64  `json:"expires_unix"`
}

type budgetFileChat struct {
	Used       int `json:"used"`
	Prompt     int `json:"prompt"`
	Completion int `json:"completion"`
	Subagent   int `json:"subagent"`
	// CacheHit is the day's prompt tokens reported served from
	// cache (inside Prompt, never additional). omitempty so files
	// written before this field existed load as 0.
	CacheHit int               `json:"cache_hit,omitempty"`
	Models   []budgetFileModel `json:"models,omitempty"`
	// AlertedToday records that the owner was already alerted
	// about this chat's usage today (F-A18-11): a reload must
	// not re-alert for a day that already alerted.
	AlertedToday bool `json:"alerted_today,omitempty"`
}

type budgetFileModel struct {
	Provider   string `json:"provider"`
	Model      string `json:"model"`
	Used       int    `json:"used"`
	Prompt     int    `json:"prompt"`
	Completion int    `json:"completion"`
	Subagent   int    `json:"subagent"`
	// CacheHit mirrors budgetFileChat.CacheHit per model.
	CacheHit int `json:"cache_hit,omitempty"`
}

// SetFile enables persistence at path: it loads usage from the
// file when present (a missing/empty file means "nothing recorded
// yet", not an error; a previous budget day loads as empty; a
// future day is adopted with its entries, S2) and later records
// rebase onto it under flock. It returns how many chats were
// restored, so the caller can log the reload. A corrupt file is
// an error and persistence stays disabled — the in-memory
// counters keep working, and the corrupt file is left alone for
// the operator (fix or delete it and restart; it is never
// overwritten while SetFile has failed).
func (b *Budget) SetFile(path string) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.file = ""
	b.loadedChats = 0
	b.adoptedDay = ""
	b.pending = nil
	b.reservations = map[string]reservation{}
	if strings.TrimSpace(path) == "" {
		return 0, fmt.Errorf("budget: persistence path must not be empty")
	}
	f, err := readBudgetFile(path)
	if err != nil {
		return 0, err
	}
	today := b.today()
	if f.Day < today {
		// Yesterday's spend never counts against today. A
		// missing/empty file (Day "") lands here too. Past-day
		// holds are pruned with it (F28).
		b.file = path
		return 0, nil
	}
	restored := 0
	for chatID, e := range budgetFileUsage(f) {
		b.usage[chatID] = e
		restored++
	}
	if f.Day > today {
		b.adoptedDay = f.Day
	}
	// F28 restart reconcile: live holds survive the restart and
	// keep counting; expired/past-day holds are pruned and the
	// pruned state is written back under flock (re-read first,
	// so a concurrent instance's spend/holds are kept). The
	// write-back is best-effort: expiry is re-evaluated on
	// every read, so a failed write-back cannot resurrect a
	// hold — it only leaves dead rows for the next write.
	b.reservations = liveReservations(f, today, b.now())
	b.file = path
	b.loadedChats = restored
	if len(b.reservations) < len(f.Reservations) {
		if release, key, err := lockBudgetPath(path); err != nil {
			log.Printf("budget: reconcile expired reservations in %q: %v", path, err)
		} else {
			if f2, err := readBudgetFile(key); err != nil {
				log.Printf("budget: reconcile expired reservations in %q: %v", path, err)
			} else {
				b.adoptLocked(f2)
				if err := b.persistLocked(key); err != nil {
					log.Printf("budget: reconcile expired reservations in %q: %v", path, err)
				}
			}
			release()
		}
	}
	return restored, nil
}

// readBudgetFile reads and validates the on-disk shape. Missing
// or empty = empty base (Day ""); corrupt or unsupported version
// is an error and the file must be left byte-identical.
const maxBudgetFileBytes = 4 << 20

// Bounded state-file read (statecap11 r259): plain os.ReadFile
// blocked forever on a FIFO at the state path and loaded an
// arbitrarily large file into memory. O_NONBLOCK open, regular
// file only, cap+1 read, refuse over-cap (never truncate).
// Symlink-to-regular preserved (follow variant, statecap3/6/7
// policy; local helper until internal/statefile promotes).
func readBudgetFileBounded(path string, capBytes int64) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("state file %q is not a regular file; refusing to load", path)
	}
	data, err := io.ReadAll(io.LimitReader(f, capBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > capBytes {
		return nil, fmt.Errorf("state file %q over %d byte cap; refusing to load", path, capBytes)
	}
	return data, nil
}

func readBudgetFile(path string) (budgetFile, error) {
	data, err := readBudgetFileBounded(path, maxBudgetFileBytes)
	if err != nil {
		if os.IsNotExist(err) {
			return budgetFile{Version: 1, Chats: map[string]budgetFileChat{}}, nil
		}
		return budgetFile{}, fmt.Errorf("budget: read persistence file %q: %w", path, err)
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return budgetFile{Version: 1, Chats: map[string]budgetFileChat{}}, nil
	}
	var f budgetFile
	if err := json.Unmarshal(data, &f); err != nil {
		return budgetFile{}, fmt.Errorf("budget: parse persistence file %q: %w", path, err)
	}
	if f.Version != 1 {
		return budgetFile{}, fmt.Errorf("budget: persistence file %q has unsupported version %d (want 1)", path, f.Version)
	}
	if f.Chats == nil {
		f.Chats = map[string]budgetFileChat{}
	}
	return f, nil
}

// budgetFileUsage converts a validated file to in-memory entries
// on the file's day, skipping unparseable/negative rows.
func budgetFileUsage(f budgetFile) map[int64]*chatDay {
	out := map[int64]*chatDay{}
	for idStr, fc := range f.Chats {
		chatID, err := strconv.ParseInt(idStr, 10, 64)
		if err != nil {
			continue
		}
		if fc.Used < 0 || fc.Prompt < 0 || fc.Completion < 0 || fc.Subagent < 0 || fc.CacheHit < 0 {
			continue
		}
		e := &chatDay{
			day:        f.Day,
			used:       fc.Used,
			prompt:     fc.Prompt,
			completion: fc.Completion,
			subagent:   fc.Subagent,
			cacheHit:   fc.CacheHit,
			byModel:    map[modelKey]*modelDay{},
			alerted:    fc.AlertedToday,
		}
		for _, fm := range fc.Models {
			if fm.Used < 0 || fm.Prompt < 0 || fm.Completion < 0 || fm.Subagent < 0 || fm.CacheHit < 0 {
				continue
			}
			e.byModel[normalizeModelKey(fm.Provider, fm.Model)] = &modelDay{
				used: fm.Used, prompt: fm.Prompt, completion: fm.Completion, subagent: fm.Subagent, cacheHit: fm.CacheHit,
			}
		}
		// A chat with no per-model rows (written by an older
		// build, or RecordUsage without a model) keeps its
		// totals; the "" bucket is rebuilt so the split still
		// sums to the totals.
		if len(e.byModel) == 0 && (fc.Used > 0 || fc.Prompt > 0 || fc.Completion > 0 || fc.Subagent > 0) {
			e.byModel[modelKey{}] = &modelDay{used: fc.Used, prompt: fc.Prompt, completion: fc.Completion, subagent: fc.Subagent, cacheHit: fc.CacheHit}
		}
		out[chatID] = e
	}
	return out
}

func (b *Budget) PersistPath() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.file
}

// LoadedChats returns how many chats the last SetFile load restored.
func (b *Budget) LoadedChats() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.loadedChats
}

// Save retries pending deltas only (S2 §2.5): with nothing
// pending it is a no-op and never rewrites the file, so a
// read-only/refused instance writes nothing. Expired pending ops
// (day stamp before today) are dropped and logged; Save then
// succeeds without writing. A still-failing not-landed retry
// returns the error; a landed retry returns nil.
func (b *Budget) Save() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.file == "" || len(b.pending) == 0 {
		return nil
	}
	return b.flushLocked(b.pending)
}

// budgetPathMu serialises same-process Budget instances on one
// file (filelock errors a second same-process Acquire by name;
// the per-instance mu cannot queue two instances). Order:
// instance mu, then per-path mu, then flock; no callbacks under
// any of them.
type budgetPathMu struct {
	mu   sync.Mutex
	refs int
}

var budgetPathMus = struct {
	sync.Mutex
	m map[string]*budgetPathMu
}{m: map[string]*budgetPathMu{}}

// lockBudgetPath takes the per-path mu then the flock for path
// and returns the release func and the canonical data path
// (absolute, symlinked dir resolved) used for read/write, so
// two spellings of one file queue on one mu and one lock file.
func lockBudgetPath(path string) (func(), string, error) {
	// The flock file lives beside the data file; on a fresh
	// data dir neither exists yet and Acquire would fail
	// ENOENT, refusing every Check/Reserve. Create the dir
	// (0700, matching writeBudgetFileAtomic) first.
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if _, err := os.Stat(dir); os.IsNotExist(err) {
			_ = os.MkdirAll(dir, 0o700)
		}
	}
	key := path
	if abs, err := filepath.Abs(path); err == nil {
		key = abs
		if dir, err := filepath.EvalSymlinks(filepath.Dir(abs)); err == nil {
			key = filepath.Join(dir, filepath.Base(abs))
		}
	}
	budgetPathMus.Lock()
	entry, ok := budgetPathMus.m[key]
	if !ok {
		entry = &budgetPathMu{}
		budgetPathMus.m[key] = entry
	}
	entry.refs++
	budgetPathMus.Unlock()

	entry.mu.Lock()
	unlock := func() {
		entry.mu.Unlock()
		budgetPathMus.Lock()
		entry.refs--
		if entry.refs == 0 {
			delete(budgetPathMus.m, key)
		}
		budgetPathMus.Unlock()
	}
	flock, err := filelock.Acquire(context.Background(), key)
	if err != nil {
		unlock()
		return nil, "", fmt.Errorf("budget: lock persistence file %q: %w", path, err)
	}
	return func() {
		flock.Release()
		unlock()
	}, key, nil
}

// budgetSyncDir is the directory-fsync seam for the ambiguous-
// landed classification (tests inject a post-rename failure).
var budgetSyncDir = func(dir string) error {
	// statecap26: O_NONBLOCK+IsDir — plain os.Open blocks forever
	// on a FIFO at the dir path (planted or swap-raced).
	d, err := os.OpenFile(dir, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer d.Close()
	if info, err := d.Stat(); err != nil {
		return err
	} else if !info.IsDir() {
		return fmt.Errorf("dir-sync: %q is not a directory; refusing to sync", dir)
	}
	return d.Sync()
}

// flushLocked rebases ops onto fresh disk state under flock and
// atomically writes the merged file. Caller holds b.mu.
//
// Day rules (S2): ops stamped before today are expired — dropped
// and logged, never counted into the new day, never resurrecting
// their day. Disk day in the past is discarded; disk day today
// or future merges; the resulting file day is max(today, disk
// day, op stamps), so a future day is kept/adopted and a
// future-stamped op lands on its day. alerted is OR.
//
// Failure rules (§2): pre-rename (flock, read/corrupt, temp,
// rename) = not landed: non-expired ops stay pending, error
// returned, disk untouched. Post-rename dir-fsync error =
// landed: nil + warning log, nothing pending, never re-applied.
// On success/landed, in-memory usage refreshes from the merged
// state (plus never-persisted in-memory entries of the resulting
// day absent on disk, e.g. recorded before SetFile).
func (b *Budget) flushLocked(ops []pendingBudgetOp) error {
	today := b.today()
	live := ops[:0:0]
	for _, op := range ops {
		if op.day < today {
			log.Printf("budget: dropping expired pending op for chat %d stamped %s (used delta %d, alert %v): day has passed", op.chatID, op.day, op.delta.used, op.alert)
			continue
		}
		live = append(live, op)
	}
	if len(live) == 0 {
		b.pending = nil
		return nil
	}
	release, key, err := lockBudgetPath(b.file)
	if err != nil {
		b.pending = live
		return err
	}
	defer release()
	f, err := readBudgetFile(key)
	if err != nil {
		b.pending = live
		return err
	}
	resulting := today
	if f.Day > resulting {
		resulting = f.Day
	}
	for _, op := range live {
		if op.day > resulting {
			resulting = op.day
		}
	}
	merged := map[int64]*chatDay{}
	if f.Day >= today {
		merged = budgetFileUsage(f)
		for _, e := range merged {
			e.day = resulting
		}
	}
	for _, op := range live {
		e, ok := merged[op.chatID]
		if !ok {
			e = &chatDay{day: resulting, byModel: map[modelKey]*modelDay{}}
			merged[op.chatID] = e
		}
		e.used += op.delta.used
		e.prompt += op.delta.prompt
		e.completion += op.delta.completion
		e.subagent += op.delta.subagent
		e.cacheHit += op.delta.cacheHit
		if op.delta != (modelDay{}) {
			md := e.byModel[op.key]
			if md == nil {
				md = &modelDay{}
				e.byModel[op.key] = md
			}
			md.used += op.delta.used
			md.prompt += op.delta.prompt
			md.completion += op.delta.completion
			md.subagent += op.delta.subagent
			md.cacheHit += op.delta.cacheHit
		}
		if op.alert {
			e.alerted = true
		}
	}
	// Preserve never-persisted in-memory entries of the
	// resulting day that are absent on disk (recorded before
	// SetFile). Chats present in merged already carry the
	// fresh disk state plus ops; stale snapshot values for
	// them must not re-enter.
	for chatID, e := range b.usage {
		if e.day != resulting {
			continue
		}
		if _, ok := merged[chatID]; ok {
			continue
		}
		if e.used == 0 && e.prompt == 0 && e.completion == 0 && e.subagent == 0 && e.cacheHit == 0 && !e.alerted {
			continue
		}
		cp := *e
		cp.byModel = map[modelKey]*modelDay{}
		for k, md := range e.byModel {
			mdCp := *md
			cp.byModel[k] = &mdCp
		}
		merged[chatID] = &cp
	}
	// F28: a Record rewrite must never drop another instance's
	// live hold — carry the disk holds (pruned) through.
	holds := liveReservations(f, today, b.now())
	data, err := marshalBudgetFile(resulting, merged, holds)
	if err != nil {
		b.pending = live
		return err
	}
	landed, err := writeBudgetFileAtomic(key, data)
	if err != nil && !landed {
		b.pending = live
		return err
	}
	if err != nil {
		log.Printf("budget: %q write landed but dir fsync failed: %v", b.file, err)
	}
	b.pending = nil
	b.usage = merged
	b.reservations = holds
	if resulting > today {
		b.adoptedDay = resulting
	} else {
		b.adoptedDay = ""
	}
	return nil
}

// marshalBudgetFile encodes merged usage as the on-disk shape,
// models sorted for deterministic bytes.
func marshalBudgetFile(day string, usage map[int64]*chatDay, holds map[string]reservation) ([]byte, error) {
	f := budgetFile{Version: 1, Day: day, Chats: map[string]budgetFileChat{}}
	holdIDs := make([]string, 0, len(holds))
	for id := range holds {
		holdIDs = append(holdIDs, id)
	}
	sort.Strings(holdIDs)
	for _, id := range holdIDs {
		r := holds[id]
		f.Reservations = append(f.Reservations, budgetFileReservation{
			ID: r.id, ChatID: r.chatID, Tokens: r.tokens, Day: r.day, ExpiresUnix: r.expiresAt.Unix(),
		})
	}
	for chatID, e := range usage {
		fc := budgetFileChat{Used: e.used, Prompt: e.prompt, Completion: e.completion, Subagent: e.subagent, CacheHit: e.cacheHit, AlertedToday: e.alerted}
		keys := make([]modelKey, 0, len(e.byModel))
		for k := range e.byModel {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool {
			if keys[i].Provider != keys[j].Provider {
				return keys[i].Provider < keys[j].Provider
			}
			return keys[i].Model < keys[j].Model
		})
		for _, k := range keys {
			md := e.byModel[k]
			fc.Models = append(fc.Models, budgetFileModel{
				Provider: k.Provider, Model: k.Model,
				Used: md.used, Prompt: md.prompt, Completion: md.completion, Subagent: md.subagent, CacheHit: md.cacheHit,
			})
		}
		f.Chats[fmt.Sprintf("%d", chatID)] = fc
	}
	data, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("budget: encode usage: %w", err)
	}
	return append(data, '\n'), nil
}

// writeBudgetFileAtomic writes data via temp 0600 + fsync +
// rename + dir fsync, classifying errors: landed=true only when
// the rename succeeded and the dir fsync then failed.
func writeBudgetFileAtomic(path string, data []byte) (landed bool, err error) {
	dir := filepath.Dir(path)
	// budgetsave1273: a planted symlink at the persistence dir
	// made MkdirAll no-op and CreateTemp+rename land budget.json
	// in the resolved target, outside the intended dir (same
	// class as sidesave1268/allowallsave1271/pollsave1272).
	// Refuse a symlinked or non-directory dir as landed=false —
	// the caller keeps ops pending and returns the error, so
	// accounting stays fail-open in-memory and retries (a
	// legitimately symlinked dir stops persisting; the load side
	// is unchanged). Then write through os.OpenRoot so a
	// post-check swap cannot escape either. Rename replaces a
	// symlinked target file itself, never follows it.
	if info, err := os.Lstat(dir); err == nil {
		if !info.IsDir() {
			return false, fmt.Errorf("budget: persistence dir %q is not a directory; refusing to persist", dir)
		}
	} else if err := os.MkdirAll(dir, 0o700); err != nil {
		return false, fmt.Errorf("budget: create persistence dir %q: %w", dir, err)
	} else if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
		return false, fmt.Errorf("budget: persistence dir %q is not a directory; refusing to persist", dir)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return false, fmt.Errorf("budget: open persistence dir %q: %w", dir, err)
	}
	defer root.Close()
	var tmp *os.File
	var tmpName string
	for i := 0; i < 8; i++ {
		var suffix [8]byte
		if _, err := rand.Read(suffix[:]); err != nil {
			return false, fmt.Errorf("budget: temp file suffix: %w", err)
		}
		tmpName = ".budget-" + hex.EncodeToString(suffix[:]) + ".tmp"
		tmp, err = root.OpenFile(tmpName, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err == nil {
			break
		}
		if !os.IsExist(err) {
			return false, fmt.Errorf("budget: create temp file: %w", err)
		}
	}
	if tmp == nil {
		return false, errors.New("budget: create temp file: too many collisions")
	}
	defer root.Remove(tmpName) // no-op after a successful rename
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return false, fmt.Errorf("budget: chmod temp file: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return false, fmt.Errorf("budget: write temp file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return false, fmt.Errorf("budget: sync temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return false, fmt.Errorf("budget: close temp file: %w", err)
	}
	if err := root.Rename(tmpName, filepath.Base(path)); err != nil {
		return false, fmt.Errorf("budget: rename temp file: %w", err)
	}
	if err := budgetSyncDir(dir); err != nil {
		return true, fmt.Errorf("budget: sync persistence dir %q: %w", dir, err)
	}
	return false, nil
}
