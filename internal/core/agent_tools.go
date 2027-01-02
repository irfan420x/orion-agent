package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/irfan/orion/internal/browserargs"
	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/permissions"
	"github.com/irfan/orion/internal/security"
	"github.com/irfan/orion/internal/tools"
)

// executeTool runs one tool call and reports whether the
// permission gate denied it. Arguments must be a JSON object string;
// invalid JSON and tool failures are returned as error text so the caller
// can feed them back to the model instead of aborting the loop.
//
// The second return value is the TYPED gate-denial signal: it is true
// only when the gate branch below actually denied the call, and false
// for every other outcome — including a tool that RAN and returned
// content that happens to start with the denial text. The run loop
// counts these per turn for TurnStats (F-C8); it must never sniff the
// result string for a denial, because file_read and web_fetch return
// file/page content verbatim, so a genuine success whose content
// starts with "Error: permission denied for tool ..." would be
// miscounted as a denial and could disable a scheduled job. The
// result string itself is unchanged: the model still sees the exact
// denial text (and the exact tool content) as before.
//
// Re-delivery dedup (F-A9-1): when the turn carries a Telegram update
// id (see WithUpdateID) and a journal is installed, a call the killed
// run already executed is replayed from the journal instead of
// re-executed — the lookup sits after the gate and the PreToolUse
// hooks (a denied or blocked call never ran, so it is re-decided on
// every delivery, never replayed) and before anything executes. A
// call that executes is recorded durably before its result is
// returned. Subagent lifecycle tools and the "skill" tool are
// excluded (see journalExcludedTools): subagent results reference
// in-process Manager state that does not survive a restart, and a
// skill invoke's effect is agent-loop activation state — replaying
// it would never fire setActiveSkill, so the skill restriction
// would drop on a re-delivered turn (F-A10-1).
// executeTool is the text-only view of executeToolResult, for
// callers (and tests) that only need the result text. The second
// return value is the gate-denial signal (see executeToolResult):
// it is true only when the permission gate denied the call.
func (a *Agent) executeTool(ctx context.Context, tc model.ToolCall) (string, bool) {
	res, denied := a.executeToolResult(ctx, tc)
	return res.Text, denied
}

// executeToolResult runs one tool call and returns its full result,
// text plus images, and whether the permission gate denied the
// call. The journal stores and replays text only (a
// replayed screenshot returns its JSON summary without the image —
// the file it names still exists on disk); a re-delivered
// screenshot is re-captured instead, because a stale image is worse
// than a fresh one (see journalExcludedTools).
//
// It is prepare + execute + post-hooks for a single call; the
// batch path (parallel_tools.go, M-H3) runs the same phases with
// prepare sequential in call order and execute concurrent.
func (a *Agent) executeToolResult(ctx context.Context, tc model.ToolCall) (tools.ToolResult, bool) {
	prepared := a.prepareToolCall(ctx, tc)
	if !prepared.done {
		a.executePreparedToolCall(ctx, prepared)
	}
	if prepared.executed {
		a.postToolHooks(permissions.TransferEgressIdentity(prepared.approvedCtx, ctx), prepared.tc.Name, prepared.args, prepared.result.Text)
	}
	// Preserve the typed failure flag on the returned result:
	// prepared.failed is the counter's signal (prepare refusal,
	// execution error, in-band Failed, journal replay), and
	// single-call callers must see the same signal — the result
	// text alone does not carry it.
	res := prepared.result
	res.Failed = res.Failed || prepared.failed
	return res, prepared.gateDenied
}

