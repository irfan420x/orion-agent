package core

import (
	"log"
	"math"
	"strings"
	"time"

	"github.com/irfan/orion/internal/config"
	"github.com/irfan/orion/internal/hooks"
	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/permissions"
)

// AddSubagentUsage adds tokens from a subagent result the parent
// consumed (first fetch of a finished result) to the current turn's
// subagent total. It implements tools.SubagentUsageSink. It is safe
// for concurrent use: subagent completions race each other and the
// parent turn, so the accumulator is mutex-guarded. Non-positive
// values are ignored. Tokens added after the current turn finished
// (a subagent fetched late, or never fetched during a turn) are
// dropped by the next turn's reset — usage is attributed to the turn
// that consumed the result, never carried across turns.
func (a *Agent) AddSubagentUsage(tokens int) {
	if tokens <= 0 {
		return
	}
	a.subagentMu.Lock()
	a.subagentTokens = saturatingAdd(a.subagentTokens, tokens)
	a.subagentMu.Unlock()
	// Round 860: book the child leg under the current task so
	// the ledger total carries delegated spend once.
	a.budgetLedger().Record(a.currentBudgetTask(), BudgetLegChild,
		a.nextBudgetLegID860("child"), model.Usage{TotalTokens: tokens})
}

// saturatingAdd adds two non-negative token counts, saturating at
// MaxInt instead of wrapping negative (M-H1 fix round 1, P3-6).
func saturatingAdd(a, b int) int {
	if a > math.MaxInt-b {
		return math.MaxInt
	}
	return a + b
}

// addUsageSaturating folds o into u field by field with
// saturating addition — the Usage.Add field list (counts, cache
// split, estimated total, source) without the wrap: a saturated
// side total folded into any main-loop usage must stay MaxInt,
// never wrap negative (M-H1 fix round 2, P3-6 residual, the same
// rule the subagent fold in finishTurn already followed). o must
// be sanitised non-negative (sanitiseSideUsage / the side
// accumulator guarantee it); u may hold anything a provider
// reported.
func addUsageSaturating(u *model.Usage, o model.Usage) {
	if u.CacheReported || o.CacheReported {
		u.UnreportedPromptTokens = saturatingAdd(u.UnknownPrompt(), o.UnknownPrompt())
	}
	u.PromptTokens = saturatingAdd(u.PromptTokens, o.PromptTokens)
	u.CompletionTokens = saturatingAdd(u.CompletionTokens, o.CompletionTokens)
	u.TotalTokens = saturatingAdd(u.TotalTokens, o.TotalTokens)
	u.PromptCacheHitTokens = saturatingAdd(u.PromptCacheHitTokens, o.PromptCacheHitTokens)
	u.PromptCacheMissTokens = saturatingAdd(u.PromptCacheMissTokens, o.PromptCacheMissTokens)
	if o.CacheReported {
		u.CacheReported = true
		u.CacheCoveredPromptTokens = saturatingAdd(u.CacheCoveredPromptTokens, o.CoveredPrompt())
	}
	u.EstimatedTokens = saturatingAdd(u.EstimatedTokens, o.EstimatedTokens)
	u.Source = model.CombineUsageSource(u.Source, o.Source)
}

// sanitiseSideUsage makes a side-channel usage report safe to
// accumulate (P3-6): negative components are clamped to zero (a
// prompt=-50/completion=100 report is not a 50-token call, and a
// negative cache hit must never enter the turn), and a split-only
// report's total is prompt+completion with saturating addition.
func sanitiseSideUsage(u model.Usage) model.Usage {
	clamp := func(n int) int {
		if n < 0 {
			return 0
		}
		return n
	}
	u.PromptTokens = clamp(u.PromptTokens)
	u.CompletionTokens = clamp(u.CompletionTokens)
	u.PromptCacheHitTokens = clamp(u.PromptCacheHitTokens)
	u.CacheCoveredPromptTokens = clamp(u.CacheCoveredPromptTokens)
	u.PromptCacheMissTokens = clamp(u.PromptCacheMissTokens)
	u.EstimatedTokens = clamp(u.EstimatedTokens)
	if u.TotalTokens <= 0 {
		// Split-only report: the call still spent
		// prompt+completion. Normalise per call so the
		// accumulator total (turn fold, budget check, M-H1
		// SideTokens breakout) never undercounts it.
		u.TotalTokens = saturatingAdd(u.PromptTokens, u.CompletionTokens)
	}
	return u
}

