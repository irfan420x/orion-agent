package core

import (
	"time"

	"github.com/irfan/orion/internal/model"
)

type EventKind string

const (
	EventStepStarted      EventKind = "step_started"
	EventToolCallStarted  EventKind = "tool_call_started"
	EventToolCallFinished EventKind = "tool_call_finished"
	EventTurnFinished     EventKind = "turn_finished"
	// EventCompactionWarning fires when history pressure enters
	// the warning band (compaction approaching), when a
	// compaction fails, and when the circuit breaker trips or is
	// hit while tripped (Err set on the last two). Handlers must
	// treat it as informational: the turn continues either way.
	EventCompactionWarning EventKind = "compaction_warning"
	// EventAutoCompacted fires after a successful auto-compaction.
	EventAutoCompacted EventKind = "auto_compacted"
	// EventTextDelta carries one streamed content chunk of the
	// current provider step (Text field). It fires only on a
	// streaming run (RunStreamWithEventHandlerWithImages via
	// internal/app): the app layer converts each provider chunk
	// into this event so a channel that renders progress (the
	// Telegram gateway's progressive reply edits, P2-3) receives
	// text and tool events on the one emit channel, in order.
	// Deltas are per-step: text from a step that ends in tool
	// calls is the model's preamble, and the next step's deltas
	// start a fresh text (EventStepStarted marks the boundary).
	EventTextDelta EventKind = "text_delta"
	// EventDirectEscape1343 fires exactly once when a
	// greet1341 direct (tool-free) turn escapes to the
	// normal tool lane: the sentinel, a dropped
	// skill/tool_search detour batch, or a real tool call
	// on the direct step. A direct answer never fires it.
	// Surfaces that suppressed detach for the direct shape
	// (messaging) arm their detach window on this event,
	// so escaped slow work still gets its one background
	// ack while a slow direct answer gets none.
	EventDirectEscape1343 EventKind = "direct_escape"
)

// ServingUsageBucket is one (provider, serving model) slice of a
// turn's usage: the summed usage of every step that provider
// served under that model. Model is the provider-reported serving
// model when the step reported one, else the provider's
// configured model.
type ServingUsageBucket struct {
	Provider string
	Model    string
	Usage    model.Usage
}