// preparedToolCall is one tool call after the decision phase
// (prepareToolCall): either done with a final result (invalid
// arguments, gate denial, hook block, journal replay, skill/plan
// refusal, fetch-budget refusal) or ready to execute. tc.Name is
// the folded name; eventName keeps the model's spelling for
// progress events, matching the started event.
type preparedToolCall struct {
	diagnostic ToolDiagnostic
	tc         model.ToolCall
	eventName  string
	args       json.RawMessage
	result     tools.ToolResult
	gateDenied bool
	// gateDenialSource is the gate's typed decision source when
	// gateDenied (networkdenial.go): prompt/prompt-never is an
	// owner decline, prompt-failed means nobody was
	// asked. gateDenialReason is the raw gate reason, for the
	// terminal denial notice. Never sniffed from result text.
	gateDenialSource string
	gateDenialReason string
	// failed is the typed tool-failure signal for turn outcome
	// counting (tool_errors): set by prepare refusals (invalid
	// arguments, hook block, skill/plan refusal), by an execution
	// error, by an in-band Failed result (failed subagent child),
	// and by journal replay of a recorded failure. Gate denials
	// set gateDenied instead, never failed. Counting must use
	// this flag, never sniff result text for an "Error" prefix:
	// success content can start with "Error" and in-band
	// failures do not.
	failed bool
	// loopRefused marks a P2 fail-loop refusal: typed failed,
	// never executed, and not itself recorded as another
	// identical failure.
	loopRefused bool
	// deduped marks a round-221 identical-success stub: not
	// executed, not a failure, and not recorded as an outcome
	// (recording it as a success would re-arm itself; the
	// original success already armed the dedup).
	deduped bool
	// navDedupStub marks an r400 repeat-plain-navigate dedup
	// stub (browsernavdedup400b.go): deduped bookkeeping, and
	// the batch is not charged as a simple-browser step.
	navDedupStub bool
	// loopCounted marks a graceful refusal that is NOT a tool
	// failure for outcome counting (failed stays false, no
	// tool_errors increment) but must still count toward the
	// P2 fail-loop guard: the web_fetch budget refusal. Without
	// it finalisation recorded the refusal as a success, which
	// deleted the identical-failure count — an identical fetch
	// repeated after the budget was exhausted looped to
	// max_steps, and a refusal reset an already-armed count.
	loopCounted bool
	// unknownTool593 marks a never-executed unknown-tool
	// failure (typed ToolError kind "unknown_tool" at
	// execution, never result-text sniffing) for the r593
	// unknown-call breaker fold at finalisation.
	unknownTool593 bool
	// invalidArgs594 marks a never-executed schema-invalid
	// failure (typed ToolError kind "invalid_args" with a
	// valid JSON-object argument set, never result-text
	// sniffing) for the r594 invalid-args breaker fold at
	// finalisation. Non-JSON-object arguments stay r592's.
	invalidArgs594 bool
	// denied596 marks a never-executed policy-denied failure
	// (typed ToolError kind "denied" at execution, never
	// result-text sniffing) for the r596 denied-call breaker
	// fold at finalisation. Owner gate denial (gateDenied)
	// is a separate prepare-phase path and never sets this.
	denied596 bool
	done      bool
	executed  bool
	// approvedCtx is the ctx Gate.Check returned (D6): ctx plus
	// the bound egress identity for an approved detected form.
	// Prepare-phase hooks/journal run under it directly; the
	// execution phase transfers the identity value into its own
	// ctx (the decision ctx may already be cancelled by then —
	// parallel_tools.go), and post-tool hooks likewise. Nil when
	// no gate ran.
	approvedCtx context.Context
	journal     *ToolJournal
	journalUID  int64
	// journalTask is the task identity scoping this call's
	// journal record/replay (taskid859); invalid = legacy
	// unscoped (entrypoint minted no identity).
	journalTask TaskIdentity
	journalArg  string
	journalOcc  int
}