// takeSubagentUsage returns the accumulated subagent tokens for the
// current turn and resets the accumulator to zero. Called exactly
// once per turn, from finishTurn.
func (a *Agent) takeSubagentUsage() int {
	a.subagentMu.Lock()
	defer a.subagentMu.Unlock()
	tokens := a.subagentTokens
	a.subagentTokens = 0
	return tokens
}

// subagentUsageSoFar returns the accumulated subagent tokens
// without resetting the accumulator, for the mid-turn ceiling
// check and its pre-step projection (round 222: the subagent leg
// was finishTurn-only, invisible to the ceiling until the turn
// had already overspent).
func (a *Agent) subagentUsageSoFar() int {
	a.subagentMu.Lock()
	defer a.subagentMu.Unlock()
	return a.subagentTokens
}

// resetSubagentUsage drops any subagent tokens accumulated outside a
// turn (e.g. a late subagent completion after the previous turn
// ended) so a new turn starts at zero.
func (a *Agent) resetSubagentUsage() {
	a.subagentMu.Lock()
	defer a.subagentMu.Unlock()
	a.subagentTokens = 0
}

// AddSideChannelUsage adds tokens spent by a provider call outside
// the main loop to the current turn's side-channel total (F-A5-5):
// the memory-selector side-query, the auto-compaction summariser,
// and background session extraction all report here. It is safe
// for concurrent use (extraction reports from a background
// goroutine). Non-positive totals are ignored. The total is folded
// into the turn's Usage by finishTurn; tokens reported after a
// turn finished (extraction) are folded into the NEXT turn instead
// of being dropped, so side-channel spend is never silently lost.
func (a *Agent) AddSideChannelUsage(u model.Usage) {
	// Round 860: book the leg in the task ledger first —
	// missing usage reconciles UNKNOWN there instead of
	// vanishing as zero — then fold reported spend as before.
	// Callers that book their own leg (runSideCall, vision)
	// use addSideChannelUsage860 directly, never both.
	a.budgetLedger().Record(a.currentBudgetTask(), BudgetLegSide,
		a.nextBudgetLegID860("side"), u)
	u = sanitiseSideUsage(u)
	if u.TotalTokens <= 0 {
		return
	}
	a.sideMu.Lock()
	defer a.sideMu.Unlock()
	// Counts, cache split, source and estimated total accumulate
	// together, so a side query that hit the cache still reports
	// its cached tokens when the turn folds the side usage in —
	// never dropped, and never double-counted
	// (takeSideChannelUsage resets the accumulator after one
	// fold). Saturating adds: repeated huge reports saturate
	// instead of wrapping the accumulator negative (P3-6).
	addUsageSaturating(&a.sideUsage, u)
}

// takeSideChannelUsage returns the accumulated side-channel usage
// and resets the accumulator to zero. Called exactly once per turn,
// from finishTurn.
func (a *Agent) takeSideChannelUsage() model.Usage {
	a.sideMu.Lock()
	defer a.sideMu.Unlock()
	u := a.sideUsage
	a.sideUsage = model.Usage{}
	return u
}

// sideChannelUsageSoFar returns the accumulated side-channel usage
// without resetting it, for the mid-turn budget check.
func (a *Agent) sideChannelUsageSoFar() model.Usage {
	a.sideMu.Lock()
	defer a.sideMu.Unlock()
	return a.sideUsage
}