// ProgressEvent is one step of an agent turn, emitted synchronously on the
// goroutine running the turn. Handlers MUST be fast and non-blocking and
// MUST NOT call back into the Agent (no Run/RunStream/Shutdown from a
// handler): the loop holds runMu while emitting.
type ProgressEvent struct {
	// Diagnostic contains only fixed local classifications, never tool output.
	Diagnostic ToolDiagnostic `json:"-"`
	Kind       EventKind
	// Step is the 1-based provider step number within the turn.
	Step int
	// ToolName and Arguments describe the tool call (tool events only).
	// Arguments is the raw JSON arguments string, exactly as the model sent it.
	ToolName  string
	Arguments string
	// Text is the streamed content chunk (EventTextDelta only).
	Text string
	// Child marks a tool event forwarded from a subagent child into
	// the parent turn's progress feed (card-UX fix): the parent
	// terminal card renders it as collapsed child activity inside
	// the ONE parent card — a child never gets a card of its own.
	// Only tool started/finished events are ever forwarded; child
	// text/step/turn events never reach the parent feed.
	Child bool
	// Duration is set on ToolCallFinished (wall time of that tool run) and
	// on TurnFinished (wall time of the whole turn).
	Duration time.Duration
	// Err is set when the tool run failed (ToolCallFinished) or the turn
	// ended in error (TurnFinished). For a tool call it is derived from
	// the typed failure signal (preparedToolCall.failed / gateDenied),
	// never from result text: a success whose content starts with
	// "Error" has no Err, and an in-band failure whose payload does
	// not start with "Error" does.
	Err error
	// Usage is the accumulated provider usage for the turn so far; set on
	// every event after the first provider call, final on TurnFinished.
	Usage model.Usage
	// MemoriesUsed is the count of typed memories injected this turn
	// (recall v2); set on TurnFinished only. Callers copy it into
	// TurnStats for display (e.g. the Telegram footer).
	MemoriesUsed int
	// SubagentTokens is the subagent tokens consumed by this turn
	// (results the parent fetched); set on TurnFinished only, and
	// already included in Usage.TotalTokens. Callers copy it into
	// TurnStats so the footer can break it out instead of silently
	// folding delegated work into the parent's total.
	SubagentTokens int
	// ToolCalls is the number of tool calls the agent executed
	// (or attempted) this turn; GateDeniedCalls is how many of
	// them the permission gate denied before they ran. Both are
	// set on TurnFinished only. Callers copy them into
	// TurnStats: a scheduled turn in which EVERY tool call was
	// gate-denied accomplished nothing, so the scheduler counts
	// it toward the job's failure/backoff accounting (F-C8)
	// instead of recording "ok".
	ToolCalls       int
	GateDeniedCalls int
	// ToolErrors counts tool calls that failed by the typed
	// signal (execution error, prepare refusal, or an in-band
	// Failed result such as a failed subagent child), excluding
	// gate denials, which GateDeniedCalls already counts. Never
	// derived from result text. Set on TurnFinished only.
	// M-G1: with ToolCalls/GateDeniedCalls it lets the turn log
	// record the first-error category, so a turn that recovered
	// from a tool failure is distinguishable from a clean turn.
	ToolErrors int
	// ServingProvider / ServingModel name the provider and model
	// that answered the turn's final step (set on TurnFinished
	// only). They differ from the provider the turn STARTED on
	// when a mid-turn failover happened: the footer and the
	// budget must charge the provider that actually served the
	// turn, not the one that failed. Without a failover they are
	// the turn's provider/model, exactly as before. A final leg
	// that reports no serving model names its own configured
	// model — never a previous leg's reported model (P2-3).
	ServingProvider string
	ServingModel    string
	// ServingUsage attributes the turn's usage per (provider,
	// serving model) step bucket, in first-served order (set on
	// TurnFinished only). On a multi-step auto/or-free turn each
	// call may be served by a different concrete model; budgets
	// record each bucket under its own model so earlier steps
	// are never priced at the last step's rate (P2-3). The
	// buckets partition the provider-call usage; subagent and
	// side-channel tokens ride only on Usage's total.
	ServingUsage []ServingUsageBucket
	// ServingModels lists the distinct serving models in step
	// order (set on TurnFinished only), for the footer/log to
	// name every model that served the turn.
	ServingModels []string
	// FallbackHops records every provider switch inside the turn
	// (set on TurnFinished only; empty when the turn never
	// switched). Each hop names the failed provider, the provider
	// that took over, and the failure class.
	FallbackHops []model.FallbackHop
	// ProviderUsage attributes the turn's reported usage per
	// provider (set on TurnFinished only; a provider whose calls
	// all failed reports nothing, so it has no entry). The
	// values sum to Usage. Callers that meter per (provider,
	// model) — the per-chat daily budget — record each bucket
	// under its own provider instead of lumping the whole turn
	// on the serving provider.
	ProviderUsage map[string]model.Usage
	// UsageSource / EstimatedTokens / UsageDelta are the M-F10
	// reconciliation (set on TurnFinished only): where the
	// turn's counts came from (provider-reported, estimated
	// fallback, or mixed), the CountTokens heuristic total for
	// the same calls, and provider-minus-estimated delta
	// (subagent tokens excluded; 0 when no estimate was kept).
	// Budgets charge the provider numbers; the delta is how far
	// the heuristic would have been off.
	UsageSource     string
	EstimatedTokens int
	UsageDelta      int
	// SideTokens is the side-channel part of Usage (set on
	// TurnFinished only; already included in Usage, never
	// additional): provider calls outside the main loop — the
	// memory selector, auto-compaction, background extraction,
	// /compress. M-H1: without this breakout the side-call share
	// is indistinguishable in the turn log, so cost intelligence
	// would have to guess it. Callers copy it into TurnStats for
	// the log's side= tag.
	SideTokens int
	// EstPromptTokens / SoftStepBudget are the M-H7
	// pre-turn plan (set on TurnFinished only): the estimated
	// first-step prompt size (context + tool catalogue, labelled
	// an estimate wherever shown) and the soft step budget the
	// turn ran under. Callers copy them into TurnStats for the
	// footer and the log's est_prompt=/soft_steps= tags, so
	// estimate error and the expensive-turn tail are measurable
	// on aggregate. Zero means unknown/disabled: no plan was
	// computed (a turn that failed before its messages were
	// built), or the soft budget is off / at-or-past max_steps.
	// Zero values are omitted from the log tags, never logged
	// present-but-zero (fix round 1, F7).
	EstPromptTokens int
	SoftStepBudget  int
	// Turn-log instrumentation (set on TurnFinished only, pure
	// observability for token-cut sizing): HistoryTokens is the
	// CountTokens estimate of the repaired recent-history window
	// sent at turn start (hist_tok — fill against the window
	// budget); RecallItems counts recall items injected (v1 +
	// typed v2; MemoriesUsed remains the typed-only count);
	// RevealedTools is the session revealed-set size at turn end;
	// ToolResultBytes/ToolResultMaxBytes sum/max the
	// model-visible text bytes of every tool result appended
	// this turn (refusals and cancellations included — they are
	// re-sent too); ToolCapHits counts success results the
	// registry cap truncated (typed tools.ToolResult.Truncated,
	// never text-sniffed; a tool self-capping below the registry
	// cap does not count). Callers copy them into TurnStats for
	// the log tags `orion stats cost` aggregates.
	HistoryTokens      int
	RecallItems        int
	RevealedTools      int
	ToolResultBytes    int
	ToolResultMaxBytes int
	ToolCapHits        int
	// ToolBytesSaved is the P1 aggregate-budget saving: full
	// tool-result bytes kept out of the prompt this turn by
	// the per-step/per-turn budget (persisted to disk and
	// previewed instead). TurnFinished only.
	ToolBytesSaved int
	// FirstCall carries the first successful main-loop response
	// (set on TurnFinished only; see FirstCallStats). Callers
	// copy it into TurnStats for the journal's fc_* tags.
	FirstCall FirstCallStats
}