// prepareToolCall is the decision phase of a tool call: argument
// parse, permission gate, PreToolUse hooks, journal lookup, and
// the skill/plan restrictions — everything that must be decided
// in call order before any sibling executes (M-H3). It never
// executes the tool itself.
func (a *Agent) prepareToolCall(ctx context.Context, tc model.ToolCall) *preparedToolCall {
	p := &preparedToolCall{tc: tc, eventName: tc.Name}
	// Fold the model-supplied name ONCE, at entry (fix round 1,
	// P1): the registry folds via permissions.NormalizeToolName,
	// so "SKILL" executes the real skill tool — but the exact-name
	// dispatch below (skill activation, tool_search reveal,
	// journal exclusion, skill restriction) keyed on the raw name,
	// so a folded spelling invoked a skill without activating its
	// restriction, searched without revealing, and journalled
	// "INPUT" for replay. The folded name is the identity for the
	// gate, hooks, journal, dispatch, and every echo from here.
	tc.Name = permissions.NormalizeToolName(tc.Name)
	p.tc = tc
	browsing, _ := ctx.Value(browserTurnKey{}).(browserTurn)
	if browsing.blocked(tc.Name) {
		p.done, p.failed = true, true
		p.result = tools.ToolResult{Text: "This browser is excluded for this request. Do not retry.", Failed: true}
		return p
	}
	if ctx.Value(liveRouteKey{}) == true && !isLiveAction(tc.Name) {
		p.done, p.failed = true, true
		p.result = tools.ToolResult{Text: "This task is bound to Orion Live. Use the offered Live actions or report that the session is unavailable."}
		return p
	}
	// sanitiseReason routes a registry-bypassing error exit's
	// untrusted text (hook output, gate denial reason, skill/plan
	// stored-state text, the argument echo) through the same
	// shared sanitise path as a tool error (M-G2): redacted,
	// marker-neutralised, capped, delimited. The framework prefix
	// stays outside the delimiters; only the untrusted part is
	// bracketed. Logs keep the plain reason. overhead is the byte
	// cost of that prefix/suffix: it is reserved against the cap
	// so the TOTAL model-visible text fits the agent cap, not
	// just the delimited body (fix round 1, P2-1).
	sanitiseReason := func(source, text string, overhead int) string {
		capBytes := a.toolResultCapBytes()
		budget := capBytes - overhead
		if budget < 1 {
			budget = 1
		}
		return tools.SanitiseExternalText(source, text, budget)
	}
	// boundedName is the name as echoed in framework prefixes:
	// folded above, but still arbitrary-length model text on an
	// unknown-tool exit, so bounded/redacted/neutralised.
	boundedName := tools.BoundEchoedName(tc.Name)
	args, ok := parseToolArguments(tc)
	if !ok {
		// F17: specific bounded correction, no echo of the raw
		// arguments (they can carry sensitive values) in the
		// result or the log. The r592 breaker bounds repeats.
		p.diagnostic = invalidProposalDiagnostic()
		a.logf("tool %q: proposal rejected at validation (malformed_arguments); correction returned to model", boundedName)
		p.result = tools.ToolResult{Text: fmt.Sprintf("Error: invalid proposal for tool %q (malformed_arguments): arguments must be a JSON object. Correct the proposal and resend it with JSON-object arguments; do not repeat it unchanged.", boundedName)}
		p.failed = true
		p.done = true
		return p
	}
	constrained, err := browsing.constrain(tc.Name, args)
	if err != nil {
		p.done, p.failed = true, true
		p.result = tools.ToolResult{Text: err.Error(), Failed: true}
		return p
	}
	args = constrained
	p.args = args
	if browsing.mode != "" && isLiveAction(tc.Name) {
		tc.Arguments = string(args)
		p.tc = tc
	}
	// F17 single validation seam (proposal17.go): identity,
	// schema, browser origin and skill restriction are decided
	// BEFORE the permission gate, so approval is only asked for
	// a proposal that can execute exactly as proposed. A
	// rejection is a specific correction result; the typed
	// flags feed the existing bounded-retry breakers (r593
	// unknown tool, r594 schema-invalid). Nothing here mutates
	// the name or arguments the gate and execution will see.
	if verr := a.validateProposal17(tc, args); verr != nil {
		a.logf("tool %q: proposal rejected at validation (%s); correction returned to model", boundedName, verr.class)
		p.unknownTool593 = verr.unknownTool
		p.invalidArgs594 = verr.invalidArgs
		if verr.class == "origin_mismatch" {
			p.diagnostic = ToolDiagnostic{"browser.origin_mismatch", "preflight", "none", "Stay on the approved origin."}
		} else if verr.invalidArgs {
			p.diagnostic = invalidProposalDiagnostic()
		}
		p.failed = true
		p.done = true
		if verr.class == "skill_restricted" {
			// Preserve the pre-F17 skill-refusal wording and
			// its M-I4 friction counter; only the decision
			// point moved, before approval.
			if active, ok := a.activeSkillState(); ok {
				if store := a.skillStatsStore(); store != nil {
					a.recordSkillStat("blocked", store.RecordBlocked(active.name))
				}
			}
			prefix := fmt.Sprintf("Error: tool %q is not allowed while a skill is active: ", boundedName)
			suffix := ". End the skill with the skill tool (action \"end\") or use an allowed tool."
			p.result = tools.ToolResult{Text: prefix + sanitiseReason("skill", verr.detail, len(prefix)+len(suffix)) + suffix}
			return p
		}
		prefix := fmt.Sprintf("Error: invalid proposal for tool %q (%s): ", boundedName, verr.class)
		suffix := ". Correct the proposal and resend it; do not repeat it unchanged."
		p.result = tools.ToolResult{Text: prefix + sanitiseReason(tc.Name, verr.detail, len(prefix)+len(suffix)) + suffix}
		return p
	}
	// Permission/confirmation gate (P1-O2): consulted before the
	// registry runs anything. A denial is returned as error text
	// for the model — the loop continues, the model is told not to
	// retry the same call (system prompt), and nothing crashes.
	// The gate never runs for ungated agents (nil gate), and
	// it can never approve a denylisted command (the gate checks
	// the denylist itself, and the registry enforces it again
	// underneath).
	// Tool-less turn (M-J3 fix1 P1): enforced here, independent of
	// whether a gate is installed, so a watcher turn can never run
	// a tool — safe class included — on poisoned search content.
	if permissions.ToolLessFrom(ctx) {
		prefix := fmt.Sprintf("Error: permission denied for tool %q: ", boundedName)
		reason := "denied: tool-less watcher turn — no tool can run; reply with text only"
		p.result = tools.ToolResult{Text: prefix + sanitiseReason("permission gate", reason, len(prefix))}
		p.gateDenied = true
		// r600: an unclassified (hallucinated) name counts
		// toward the r593 unknown-call breaker even though
		// it never reaches execution (Vega ffe49b9d).
		p.unknownTool593 = unknownGateDenial600(tc.Name)
		p.done = true
		return p
	}
	if g := a.permissionGate(); g != nil {
		allowed, reason, source, approvedCtx := g.CheckDetailed(ctx, tc.Name, tc.Arguments)
		if !allowed {
			a.logf("tool %q denied by permission gate: %s", tc.Name, reason)
			// The typed denial signal (second return value):
			// this single return is the ONLY place a gate
			// denial is produced — the denylist, unclassified,
			// deny-rule, unattended prompt-denial, no-approver,
			// prompter-error, timeout, cancel and user-decline
			// paths all funnel through Gate.Check above — so
			// counting it here counts every real denial and
			// nothing else.
			prefix := fmt.Sprintf("Error: permission denied for tool %q: ", boundedName)
			// Network denials name whose decision it was
			// (networkdenial.go): a prompter failure is not an
			// owner decline, and neither is routed around.
			suffix := networkDenialSuffix(tc.Name, source)
			p.result = tools.ToolResult{Text: prefix + sanitiseReason("permission gate", reason, len(prefix)+len(suffix)) + suffix}
			p.gateDenied = true
			p.gateDenialSource = source
			p.gateDenialReason = reason
			// r600: typed unclassified-name flag for the
			// r593 breaker; never reason-text sniffing.
			p.unknownTool593 = unknownGateDenial600(tc.Name)
			p.done = true
			return p
		}
		p.approvedCtx = approvedCtx
	}
	if p.approvedCtx != nil {
		// D6: hooks/journal/tool execute with approvedCtx.
		ctx = p.approvedCtx
	}
	// Hook bus, PreToolUse (rc9, audit P0 #6): consulted after the
	// gate has allowed the call and before anything executes. A
	// block is returned as error text for the model — exactly as a
	// gate denial — and the tool NEVER runs: the call's side
	// effects do not happen. A hook failure fails closed inside
	// PreToolUse (the bus blocks), so a hook that could not speak
	// never lets a call through unseen. A non-blocking warning is
	// logged, never fed to the model. The bus is nil-safe, so
	// agents without hooks pay nothing here.
	if bus := a.hooks(); bus != nil {
		if out := bus.PreToolUse(ctx, tc.Name, args); out.Blocked {
			a.logf("tool %q blocked by hook: %s", tc.Name, out.Reason)
			prefix := fmt.Sprintf("Error: tool %q blocked by hook: ", boundedName)
			p.result = tools.ToolResult{Text: prefix + sanitiseReason("hook", out.Reason, len(prefix))}
			p.failed = true
			p.done = true
			return p
		} else if out.Warning != "" {
			a.logf("tool %q pre-tool hooks: %s", tc.Name, out.Warning)
		}
	}
	// Re-delivery replay (F-A9-1): the gate and the hooks have
	// allowed the call and nothing has executed yet, so this is
	// the point to check the journal. A hit returns the recorded
	// result without executing — no gate re-decision is needed,
	// the call already passed it once, and replay executes
	// nothing. The occurrence index is consumed here; calls
	// refused earlier (F17 validation, gate, hooks) never reach
	// it in either run of the same call sequence, so the count
	// still agrees between deliveries (see ToolJournal).
	if !journalExcludedCall(tc.Name, args) {
		if j := a.toolJournal(); j != nil {
			if uid := UpdateIDFromContext(ctx); uid != 0 {
				// Scope replay to the task identity when the
				// entrypoint minted one (taskid859): a bare
				// update id shared with another chat/surface
				// must not replay that task's results.
				task, _ := TaskIdentityFromContext(ctx)
				if !task.Valid() {
					task = TaskIdentity{UpdateID: uid}
				}
				p.journalTask = task
				if isLiveAction(tc.Name) {
					p.journalArg = liveJournalArguments(args)
				} else {
					p.journalArg = CanonicalToolArguments(string(args))
				}
				p.journalOcc = a.nextJournalOccurrence(tc.Name, p.journalArg)
				if result, failed, ok := j.LookupTask(task, tc.Name, p.journalArg, p.journalOcc); ok {
					a.logf("tool %q: replaying recorded result for update %d (occurrence %d); not re-executed", tc.Name, uid, p.journalOcc)
					p.result = tools.ToolResult{Text: result}
					p.failed = failed
					p.done = true
					return p
				}
				p.journal = j
				p.journalUID = uid
			}
		}
	}
	// Skill invocation is handled here, not in the registry: the
	// registry's skill tool is stateless (it just loads the body),
	// while activation — which skill is active, which tools it
	// allows — is agent-loop state (see executeSkillTool).
	//
	// Tool_search is handled here for the same structural reason:
	// the registry's tool_search tool is stateless (it just
	// searches), while the reveal — which deferred tools are
	// offered for the rest of the turn — is agent-loop state
	// (see executeToolSearchTool in deferral.go).
	// Skill/tool_search dispatch happens in the execution phase.
	// The active-skill restriction was already decided at the
	// F17 validation seam above (before the gate); plan mode is
	// checked here, in the decision phase, so a restriction a
	// serial-barrier sibling just activated applies to this call.
	if tc.Name == "skill" || tc.Name == "tool_search" {
		return p
	}
	if blocked, reason := a.tools.PlanModeBlocks(ctx, tc.Name); blocked {
		// Plan-mode enforcement: while a plan is pending approval
		// for this chat, no mutating tool runs — the agent
		// presents the plan and waits for the user's decision
		// first (see internal/tools plan_mode.go). A refused call
		// never executed, so it is not journalled: a re-delivered
		// turn re-decides it.
		a.logf("tool %q blocked by plan mode: %s", tc.Name, reason)
		prefix := fmt.Sprintf("Error: tool %q is blocked while a plan is pending approval: ", boundedName)
		suffix := ". Wait for the plan decision, or call exit_plan_mode to abandon the plan."
		p.result = tools.ToolResult{Text: prefix + sanitiseReason("plan mode", reason, len(prefix)+len(suffix)) + suffix}
		p.failed = true
		p.done = true
		return p
	}
	return p
}

