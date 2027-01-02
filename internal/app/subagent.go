// Subagent child-agent wiring: the executor the Manager runs per
// spawned task.
//
// Design (why a fresh child Agent per spawn, not the shared one):
//
//   - Deadlock: core.Agent.run holds runMu for the whole turn. A
//     parent turn that calls subagent_spawn while holding runMu would
//     deadlock if the child's executor called the same Agent's Run —
//     it would block on runMu until the step timeout. A fresh child
//     Agent has its own runMu, so parent and child turns proceed
//     concurrently.
//   - History isolation: Agent.run reads RecentMessages from its
//     memory store and AddMessages every turn into it. A child built
//     on the parent's store would pollute the parent's conversation.
//     Each child gets its own ephemeral in-memory store (see
//     memory.NewEphemeralStore), which is discarded when the task
//     ends, so no subagent message ever reaches the parent's history
//     or disk.
//   - No recursion: the child registry is built from the same
//     DefaultRegistry call as the parent but the subagent tools are
//     only ever registered on the PARENT registry (in Build). A child
//     therefore has no subagent_spawn tool at all — it cannot
//     delegate further, by construction, not by a runtime check.
//
// Provider sharing: the child reuses the parent's provider instance.
// That is safe for concurrent use — every provider implementation
// holds only read-only config plus the package-level shared
// *http.Client (model.newSharedHTTPClient), which the standard
// library documents as safe for concurrent use, and all per-call
// state (request, response, stream scanner) is local to the call.
// No provider method mutates shared state.
//
// Typed memory: the child reads the same typed memories as the
// parent, through a READ-ONLY view (readOnlyTypedSource). The
// parent's adapter is NOT shared directly: it exposes
// MarkTypedMemoryStale, which persists a stale marker — a write to
// shared state a child must never perform. The view exposes only
// List/Load, so core's drift check on the child can only mark stale
// in the child's own (ephemeral) memory. The child's session
// appender is deliberately left UNSET (nil): core disables session
// extraction when no appender is wired (see
// maybeExtractSessionMemory — a nil appender returns before
// launching any background work), so a subagent turn never appends
// to the shared session log.
//
// Usage: the factory installs a temporary event handler on the child
// (SetEventHandler is per-agent) capturing the TurnFinished event's
// Usage.TotalTokens, and returns it as subagent.Usage. The child's
// final error is propagated as the error — including MaxStepsError.
// A max-steps child also returns its partial findings as output
// (card-UX fix): the parent model reads them from the failed
// result payload instead of losing the child's work; the status
// still records failed, never done.
package app

import (
	"context"
	"errors"
	"fmt"
	"log"

	"github.com/irfan/orion/internal/config"
	"github.com/irfan/orion/internal/core"
	"github.com/irfan/orion/internal/hooks"
	"github.com/irfan/orion/internal/memory"
	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/permissions"
	"github.com/irfan/orion/internal/security"
	"github.com/irfan/orion/internal/subagent"
	"github.com/irfan/orion/internal/tools"
)

// errTypedSourceUnavailable is returned by the read-only typed-memory
// view when it has no underlying store (defensive only: the factory
// never installs the view without a store).
var errTypedSourceUnavailable = errors.New("app: typed memory store unavailable")

// readOnlyTypedSource is the read-only view of the parent's typed
// memories handed to child agents. It implements exactly the read
// half of core's typed-memory source (List + Load) and deliberately
// does NOT implement MarkTypedMemoryStale: core's drift check calls
// that method only when the source offers it (interface assertion in
// markStaleMemory), so a child that finds a stale memory records it
// in its own ephemeral state and never persists a marker into the
// parent's typed store.
type readOnlyTypedSource struct {
	src *typedStoreAdapter
}

func (s *readOnlyTypedSource) ListTypedMemories() ([]core.TypedMemory, error) {
	if s == nil || s.src == nil {
		return nil, nil
	}
	return s.src.ListTypedMemories()
}

func (s *readOnlyTypedSource) LoadTypedMemory(name string) (core.TypedMemory, error) {
	if s == nil || s.src == nil {
		return core.TypedMemory{}, errTypedSourceUnavailable
	}
	return s.src.LoadTypedMemory(name)
}