// FirstCallStats is the first successful main-loop provider
// response of a turn (token-remainder slice A): the values turn
// aggregation otherwise discards, journalled as fc_* tags so D4
// cache measurement and leg-4 P_head = fc_prompt - fc_hist_tok
// are computable from the turn log. Present is false when no
// provider call succeeded — the journal then omits the tags
// (absence = unknown, never present-but-zero). Model is the
// provider-REPORTED serving model only, never the configured
// fallback: empty means unreported (journal fc_model=unreported)
// and the turn is ineligible for same-model claims. Provider is
// the route that served the first call, which a mid-turn
// failover makes different from the turn's final provider.
// HistoryTokens (fc_hist_tok) estimates the history portion
// actually sent on that call — stored recent window plus the
// current user unit, excluding system prompt, skill catalogue,
// recall sections and tool schemas — unlike hist_tok, which
// excludes the current user unit.
type FirstCallStats struct {
	Present        bool
	PromptTokens   int
	CacheHitTokens int
	CacheReported  bool
	HistoryTokens  int
	Provider       string
	Model          string
}

// EventHandler receives ProgressEvents from an Agent run.
type EventHandler func(ev ProgressEvent)

// TurnStats summarises one finished turn for display.
type TurnStats struct {
	Provider string
	Model    string
	Tokens   int // total tokens (Usage.TotalTokens from TurnFinished)
	// PromptTokens / CompletionTokens are the provider-reported
	// split behind Tokens (zero when the provider reported no
	// usage). They exist so the USD estimate can price the turn
	// exactly instead of guessing from the total.
	PromptTokens     int
	CompletionTokens int
	// SubagentTokens is the part of Tokens that came from subagent
	// results the parent consumed this turn (already included in
	// Tokens, never additional). The footer breaks it out so the
	// number honestly shows delegated work.
	SubagentTokens int
	// SideTokens is the side-channel part of Tokens (memory
	// selector, extraction, compaction; already included in
	// Tokens, never additional), copied from the TurnFinished
	// event. The turn log tags it side= (M-H1) so
	// `orion stats cost` can measure the side-call share.
	SideTokens int
	// CacheHitTokens is the part of PromptTokens the provider
	// reported serving from its prompt cache this turn (inside
	// PromptTokens, never additional). CacheReported says the
	// provider actually reported a cache split: a zero hit with
	// CacheReported false means "unknown", never "no cache hit".
	// The footer breaks the hit out when reported and non-zero,
	// so a cached turn reads "prompt X, Y cached" instead of
	// hiding the saving inside the total.
	CacheHitTokens int
	CacheReported  bool
	// CacheCoveredPromptTokens is the covered denominator behind
	// CacheHitTokens (F5): prompt from calls that reported a
	// split. Zero with CacheReported true means unknown rate.
	CacheCoveredPromptTokens int
	CachePromptTokens        int
	Steps                    int // last step number
	Duration                 time.Duration
	// MemoriesUsed counts the typed memories injected this turn
	// (recall v2). Populated from the TurnFinished event's
	// MemoriesUsed by the caller that builds the TurnStats
	// (internal/app HandleStream); zero when none were used.
	MemoriesUsed int
	// ToolCalls counts the tool calls the agent attempted this
	// turn; GateDeniedCalls counts how many of them the
	// permission gate denied before they ran. Populated from the
	// TurnFinished event by the caller that builds the TurnStats
	// (internal/app HandleStream). A scheduled turn with
	// ToolCalls > 0 and GateDeniedCalls == ToolCalls had every
	// tool call denied, so the scheduler counts it as a job
	// failure (F-C8) instead of recording "ok".
	ToolCalls       int
	GateDeniedCalls int
	// ToolErrors counts tool calls that ran and failed this turn
	// (gate denials excluded; see ProgressEvent.ToolErrors).
	ToolErrors int
	// FallbackHops records every provider switch inside the turn
	// (copied from the TurnFinished event; empty when the turn
	// never switched).
	FallbackHops []model.FallbackHop
	// ProviderUsage attributes the turn's reported usage per
	// provider (copied from the TurnFinished event). Callers
	// that meter per (provider, model) record each bucket under
	// its own provider.
	ProviderUsage map[string]model.Usage
	// ServingUsage / ServingModels: per-(provider, serving
	// model) step buckets and the distinct serving models in
	// step order (copied from TurnFinished; see ProgressEvent).
	// The budget records ServingUsage buckets so each step is
	// priced at its own serving model's rate; the footer and
	// turn log list ServingModels.
	ServingUsage  []ServingUsageBucket
	ServingModels []string
	// UsageSource / EstimatedTokens / UsageDelta: the M-F10
	// reconciliation copied from TurnFinished (see
	// ProgressEvent). The footer marks estimated counts, the
	// turn log prints all three.
	UsageSource     string
	EstimatedTokens int
	UsageDelta      int
	// TrustState / SandboxOn / RedactionOn carry the trust state
	// (M-G5) for the turn log's sandbox=/redaction= tags: the
	// reply footer shows tokens + cache hit, plus the routed
	// model on custom aggregator turns, so the safety
	// core's state is auditable in the log instead. Stamped by
	// internal/app from the effective config after the turn
	// (config footer_trust_state, nil = on). Redaction has no
	// off switch in the codebase (security.RedactSecrets is
	// unconditional), so RedactionOn is stamped true.
	// EstPromptTokens / SoftStepBudget: the M-H7 pre-turn
	// plan copied from TurnFinished (see ProgressEvent), for the
	// turn log's est_prompt=/soft_steps= tags. SoftStepBudget is
	// the EFFECTIVE budget (tool-heavy escalation applied, D).
	EstPromptTokens int
	SoftStepBudget  int
	// Turn-log instrumentation copied from TurnFinished (see
	// ProgressEvent): logged as hist_tok=/recall=/revealed=/
	// tool_bytes=/tool_max=/cap_hits=, always present on new
	// lines so a measured zero is distinct from a legacy line
	// without the tags.
	HistoryTokens      int
	RecallItems        int
	RevealedTools      int
	ToolResultBytes    int
	ToolResultMaxBytes int
	ToolCapHits        int
	// ToolBytesSaved copied from TurnFinished (P1 budget
	// saving), logged as bytes_saved=.
	ToolBytesSaved int
	// FirstCall copied from TurnFinished (see FirstCallStats),
	// logged as the fc_* journal tags when Present.
	FirstCall  FirstCallStats
	TrustState bool
	SandboxOn  bool
	// SandboxUnavailable: sandbox enabled in config but the host
	// probe failed (M-G5 fix round 1, P3) — the turn log must say
	// sandbox=unavailable, not claim "on" for a mechanism that
	// cannot run. Only meaningful when SandboxOn is true.
	SandboxUnavailable bool
	RedactionOn        bool
}