// SetTurnUsageLimitCheck installs the per-turn budget check
// (F-A5-6): fn is called after every provider response with the
// turn's cumulative usage (main loop + side-channel so far), and a
// non-nil error aborts the turn. Passing nil removes the check.
// It is safe for concurrent use with a running turn: the next
// provider response sees the new check. The per-chat turn path
// installs a check against the chat's Budget; the CLI/global
// path installs one against budget bucket 0 (locks 6b).
// SetHandoffDigest installs the provider of the S3b handoff block
// (child results that finished unfetched since the last turn). It is
// called once at the start of each turn; an empty return injects
// nothing. Passing nil removes the provider.
func (a *Agent) SetHandoffDigest(fn func() string) {
	if a == nil {
		return
	}
	a.handoffMu.Lock()
	a.handoffDigest = fn
	a.handoffMu.Unlock()
}

// takeHandoffDigest runs the installed handoff provider (if any) once
// and returns its block ("" when none / empty).
func (a *Agent) takeHandoffDigest() string {
	if a == nil {
		return ""
	}
	a.handoffMu.Lock()
	fn := a.handoffDigest
	a.handoffMu.Unlock()
	if fn == nil {
		return ""
	}
	return fn()
}

func (a *Agent) SetTurnUsageLimitCheck(fn func(usage model.Usage) error) {
	a.limitMu.Lock()
	defer a.limitMu.Unlock()
	a.turnUsageLimit = fn
}

// checkTurnUsageLimit runs the installed per-turn budget check, if
// any, against the turn's cumulative usage so far (usage from the
// main loop plus side-channel usage accumulated to date). It
// returns nil when no check is installed or the turn is still
// within budget.
func (a *Agent) checkTurnUsageLimit(usage model.Usage) error {
	a.limitMu.RLock()
	fn := a.turnUsageLimit
	a.limitMu.RUnlock()
	if fn == nil {
		return nil
	}
	// Cache fields ride along so the check sees the same split
	// the turn will record; a side query that reported no cache
	// data contributes no hit, so its tokens stay priced at the
	// miss rate (conservative, never a discount without a
	// report). Saturating fold, same as finishTurn: a wrapped
	// negative total would slip under any budget (P3-6).
	addUsageSaturating(&usage, a.sideChannelUsageSoFar())
	// Round 860: the child leg and in-flight reservations are
	// real committed spend — pre-860 the limit check folded
	// side only, so delegated work was invisible to the daily
	// budget and a reserved side leg counted for nothing until
	// it reconciled. Outstanding estimates are unreconciled by
	// definition, so they cannot double-count the side fold.
	usage.TotalTokens = saturatingAdd(usage.TotalTokens, a.subagentUsageSoFar())
	usage.TotalTokens = saturatingAdd(usage.TotalTokens,
		a.budgetLedger().OutstandingEstimate(a.currentBudgetTask()))
	return fn(usage)
}

// SetPermissionGate installs the permission/confirmation gate
// (P1-O2) the agent consults before executing a tool call. A nil
// gate removes it (ungated, as before). It is safe for concurrent
// use with a running turn: the next tool call sees the new gate.
// The daemon installs one gate per app (Telegram cards); the CLI
// entrypoints install the terminal gate (F-03).
func (a *Agent) SetPermissionGate(g *permissions.Gate) {
	a.gateMu.Lock()
	defer a.gateMu.Unlock()
	a.gate = g
}

// permissionGate returns the installed gate, or nil.
func (a *Agent) permissionGate() *permissions.Gate {
	a.gateMu.RLock()
	defer a.gateMu.RUnlock()
	return a.gate
}

// SetHooks installs the hook bus (rc9) the agent consults around
// every tool call and at turn end. A nil bus removes it (no hooks,
// as before). It is safe for concurrent use with a running turn:
// the next tool call sees the new bus. A nil *hooks.Bus behaves
// as "no hooks" in any case, so wiring it unconditionally is safe.
func (a *Agent) SetHooks(b *hooks.Bus) {
	a.hooksMu.Lock()
	defer a.hooksMu.Unlock()
	a.hooksBus = b
}

// hooks returns the installed hook bus, or nil.
func (a *Agent) hooks() *hooks.Bus {
	a.hooksMu.RLock()
	defer a.hooksMu.RUnlock()
	return a.hooksBus
}