// childTypedSource returns the read-only typed-memory view for child
// agents, or nil when the app has no typed store (typed recall is
// then disabled for children, exactly as for a parent without one).
// A nil typedAdapter (hand-built App) yields nil.
func (a *App) childTypedSource() *readOnlyTypedSource {
	if a == nil || a.typedAdapter == nil {
		return nil
	}
	return &readOnlyTypedSource{src: a.typedAdapter}
}

// childExcludedTools are the parent-registry tools removed from
// every subagent child registry by newChildRegistryRooted (the
// reasons are in its doc comment and at the removal loop). The
// list is a package var, not an inline slice, so the docs-truth
// pin can derive the exclusion set from code instead of a
// hand-copied list (docs-truth slice B, item 3).
var childExcludedTools = []string{"enter_plan_mode", "exit_plan_mode", "cron_schedule", "cron_once", "cron_list", "cron_cancel", "cron_enable", "input", "ground", "screenshot", "image_generate", "text_to_speech", "browser", "code_exec"}

// ChildExcludedToolNames returns a copy of childExcludedTools:
// the tools a subagent child registry never lists.
func ChildExcludedToolNames() []string {
	return append([]string(nil), childExcludedTools...)
}

// newChildRegistry builds the tool registry for a subagent child:
// the same tools, access mode (P0-6: children inherit the parent's
// mode), sandbox mode and trusted egress CIDRs as the
// parent — but WITHOUT the subagent tools, which are only registered
// on the parent registry. A child therefore cannot spawn subagents.
//
// The computer-use tools are NOT in a child registry at all
// (F-A23-2 — see the note on newChildRegistry below), so the
// shared computer-use budget (F-A23W2-14 / F-M2R-16) is spent
// only by the parent registry's tools. A child mints zero
// captures: there is no per-child pool to share or to reset,
// which exceeds F-A23W2-14's "no fresh pool per child" rather
// than violating it. captureBudget is still threaded through
// the executor wiring (uniform call shape) but is inert here.
//
// The plan-mode tools are likewise excluded (F-A22-16):
// enter_plan_mode needs a Telegram gateway, which a child never
// gets (it would guaranteed-fail), and exit_plan_mode touches the
// shared planning store, so a child calling it would clear the
// PARENT chat's pending plan — the approval boundary plan mode
// exists to enforce. Neither tool can work in a child, so neither
// is listed there. The exclusion is loud: if a future rename
// drops one of the names from the default registry, construction
// fails instead of silently re-exposing the tool. The plan-mode
// BLOCK is not removed with the tools: Registry.Remove leaves
// the installed PlanModeChecker in place, so a pending parent
// plan still refuses the child's destructive tools.
//
// The optional parentPlanning argument is the parent's planning
// store (F-A5-P2-35): when given, the child's planning tools are
// built on it (passed in ToolDeps), so a child's task_create lands
// in the chat's files instead of a fresh in-memory store that is
// discarded when the child exits. Sharing the store is safe —
// PlanningStore serialises in-process (mutex) and across processes
// (flock) — and the child still inherits the parent's chat id from
// the run context, so it lands in the same chat's bucket. Omit it
// (or pass nil) and the child keeps its own fresh in-memory store,
// the old behaviour, which callers that never wired a data dir rely
// on. The variadic form keeps the existing newChildRegistry(cfg,
// nil) call sites compiling while the executor wiring passes the
// store. (captureBudget is inert for a child — see the note on
// newChildRegistry — but is still accepted for a uniform shape.)
// The cron tools are likewise excluded: scheduling is a
// parent-chat commitment (recurring turns, token spend, approval
// prompts in the parent's chat), so a child running a brief must
// not be able to commit the parent's chat to recurring work, and
// cron_cancel in a child could drop the parent's jobs. The
// scheduled turn itself runs on the parent chat's agent, never
// in a child, so excluding the tools here costs nothing.
//
// The computer-use tools are excluded too (F-A23-2): input is
// ClassDestructive — click/type/key acts directly on the desktop
// — and a child turn has no approval surface, so a child that
// could call input could click, type or submit things the parent
// and the user never see (the child's transcript is ephemeral
// and discarded, and no Telegram card is ever shown for a child's
// tool call). ground and screenshot are ClassSafe, so no gate can
// restrain them — removal from the registry is the ONLY control
// for them — and it also removes each child's own capture budget
// (30 captures/turn per child). input is denied by the child's
// non-interactive gate as well (see newSubagentExecutor), so the
// two controls back each other up.
//
// NOTE on captureBudget (F-A23W2-14 vs F-A23-2): the parameter
// is still accepted so the executor wiring stays uniform, but it
// is INERT for a child — the tools it would charge (ground,
// screenshot, input) are excluded from this registry just above,
// so nothing in a child can spend from the shared pool. The
// shared budget is spent only by the parent registry's tools;
// F-A23W2-14's "no per-child fresh pool" is exceeded, not
// violated: a child mints zero captures, not a shared 15.
func newChildRegistry(cfg *config.Config, captureBudget *tools.CaptureBudget, parentPlanning ...*tools.PlanningStore) (*tools.Registry, error) {
	var pp *tools.PlanningStore
	if len(parentPlanning) > 0 {
		pp = parentPlanning[0]
	}
	return newChildRegistryRooted(cfg, captureBudget, pp, nil)
}