// executePreparedToolCall is the execution phase: it runs a
// prepared (approved, unrestricted, non-replayed) call and records
// it in the journal before returning. It is safe to run
// concurrently for parallel-safe tools (parallel_tools.go);
// skill/tool_search are serial barriers and only ever run alone.
// PostToolUse hooks are the caller's finalisation step.
func (a *Agent) executePreparedToolCall(ctx context.Context, p *preparedToolCall) {
	// D6: the tool executes with the bound identity. The value
	// transfers into this phase's ctx; the decision ctx itself
	// may be cancelled already (parallel path).
	ctx = permissions.TransferEgressIdentity(p.approvedCtx, ctx)
	tc := p.tc
	args := p.args
	boundedName := tools.BoundEchoedName(tc.Name)
	// Uncertainty is a property of dispatch, independent of the transport
	// supplying a durable update ID. Interactive turns need the same guard.
	mutationIntent := browserMutationNeedsIntent(tc.Name, args)
	if mutationIntent && p.journal != nil {
		text, failed, replayed, err := p.journal.BeginBrowserEffect(p.journalTask, tc.Name, p.journalArg, p.journalOcc)
		if err != nil {
			a.logf("browser dispatch refused: durable intent could not be recorded for update %d: %v", p.journalUID, err)
			p.failed, p.done = true, true
			p.result = tools.ToolResult{Text: "Browser mutation not executed: durable intent could not be recorded. Do not retry automatically; report the blocker.", Failed: true}
			return
		}
		if replayed {
			p.failed, p.done = failed, true
			p.result = tools.ToolResult{Text: text, Failed: failed}
			return
		}
	}
	var result string
	var images []model.ImageContent
	toolFailed := false
	capHit := false
	// exitCode carries the typed process exit code (F34) from
	// the tool result to the prepared call, where parallel
	// finalisation classifies it. Nil unless the tool set it.
	var exitCode *int
	effectUnknown := false
	if tc.Name == "skill" {
		var res tools.ToolResult
		res, toolFailed = a.executeSkillTool(ctx, tc, args)
		result, capHit = res.Text, res.Truncated
	} else if tc.Name == "tool_search" {
		var res tools.ToolResult
		res, toolFailed = a.executeToolSearchTool(ctx, tc, args)
		result, capHit = res.Text, res.Truncated
	} else if res, err := a.tools.ExecuteResultWithCap(ctx, tc.Name, args, a.toolResultCapBytes()); err != nil {
		toolFailed = true
		// The registry enforces the security denylist for shell tools; log
		// denials here so they are visible in the agent log.
		var toolErr *tools.ToolError
		// Once the browser call has been dispatched, a tool error
		// does not prove no effect (e.g. chain partially executes
		// before a later denial). Keep the pending intent. Gate and
		// hook refusals happened before the intent was recorded.
		// The registry sanitises errors, retaining only the typed kind.
		// Never infer successful dispatch or non-dispatch from page text.
		beforeInput := errors.As(err, &toolErr) && toolErr.Kind == "preflight"
		effectUnknown = mutationIntent && !beforeInput
		if beforeInput {
			p.diagnostic = ToolDiagnostic{"tool.preflight", "preflight", "none", "Check the tool configuration or target before proceeding."}
		} else if effectUnknown && (p.journal != nil || toolErr == nil || toolErr.Kind == "execution" || toolErr.Kind == "timeout") {
			p.diagnostic = uncertainBrowserDiagnostic()
		}
		if errors.As(err, &toolErr) && toolErr.Kind == "unknown_tool" {
			// r593: typed never-executed unknown-tool signal
			// for the unknown-call breaker (unknowncall593.go).
			p.unknownTool593 = true
		}
		if errors.As(err, &toolErr) && toolErr.Kind == "invalid_args" && !invalidArguments592(tc.Arguments) {
			// r594: typed never-executed schema-invalid signal
			// for the invalid-args breaker (invalidargs594.go).
			p.invalidArgs594 = true
		}
		if errors.As(err, &toolErr) && toolErr.Kind == "denied" {
			// r596: typed never-executed denied signal for
			// the denied-call breaker (deniedcall596.go).
			p.denied596 = true
			a.logf("tool %q denied: %v", tc.Name, err)
		} else {
			a.logf("tool %q failed: %v", tc.Name, err)
			// M-I3 mistake source: only a tool that actually
			// RAN and failed (M-I3 fix 1 P2-6). Security
			// denials (above) are decisions, unknown_tool
			// never existed, invalid_args was rejected by
			// schema/argument validation before execution,
			// and a cancelled context is the user
			// interrupting — none is a repeated-mistake
			// finding. A plain (non-ToolError) error came
			// from the tool's own Execute: it ran.
			ranAndFailed := true
			if errors.As(err, &toolErr) {
				switch toolErr.Kind {
				case "denied", "unknown_tool", "invalid_args":
					ranAndFailed = false
				}
			}
			if ranAndFailed && ctx.Err() == nil {
				kind := ""
				if errors.As(err, &toolErr) {
					kind = toolErr.Kind
				}
				a.recordToolFailure(ctx, tc.Name, kind)
			}
		}
		result = fmt.Sprintf("Error executing tool %q: %v", boundedName, err)
		// The tool RAN (and failed): its error result is recorded
		// like any other, so a re-delivered turn does not re-run
		// a call whose side effects may already have happened.
	} else {
		result = res.Text
		images = res.Images
		capHit = res.Truncated
		exitCode = res.ExitCode
		// In-band failure (a failed subagent child, a screenshot
		// the model never saw): the
		// payload is the result, but the turn counts a tool
		// error — outcome honesty must not depend on the
		// payload text.
		toolFailed = res.Failed
		effectUnknown = mutationIntent && res.Failed
		if effectUnknown {
			p.diagnostic = uncertainBrowserDiagnostic()
		}
		if res.Failed {
			// Round 305: an in-band failure logged nothing, so
			// errors.log had no entry and the reason was lost
			// (live: screenshot x2 fail, no screenshot line).
			// Log the bounded verbatim reason like a typed
			// error; the "failed" word routes it through the
			// errlog tee into errors.log.
			a.logf("tool %q failed (in-band): %s", tc.Name, inBandFailureReason(result))
		}
		if res.Usage != nil {
			// Tool-incurred spend (aux vision): count it in the
			// turn budget via side-channel usage.
			a.recordToolUsage860(*res.Usage)
		}
	}
	// M-I4: attribute the executed tool call (and its error,
	// the friction proxy) to the skill active while it ran.
	// The skill/tool_search tools themselves are excluded —
	// invoke/end have their own counters.
	if tc.Name != "skill" && tc.Name != "tool_search" {
		if active, ok := a.activeSkillState(); ok {
			if store := a.skillStatsStore(); store != nil {
				a.recordSkillStat("tool-call", store.RecordToolCall(active.name, toolFailed))
			}
		}
	}
	p.executed = true
	p.done = true
	p.failed = toolFailed
	if effectUnknown {
		result += "\n" + unknownBrowserEffect
	}
	p.result = tools.ToolResult{Text: result, Images: images, Failed: toolFailed, ExitCode: exitCode, Truncated: capHit}
	// Record the executed call durably (F-A9-1) before the result
	// is returned to the loop: the record is on disk before the
	// model sees the result, so a kill after this point replays
	// instead of re-executing. Browser mutations already have durable
	// intent, so a completion-write failure leaves an unknown outcome.
	// Other tools retain the advisory journal behavior.
	if p.journal != nil && !effectUnknown {
		if err := p.journal.RecordTask(p.journalTask, tc.Name, p.journalArg, result, p.journalOcc, p.failed); err != nil {
			a.logf("tool %q: journal completion record failed for update %d: %v", tc.Name, p.journalUID, err)
		}
	}
}