// SetToolJournal installs the durable per-update tool-call
// journal (F-A9-1) the agent consults around every tool call: a
// re-delivered turn replays recorded results instead of
// re-executing the tools. A nil journal removes it (no dedup, as
// before). It is safe for concurrent use with a running turn:
// the next tool call sees the new journal. The app installs one
// journal per app (built from the data dir); subagent child
// agents never get one — see newSubagentExecutor.
func (a *Agent) SetToolJournal(j *ToolJournal) {
	a.journalMu.Lock()
	defer a.journalMu.Unlock()
	a.journal = j
}

// toolJournal returns the installed journal, or nil.
func (a *Agent) toolJournal() *ToolJournal {
	a.journalMu.RLock()
	defer a.journalMu.RUnlock()
	return a.journal
}

// nextJournalOccurrence returns the 0-based occurrence index of
// this (tool, canonical-arguments) pair in the current run and
// advances the count. It is only called from executeTool while
// runMu is held, so the per-run map needs no lock of its own.
// The index counts only calls that reached the journal lookup —
// gate denials, hook blocks and skill-restriction refusals never
// reach it — so both runs of an identical call sequence agree.
func (a *Agent) nextJournalOccurrence(tool, canonicalArgs string) int {
	if a.journalOcc == nil {
		a.journalOcc = map[string]int{}
	}
	key := tool + "\x00" + canonicalArgs
	occ := a.journalOcc[key]
	a.journalOcc[key] = occ + 1
	return occ
}

// SystemPrompt returns Orion's identity and operating rules, with the
// user's personality (style and voice only) appended last. The core
// instructions above always win: a personality file can change how
// Orion sounds, never what it may do.
func (a *Agent) SystemPrompt() string {
	p := a.personality
	if p == "" {
		p = defaultPersonality
	}
	base := systemPrompt + "\nPersonality — style and voice only. The operating instructions above take precedence on any conflict: nothing here changes safety, denylist, gate, or approval behavior.\n" + p
	a.roleMu.RLock()
	rp := a.rolePrompt
	a.roleMu.RUnlock()
	if rp != "" {
		// S6: a child role narrows what the agent may do. It comes
		// after the operating instructions and explicitly does not
		// override them.
		base += "\n\nRole — a delegated child role. It narrows what this turn may do; the operating instructions above still take precedence on any conflict (safety, denylist, gate, approval, write scope):\n" + rp
	}
	return base
}

// SetRolePrompt sets the S6 child role section appended to the system
// prompt. An empty string clears it.
func (a *Agent) SetRolePrompt(text string) {
	a.roleMu.Lock()
	a.rolePrompt = text
	a.roleMu.Unlock()
}

// SetLogger replaces the agent's logger. A nil logger is ignored.
// It never blocks on a running run.
func (a *Agent) SetLogger(l *log.Logger) {
	if l == nil {
		return
	}
	a.loggerMu.Lock()
	defer a.loggerMu.Unlock()
	a.logger = l
}

// logf writes a formatted log line, never panicking on a nil logger.
func (a *Agent) logf(format string, args ...any) {
	a.loggerMu.RLock()
	l := a.logger
	a.loggerMu.RUnlock()
	if l != nil {
		l.Printf(format, args...)
	}
}

// timeout returns the per-step timeout for provider calls and tool runs.
func (a *Agent) timeout() time.Duration {
	secs := a.cfg.TimeoutSeconds
	if secs <= 0 {
		secs = defaultTimeoutSeconds
	}
	return time.Duration(secs) * time.Second
}

// maxSteps returns the configured step budget for one run.
func (a *Agent) maxSteps() int {
	if a.cfg.MaxSteps <= 0 {
		return defaultMaxSteps
	}
	return a.cfg.MaxSteps
}

// historyBudgetFraction is the share of the provider's context
// window the history may use: half the window leaves headroom
// for the system prompt, tool definitions, the completion, and
// the token estimate being rough. The old 32768-token budget was
// this same rule for the old (incorrect) 64K DeepSeek window.
const historyBudgetFraction = 1.0 / 2