// EventHandler returns the agent's current progress-event handler, or
// nil when none is set. It exists so callers that install a temporary
// handler for one run (app.HandleStream) can save the previous handler
// and restore it afterwards instead of clearing a handler they did
// not install.
func (a *Agent) EventHandler() EventHandler {
	a.eventHandlerMu.RLock()
	defer a.eventHandlerMu.RUnlock()
	return a.eventHandler
}

// SetEventHandler replaces the agent's progress-event handler. A nil
// handler clears it (events are then not emitted at all). It never
// blocks on a running run: the handler is read under eventHandlerMu
// at each emission, so a run in flight may or may not observe a
// handler set mid-run, but it never deadlocks and never races.
//
// Prefer RunWithEventHandler for per-run handlers: SetEventHandler
// is agent-wide, so two concurrent runs on one Agent race on it
// (Audit 4 B P1-2). SetEventHandler stays for callers that own the
// Agent outright (e.g. a subagent child, one run per Agent).
func (a *Agent) SetEventHandler(h EventHandler) {
	a.eventHandlerMu.Lock()
	defer a.eventHandlerMu.Unlock()
	a.eventHandler = h
}

// setRunHandler installs (or clears, with nil) the per-run handler
// for the run currently holding runMu. Called only from run().
func (a *Agent) setRunHandler(h EventHandler) {
	a.runHandlerMu.Lock()
	defer a.runHandlerMu.Unlock()
	a.runHandler = h
}

// emit delivers one ProgressEvent to the current handler, if any. It
// no-ops when no handler is set, so a run without a handler behaves
// exactly as before with no added overhead beyond one RWMutex read.
// A panicking handler is recovered and logged via a.logf; it must
// never crash the loop. emit is called while runMu is held — that is
// intended, and handlers must not call back into the Agent.
//
// Handler precedence: a per-run handler (RunWithEventHandler) wins
// over the agent-wide handler for that run, so concurrent runs on
// one Agent each get exactly their own events.
func (a *Agent) emit(ev ProgressEvent) {
	a.runHandlerMu.RLock()
	h := a.runHandler
	a.runHandlerMu.RUnlock()
	if h == nil {
		a.eventHandlerMu.RLock()
		h = a.eventHandler
		a.eventHandlerMu.RUnlock()
	}
	if h == nil {
		return
	}
	defer func() {
		if r := recover(); r != nil {
			a.logf("event handler panicked: %v", r)
		}
	}()
	h(ev)
}