// newChildRegistryRooted is newChildRegistry with extra file roots
// (S6a: FileRoots = default roots ∪ role write scopes — a role may
// declare a scope outside the file tools' default roots, which are
// only the temp dir and the working directory; without this union
// the file tool itself would refuse a path the role explicitly owns).
func newChildRegistryRooted(cfg *config.Config, captureBudget *tools.CaptureBudget, parentPlanning *tools.PlanningStore, extraRoots []string) (*tools.Registry, error) {
	if cfg == nil {
		cfg = config.Default()
	}
	deps := tools.ToolDeps{
		// P0-6 (r214): children inherit the parent's access
		// mode — full = main user, so a full parent's child
		// tools run full; a default parent's child stays
		// default (zero/default are not full). This seam is
		// the one both plain subagents (newChildRegistry) and
		// role children (newChildRegistryRooted from roles.go)
		// build through. Tool set and child gate unchanged.
		AccessMode:         cfg.AccessMode,
		SandboxCfg:         cfg.Sandbox,
		TrustedEgressCIDRs: cfg.TrustedEgressCIDRs,
		TrustedProxies:     cfg.TrustedProxies,
		CaptureBudget:      captureBudget,
		// Never the owner: only the parent registry's BeginTurn
		// resets the shared budget (F-A23W2-14). A nil budget
		// becomes a fresh one owned by this registry (see
		// DefaultRegistryWithDeps), so a nil here keeps the old
		// per-child-budget behaviour.
		CaptureBudgetOwner: false,
	}
	if parentPlanning != nil {
		deps.PlanningStore = parentPlanning
	}
	if len(extraRoots) > 0 {
		deps.FileRoots = childFileRoots(extraRoots)
	}
	reg, err := tools.DefaultRegistryWithDeps(deps)
	if err != nil {
		return nil, err
	}
	// F-A22-16: the plan-mode tools are not child tools (see the
	// doc comment above). Remove them loudly: a missing name
	// means the default registry changed under us, and failing
	// here beats silently handing a child a tool it must not
	// have.
	// image_generate is excluded too (P2-8a): it spends the
	// operator's provider balance, and a child has no approval
	// surface — the child gate would deny the ClassNetwork tool,
	// and the child registry is also built without ImageGen deps
	// (gated off), so removal is the third control, not the only
	// one. A subagent must never spend money unseen.
	// text_to_speech is excluded likewise (P2-8b): it execs a
	// local synthesizer binary and writes a file (ClassDestructive,
	// so the child gate would deny it, and the child registry is
	// built without TTS deps — gated off). A subagent must never
	// exec the synthesizer unseen.
	// browser is excluded likewise (P2-8c): it execs a local
	// Chromium, runs page JS and makes network requests
	// (ClassDestructive, so the child gate would deny it, and the
	// child registry is built without Browser deps — gated off).
	// A subagent must never drive a browser unseen.
	// code_exec is excluded likewise (P2-8d): it execs an
	// interpreter (always sandboxed, ClassDestructive, so
	// the child gate would deny it). A subagent must never
	// run code unseen.
	for _, name := range childExcludedTools {
		if !reg.Remove(name) {
			return nil, fmt.Errorf("app: newChildRegistry: default registry has no %q to exclude from the child registry", name)
		}
	}
	// The reveal path: deferred tools in this registry (glob,
	// process_list, the planning tools, ...) are hidden from every
	// provider call until tool_search reveals them (see
	// tools/tool_search.go). app.Build registers tool_search on the
	// PARENT registry only, so a child built without it could never
	// reach its own deferred tools. Register it here, AFTER the
	// exclusions above, backed by the child registry itself: the
	// catalogue it carries is generated from this registry, so it
	// advertises exactly the deferred tools the child has — never
	// an excluded parent-only tool. tool_search is ClassSafe, so
	// the child gate lets it run; revealing a tool does not bypass
	// the gate for the revealed tool itself.
	searchTool, err := tools.NewToolSearchTool(reg)
	if err != nil {
		return nil, fmt.Errorf("app: newChildRegistry: tool_search tool: %w", err)
	}
	if err := reg.Register(searchTool); err != nil {
		return nil, fmt.Errorf("app: newChildRegistry: register tool_search tool: %w", err)
	}
	return reg, nil
}