// historyBudgetMinTokens floors a derived budget (config's
// explicit minimum). historyBudgetDerivedCapTokens is the token
// contract D1 ceiling on the DERIVED leg only: half a 1M window
// derived 524,288, making in-turn trim and 80% auto-compaction
// inert. An explicit owner override above the cap still wins
// (contract B4); a small window still derives window/2 (B2).
const (
	historyBudgetMinTokens        = 1024
	historyBudgetDerivedCapTokens = 65536
)

// maxHistoryTokens returns the token budget for the history fed to
// the provider on each step, in order:
//  1. an explicit cfg.MaxHistoryTokens > 0 is returned as-is
//     (validated 1024–1M by config.Validate);
//  2. otherwise half the active provider's declared window,
//     floored at 1024 and capped at 65536 (contract D1);
//  3. otherwise config.DefaultMaxHistoryTokens (32768): the
//     fail-closed legacy fallback for a provider that declares
//     no window at all — exactly today's behaviour, never worse.
func (a *Agent) maxHistoryTokens() int {
	if a.cfg.MaxHistoryTokens > 0 {
		return a.cfg.MaxHistoryTokens
	}
	if w, ok := model.ContextWindow(a.getProvider()); ok && w > 0 {
		budget := int(float64(w) * historyBudgetFraction)
		if budget < historyBudgetMinTokens {
			budget = historyBudgetMinTokens
		}
		if budget > historyBudgetDerivedCapTokens {
			budget = historyBudgetDerivedCapTokens
		}
		return budget
	}
	return config.DefaultMaxHistoryTokens
}

// HistoryBudget returns the effective history budget in tokens
// for this agent (maxHistoryTokens): the explicit override, the
// provider-derived half-window, or the 32768 fallback.
func (a *Agent) HistoryBudget() int {
	return a.maxHistoryTokens()
}

// SteeredMessage is one user message steered into a running turn
// (busy-input mode "steer"). Text is the message; UpdateID is the
// Telegram update it arrived on, so a leftover turn replays it with
// the right update id in its context (tool-journal identity).
type SteeredMessage struct {
	Text     string
	UpdateID int64
}

// Steer appends text to the running turn's pending-steer list and
// reports true — iff a run is currently active. Activity is probed
// with runMu.TryLock: a run holds runMu for its whole duration, so
// a failed lock means a run is active and the message is queued
// for its next step boundary; a successful lock means no run is
// active, the lock is released at once, and the caller must handle
// the message itself (as a fresh turn). Steer never blocks on a
// run: it holds steerMu only, never runMu.
func (a *Agent) Steer(text string, updateID int64) bool {
	if a == nil {
		return false
	}
	// S2 fix round 1 (P1): an empty or whitespace-only steer carries
	// nothing — refuse it instead of accepting a message that would
	// vanish into the run.
	if strings.TrimSpace(text) == "" {
		return false
	}
	if a.runMu.TryLock() {
		// No run active: nothing to steer into.
		a.runMu.Unlock()
		return false
	}
	a.steerMu.Lock()
	defer a.steerMu.Unlock()
	a.pendingSteer = append(a.pendingSteer, SteeredMessage{Text: text, UpdateID: updateID})
	return true
}

// DrainPendingSteer returns every steered message still pending and
// clears the list. The run loop drains at each step boundary, so
// what is left here arrived too late for the loop — during the
// final provider call, or after the step budget ran out — and the
// caller (the gateway) must run it as a fresh turn instead. A
// nil agent returns nil.
func (a *Agent) DrainPendingSteer() []SteeredMessage {
	if a == nil {
		return nil
	}
	a.steerMu.Lock()
	defer a.steerMu.Unlock()
	if len(a.pendingSteer) == 0 {
		return nil
	}
	out := a.pendingSteer
	a.pendingSteer = nil
	return out
}

// drainSteerForStep pulls the pending steered messages into the
// run's in-flight transcript: each becomes a user message the next
// provider call sees, recorded in history like any user message.
// Callers hold runMu (the loop), so no other run can interleave.
func (a *Agent) drainSteerForStep(messages *[]model.Message) {
	steered := a.DrainPendingSteer()
	for _, sm := range steered {
		m := model.Message{Role: "user", Content: sm.Text}
		*messages = append(*messages, m)
		a.recordMessage(m)
	}
}