// journalExcludedTools are the tools the journal never records
// or replays (F-A9-1): the subagent lifecycle tools return
// references to in-process Manager state (task ids, live task
// status) that does not survive a daemon restart, so a replayed
// result would point the model at a dead task — or replay a
// stale "still running" on every fetch, forever. Re-executing
// them against the live Manager is always honest state, and the
// run-1 child is dead with the old process, so re-running a
// spawn cannot duplicate work.
//
// The "skill" tool is excluded for the same structural reason
// (F-A10-1), but about activation state, not a return value:
// invoking a skill is agent-loop state (setActiveSkill), not a
// tool result. A replayed skill invoke returns its recorded
// body before the skill branch runs, so setActiveSkill never
// fires on the re-delivered turn — and a tool call the
// restriction refused in run 1 is then re-decided with no skill
// active, executes, and gets journalled as if it had been
// allowed. Excluding the skill tool makes every delivery
// re-execute the invoke (a cheap, idempotent registry read) and
// re-activate the skill, so the restriction holds on every
// delivery. The recorded result of a skill invoke is just the
// skill body text, so nothing is lost by re-reading it.
var journalExcludedTools = map[string]bool{
	"subagent_spawn": true, "subagent_list": true,
	"subagent_result": true, "subagent_stop": true,
	"skill": true,
	// tool_search: same structural reason as skill — invoking it
	// is agent-loop state (the reveal set), not a return value.
	// A replayed search returns its recorded matches before the
	// tool_search branch runs, so the reveal never fires on the
	// re-delivered turn and the model is offered no deferred
	// tool. Excluding it makes every delivery re-execute the
	// search (a cheap, idempotent registry lookup) and re-reveal.
	"tool_search": true,
	// screenshot: a replayed image is stale by definition — the
	// screen has moved on — so a re-delivered turn re-captures
	// instead of replaying yesterday's pixels. The capture is
	// cheap and idempotent (a fresh file each time), and the
	// journal never has to store image bytes.
	"screenshot": true,
	// ground: same as screenshot, plus its snapshot_id would be
	// refused by stale-refusal anyway (ValidateGroundSnapshot
	// rejects anything but the newest <60s snapshot), so a
	// replayed grounding could only hand the model unclickable
	// element numbers. Re-ground instead.
	"ground": true,
	// input: replaying a turn would re-execute the clicks and
	// keystrokes — a click is not idempotent (it can activate,
	// close or submit something twice) and typed text would be
	// entered twice. A re-delivered turn re-runs the input call
	// against the live desktop instead.
	"input": true,
}