// newSubagentExecutor returns a subagent.Executor that runs each brief
// in a FRESH child Agent: same provider (verified concurrent-safe,
// see the package note above), a child registry without subagent
// tools, an ephemeral in-memory store, the same config (timeouts and
// caps), the read-only typed-memory view, the parent's hook bus
// (a PreToolUse hook can block a child's tool call exactly as it
// blocks the parent's), a non-interactive deny-by-default
// permission gate (F-A23-2), and no session appender.
// MCP tools and the skill tool are deliberately NOT in the child
// registry: MCP tools are ClassNetwork, and the skill tool's
// orchestration is a parent-turn concern. The child gate
// (permissions.NewChildGate) would deny any gated tool that ever
// reached the registry, so the exclusion is defence in depth
// now, not the only control — but it stays, because a tool that
// is never listed can never be called, whatever a future gate
// or classification change does.
// The executor is safe to call concurrently — every spawn builds its
// own agent, registry and store, sharing only the provider.
// parentPlanning is the parent registry's planning store (Audit 5
// F-A5-P2-35): the child re-points its planning tools at it, so a
// child's task_create/todo_write lands in the chat's files instead
// of an ephemeral per-child bucket that dies with the child. Nil
// keeps the old isolated behaviour. captureBudget is the parent
// registry's shared computer-use budget (F-A23W2-14 / F-M2R-16),
// threaded through for a uniform call shape — but inert for a
// child: the child's computer-use tools are excluded from its
// registry (F-A23-2), so nothing in a child can charge it. Nil
// means DefaultRegistryWithDeps mints a fresh private budget
// for the child registry — inert either way, for the same reason.
func newSubagentExecutor(provider model.Provider, cfg *config.Config, typedSrc *typedStoreAdapter, logger *log.Logger, hooksBus *hooks.Bus, parentPlanning *tools.PlanningStore, captureBudget *tools.CaptureBudget, chain func() *model.FailoverChain, audit func() *security.AuditLog) subagent.Executor {
	return func(ctx context.Context, brief string) (string, subagent.Usage, error) {
		childReg, err := newChildRegistry(cfg, captureBudget, parentPlanning)
		if err != nil {
			return "", subagent.Usage{}, err
		}
		mem := memory.NewEphemeralStore()
		child, err := core.NewAgent(cfg, provider, childReg, mem)
		if err != nil {
			return "", subagent.Usage{}, err
		}
		// Failover: the child inherits the daemon's chain (resolved
		// through the accessor at spawn time, so a default switch
		// that happened after Build is already visible). A child
		// whose provider is down fails over exactly like a parent
		// turn instead of dying on the parent's dead provider.
		// The accessor is nil-safe: a nil chain means no failover.
		if chain != nil {
			child.SetFallbackChain(chain())
		}
		// Permission gate (F-A23-2): the child runs under a
		// non-interactive deny-by-default gate — destructive
		// and network tools (shell_exec, file_write, web_fetch,
		// input, ...) are denied promptly, with no approval
		// surface that could ever answer. A child turn has no
		// Telegram card and no user present, so prompting
		// would only burn the approval window; the child
		// gate has no prompter by construction. Safe tools
		// (file_read, grep, calculator, task_create) still
		// run, so a child can do read/compute work.
		childGate := permissions.NewChildGate()
		// M-G5 fix round 1 (P2-2): child-gate decisions are
		// audit-recorded like the parent gate's (source prefixed
		// "child-" by the gate), resolved through the accessor at
		// spawn time because the audit log opens after the
		// executor is built. Nil audit = no recorder.
		if audit != nil {
			if al := audit(); al != nil {
				childGate.SetDecisionRecorder(auditDecisionRecorder(al, logger))
			}
		}
		child.SetPermissionGate(childGate)
		if logger != nil {
			child.SetLogger(logger)
		}
		// Hooks: the child gets the parent's bus (nil-safe), so a
		// PreToolUse hook can block a child's tool call. The bus
		// is non-interactive and fail-closed, so it cannot stall
		// a child turn waiting on a user.
		child.SetHooks(hooksBus)
		if typedSrc != nil {
			child.SetTypedMemorySource(&readOnlyTypedSource{src: typedSrc})
		}
		// M-I2: children recall with the same hybrid setting as
		// the parent config (cfg may be nil in tests; the
		// accessor is nil-safe and defaults off).
		child.SetHybridRetrieval(cfg.HybridRetrievalEnabled())
		// Session appender deliberately UNSET (nil): a nil appender
		// disables session extraction (core checks it before
		// launching any background work), so subagent turns never
		// write to the shared session log or shared state.

		// Capture the child's turn usage: TurnFinished carries the
		// accumulated Usage; the handler runs synchronously inside
		// child.Run, so reading `captured` after Run returns is
		// ordered after the write.
		var captured int
		// Card-UX fix: forward child TOOL activity to the parent
		// turn's progress sink, where it folds into the parent's
		// one terminal card. Text/step/turn events never forward
		// (they would corrupt the parent's reply stream); a nil
		// sink (CLI/scheduled spawns) forwards nothing, as before.
		progress := subagent.ProgressFromContext(ctx)
		child.SetEventHandler(func(ev core.ProgressEvent) {
			switch ev.Kind {
			case core.EventTurnFinished:
				captured = ev.Usage.TotalTokens
			case core.EventToolCallStarted, core.EventToolCallFinished:
				if progress != nil {
					progress(subagent.ProgressEvent{
						ToolName:  ev.ToolName,
						Arguments: ev.Arguments,
						Finished:  ev.Kind == core.EventToolCallFinished,
						Failed:    ev.Err != nil,
					})
				}
			}
		})
		// The child turn must NOT inherit the parent's Telegram
		// update id (F-A9-1): the child agent has no journal, and
		// even if one were ever wired, the child's tool calls
		// must not share the parent update's journal namespace —
		// a child's identical call could replay the parent's
		// result, or vice versa. Clearing the id keeps the
		// child's tools always executing fresh, and the run-1
		// child is dead with the old process, so a re-delivered
		// parent turn that re-spawns cannot duplicate the
		// child's work.
		out, runErr := child.Run(core.ClearTaskIdentity(ctx), brief)
		// Release the child's ephemeral store. Save/Close are
		// no-ops for the ephemeral store; the error is ignored
		// because there is nothing durable that could fail — the
		// turn's own error (if any) is what the caller needs.
		_ = child.Shutdown()
		// The child's final error propagates as the error,
		// including MaxStepsError. A max-steps child additionally
		// returns its partial findings as output (card-UX fix) so
		// the parent can use what the child found; the recorded
		// status stays failed via runErr.
		if out == "" && runErr != nil {
			var ceiling *core.TurnCeilingError
			if errors.As(runErr, &ceiling) {
				if summary := ceiling.PartialSummary(); summary != "" {
					out = "Partial findings (subagent hit token ceiling):\n" + summary
				}
			}
			var maxErr *core.MaxStepsError
			if errors.As(runErr, &maxErr) {
				if summary := maxErr.PartialSummary(); summary != "" {
					out = "Partial findings (subagent hit max steps):\n" + summary
				}
			}
			var provErr *core.ProviderStepError
			if errors.As(runErr, &provErr) {
				if summary := provErr.PartialSummary(); summary != "" {
					out = "Partial findings (subagent provider failed):\n" + summary
				}
			}
		}
		return out, subagent.Usage{Tokens: captured}, runErr
	}
}