// journalExcludedTool reports whether name is excluded from the
// tool journal. The name is folded first: the registry folds, so
// "INPUT" executes the input tool and must be excluded exactly
// like "input" — replaying it would re-execute clicks (fix round
// 1, P1).
func journalExcludedTool(name string) bool {
	return journalExcludedTools[permissions.NormalizeToolName(name)]
}

// Browser observations are tied to the current tab/document. After a
// restart the journal may still hold a successful verification or old
// selectors, but neither describes the current browser. Refresh these
// read-only actions; leave mutating actions in the journal to suppress
// identical repeated effects.
func journalExcludedCall(name string, args json.RawMessage) bool {
	if journalExcludedTool(name) || liveObservation(name) {
		return true
	}
	if permissions.NormalizeToolName(name) != "browser" {
		return false
	}
	a, err := browserargs.Parse(args)
	if err != nil {
		return false
	}
	return a.Action == "snapshot" || a.Action == "verify" || a.Action == "extract"
}

// Browser actions that may change the session or external state use a
// durable dispatch intent. Public extraction and current observations
// retain their existing behavior; invalid args cannot dispatch.
func browserMutationNeedsIntent(name string, args json.RawMessage) bool {
	if isLiveAction(name) {
		return !liveObservation(name)
	}
	if permissions.NormalizeToolName(name) != "browser" {
		return false
	}
	a, err := browserargs.Parse(args)
	if err != nil {
		return false
	}
	switch a.Action {
	case "auto", "navigate", "click", "type", "scroll", "accept_dialog", "enter_code", "chain":
		return true
	}
	return false
}

// postToolHooks runs the PostToolUse hooks for a completed tool call
// (result is the text the model will see, error text included).
// PostToolUse hooks observe only: they can never block or change the
// result, and their warnings are logged, never fed to the model.
// A nil bus (or a bus with no PostToolUse hooks) is a no-op.
func (a *Agent) postToolHooks(ctx context.Context, name string, args json.RawMessage, result string) {
	if bus := a.hooks(); bus != nil {
		if w := bus.PostToolUse(ctx, name, args, result); w != "" {
			a.logf("tool %q post-tool hooks: %s", name, w)
		}
	}
}

// parseToolArguments validates a tool call's argument string and returns
// it as JSON. An empty argument string (or a JSON null) means "no
// arguments" ({}). The top level must be a JSON object: arrays, numbers,
// strings and other scalars are rejected, because tools decode the
// arguments into a struct/map and a non-object fails confusingly
// inside the tool instead of here.
func parseToolArguments(tc model.ToolCall) (json.RawMessage, bool) {
	trimmed := strings.TrimSpace(tc.Arguments)
	if trimmed == "" || trimmed == "null" {
		return json.RawMessage("{}"), true
	}
	var v any
	dec := json.NewDecoder(strings.NewReader(trimmed))
	if err := dec.Decode(&v); err != nil {
		return nil, false
	}
	// Reject trailing data after the first JSON value.
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return nil, false
	}
	if _, ok := v.(map[string]any); !ok {
		return nil, false
	}
	return json.RawMessage(trimmed), true
}

// IsBlockedCommand reports whether a shell command string must be refused.
// It delegates to the canonical security check; tools enforce it, this is
// for logging/inspection at the agent layer.
func IsBlockedCommand(cmd string) bool { return security.IsBlockedCommand(cmd) }
