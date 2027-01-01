// Package app wires Orion's modules into one running application:
// config -> provider -> tools -> memory -> agent -> subagents -> skills.
// Both cmd/orion (CLI) and cmd/oriond (daemon) build through here so the
// wiring exists exactly once.
package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/irfan/orion/internal/budget"
	"github.com/irfan/orion/internal/config"
	"github.com/irfan/orion/internal/core"
	"github.com/irfan/orion/internal/cost"
	"github.com/irfan/orion/internal/errlog"
	"github.com/irfan/orion/internal/hooks"
	"github.com/irfan/orion/internal/mcp"
	"github.com/irfan/orion/internal/memory"
	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/origin"
	"github.com/irfan/orion/internal/permissions"
	"github.com/irfan/orion/internal/roles"
	"github.com/irfan/orion/internal/runs"
	"github.com/irfan/orion/internal/sandbox"
	"github.com/irfan/orion/internal/security"
	"github.com/irfan/orion/internal/session"
	"github.com/irfan/orion/internal/skills"
	"github.com/irfan/orion/internal/subagent"
	"github.com/irfan/orion/internal/tools"
)

// App is a fully-wired Orion instance.
type App struct {
	Config    *config.Config
	Provider  model.Provider
	Tools     *tools.Registry
	Memory    memory.Store
	Agent     *core.Agent
	Subagents *subagent.Manager
	Skills    *skills.Registry
	Audit     *security.AuditLog
	// Budget is the per-chat daily token budget (P2-O9), built from
	// config.PerChatDailyTokenBudget in Build; nil for hand-built
	// Apps, which are then unbudgeted.
	Budget *budget.Budget
	// Origins is the shared consented-location store
	// (internal/origin): Telegram shares, /location manual
	// entries, the control UI geolocation grant and CLI --origin
	// all land here under surface-scoped keys, memory only with
	// expiry. Built in Build; nil for hand-built Apps (adapters
	// then keep their own store or report unavailability).
	Origins *origin.Store
	// Runs is the live run registry (multitask S1): what is running
	// per chat, since when, last activity — the /status Runs block.
	// Nil for hand-built Apps (the block is then omitted).
	Runs *runs.Registry
	// fallbackChain is the daemon-wide provider failover chain
	// (opt-in via config.fallback_providers), built in Build and
	// shared by every agent the App creates: global, per-chat and
	// subagent children. Nil for hand-built Apps (no failover).
	// A chain with only the default provider still benches it
	// after a failure, but with no second entry the turn fails
	// exactly as before — the chain only switches when a next
	// provider exists.
	fallbackChain *model.FailoverChain
	// toolJournal is the durable per-update record of completed
	// tool calls (F-A9-1), built from <dataDir>/tool-journal in
	// Build; nil for hand-built Apps and when the journal could
	// not be opened (the daemon logs and runs without one).
	// Every per-chat agent gets it at build time (see chats.go),
	// so a re-delivered turn replays recorded tool results
	// instead of re-executing them.
	toolJournal *core.ToolJournal
	// SkillStats is the M-I4 skill-lifecycle counters store
	// (<dataDir>/skill-stats.json), shared by the global and
	// per-chat agents; nil for hand-built Apps and when the
	// store could not be opened (logged, daemon runs without
	// stats). /usage renders its report.
	SkillStats *skills.StatsStore
	// errLog is the dedicated error log (M-F8) tee'd from Logger;
	// nil when disabled in config or it could not be opened
	// (stderr/journald logging continues either way).
	errLog *errlog.Log
	// Hooks is the hook bus (rc9, audit P0 #6), loaded from
	// <dataDir>/hooks in Build; nil for hand-built Apps, which run
	// without hooks. The bus is shared by the global agent and
	// every per-chat agent (see chats.go).
	Hooks *hooks.Bus
	// MCP is the MCP client manager (rc9, audit P0 #7), started
	// from <dataDir>/mcp.json in Build; nil when no MCP servers
	// are configured (or for hand-built Apps). Its tools live on
	// the shared registry, so every agent sees them.
	MCP *mcp.Manager
	// planningStore is the planning store (todo_write + Task*),
	// created in Build and shared by the registry's planning tools
	// and the subagent executor (children plan into the same
	// chat's files). Nil for hand-built Apps, which keep the
	// registry's own in-memory store; the executor then gets nil
	// (isolated per-child planning, the old behaviour).
	planningStore *tools.PlanningStore
	// captureBudget is the shared computer-use budget
	// (F-A23W2-14 / F-M2R-16), created in Build: the parent
	// registry owns it and every child registry charges it
	// without resetting it, so one parent turn's captures are
	// bounded across parent + children. Nil for hand-built Apps,
	// which keep per-registry budgets (the old behaviour).
	captureBudget *tools.CaptureBudget
	Logger        *log.Logger
	// StartedAt is when the app was built (zero for a hand-built App);
	// StatusLine reports uptime from it and omits the line when zero.
	StartedAt time.Time

	// typedStore and sessionLog are the Memory v2 layers, wired in
	// Build; nil for hand-built Apps (the Telegram memory commands
	// degrade gracefully without them). typedAdapter is the parent
	// agent's typed-memory adapter; subagent children get a
	// read-only view over it (see subagent.go), never the adapter.
	typedStore   *memory.TypedStore
	sessionLog   *memory.SessionLog
	typedAdapter *typedStoreAdapter
	// driftRoot is the repo root drift verification checks typed
	// memories against (found by wireMemoryV2 from the working
	// directory; "" means "process working directory"). It is kept
	// so SwitchProvider can re-apply it to a replacement agent.
	driftRoot string
	// mistakeRecorder is the M-D4 deterministic mistake-ledger
	// sink shared by the global and per-chat agents; nil unless
	// background_review is enabled (see wireMistakeLedger). Kept
	// so provider switches and per-chat agent rebuilds re-apply
	// it instead of silently dropping the ledger.
	mistakeRecorder *mistakeLedgerAdapter
	// reviewLoop is the M-I3 daemon review trigger (rotation +
	// nightly), created lazily by ensureReviewLoop; nil while
	// background_review is disabled. reviewMu guards creation;
	// reviewLoopBroken records a corrupt state file so the
	// trigger stays off (loudly, once) instead of resetting.
	reviewMu         sync.Mutex
	reviewLoop       *reviewLoop
	reviewLoopBroken bool
	// priceTable is the live-merged price table (M-F2): nil until
	// RefreshPrices succeeds, when /usage and the switch-cost
	// warning price from the dated table and /usage warns if it
	// is stale. Guarded by priceMu; tables are immutable once
	// installed (Merged returns a new table).
	priceMu    sync.RWMutex
	priceTable *cost.Table

	// mu guards the Agent/Provider pair against a concurrent
	// SwitchProvider. agent()/provider() take the read lock;
	// SwitchProvider takes the write lock.
	mu sync.RWMutex
	// runMu guards runs; runWG counts live turns for Drain.
	runMu sync.Mutex
	runs  map[int64]runRegistration
	runWG sync.WaitGroup
	// chats holds one chatSession per Telegram chat (P1-O3
	// isolation), guarded by chatsMu. chatsMu is always taken
	// before mu, never after.
	chatsMu sync.Mutex
	chats   map[int64]*chatSession
	// turnMu/turnLocks serialise agent turns per chat (cron):
	// the per-chat agent's runs are serialised by design, and
	// PollStream holds its own per-chat lock for user turns —
	// but a scheduled turn fires from the scheduler goroutine,
	// outside PollStream, so runChatTurn takes this lock for
	// EVERY chat turn (user or scheduled). Lock order is always
	// PollStream's chat lock, then this lock, then chatsMu —
	// never the reverse — so the two locks cannot deadlock.
	// A nil map (hand-built Apps) is created lazily by turnLock.
	// The map is never evicted (F-C22, assessed, kept): one
	// entry is a single mutex per chat that ever ran a turn, and
	// in production that set is the allowlisted Telegram chats
	// (plus, with the allow-all opt-in, any chat that messages
	// the bot) — a handful of ~100-byte entries. The per-chat
	// session map holds far more per chat and is never evicted
	// either, so evicting locks alone would not bound memory;
	// a refcounted eviction was rejected as disproportionate —
	// new race surface on the serialisation lock to save
	// ~100 bytes per chat.
	// The CLI channel is not a chat turn (F-C23): `orion chat`
	// and `orion run` use the global agent via App.Handle and
	// take only lock 0 (locks 6b metering serialisation),
	// never a chat's lock.
	turnMu    sync.Mutex
	turnLocks map[int64]*sync.Mutex
	// gate is the permission/confirmation gate (P1-O2), installed
	// by the daemon (Telegram cards) or the CLI entrypoints
	// (terminal prompt, F-03) via SetPermissionGate; nil means
	// ungated. gateMu guards it.
	gate   *permissions.Gate
	gateMu sync.RWMutex
	// budgetAlertNotifier sends the daily budget threshold alert
	// to the owner (F-A18-11): installed by the Telegram
	// entrypoints via SetBudgetAlertNotifier; nil means no alerts
	// (hand-built Apps, the CLI). It is set at startup before
	// polling starts and only read afterwards, like the gate's
	// prompter, so it needs no lock.
	budgetAlertNotifier BudgetAlertNotifier
	// budgetAlertNoOwnerLogged records, per chat, that the
	// permanent "no owner" budget-alert failure has already been
	// logged once in this process (F-A19-6). maybeAlertBudget
	// logs a no-owner failure only the first time for a chat,
	// then stays quiet — retrying (and logging) it on every
	// record until the budget day rolls would spam the log for a failure
	// that cannot succeed until the daemon restarts with an owner
	// configured. It is deliberately NOT the persisted "alerted"
	// state: the owner was never notified, so a restart with an
	// owner configured must still be able to fire the alert.
	// Guarded by budgetAlertNoOwnerMu.
	budgetAlertNoOwnerMu     sync.Mutex
	budgetAlertNoOwnerLogged map[int64]bool
	// globalTranscript/globalSessionID are the CLI/global live
	// session transcript and id (see sessions.go); nil/"" until
	// wireGlobalTranscript runs in Build, or when the transcript
	// could not open (the CLI then runs on memory only).
	globalTranscript *session.Transcript
	globalSessionID  string
}

// newAppLogger builds the app logger: stderr (journald) always,
// plus the dedicated error log tee (M-F8) unless config opts out.
// An error-log open failure is reported on stderr and never blocks
// startup — the daemon runs journald-only, as before M-F8.
func newAppLogger(cfg *config.Config) (*log.Logger, *errlog.Log) {
	if s := cfg.ErrorLogSettings(); s.Enabled {
		el, err := errlog.Open(cfg.DataDir, errlog.Options{MaxBytes: s.MaxBytes, MaxFiles: s.MaxFiles})
		if err != nil {
			logger := log.New(os.Stderr, "orion: ", log.LstdFlags)
			logger.Printf("error log: disabled (%v); errors go to stderr/journal only", err)
			return logger, nil
		}
		return log.New(errlog.Tee(os.Stderr, el), "orion: ", log.LstdFlags), el
	}
	return log.New(os.Stderr, "orion: ", log.LstdFlags), nil
}

// Logf writes one daemon lifecycle line through the app logger, so
// it reaches stderr/journald AND the error-log tee (M-F8). It is the
// closure cmd/oriond and cmd/orion hand to the Telegram/Discord
// gateways' WithLogger/WithDiscordLogger — polling-health and
// Discord failures are exactly the errors errors.log exists for, so
// they must not bypass the tee with a direct stderr write. A nil App
// or nil Logger (hand-built Apps in tests) falls back to stderr.
func (a *App) Logf(format string, args ...any) {
	if a != nil && a.Logger != nil {
		a.Logger.Printf(format, args...)
		return
	}
	fmt.Fprintf(os.Stderr, "orion: "+format+"\n", args...)
}

// AttachLogWriter adds w (the control-UI log ring) as an extra sink
// for the app logger WITHOUT dropping the existing sinks: output is
// composed as MultiWriter(stderr, errLog, w), errLog omitted when
// disabled/unavailable. Replacing the output outright (the old
// oriond wiring) silently disabled the error-log tee whenever the
// control UI was enabled (M-F8 review P2-1). A second call replaces
// the previously attached writer, keeping stderr+errLog.
func (a *App) AttachLogWriter(w io.Writer) {
	if a == nil || a.Logger == nil || w == nil {
		return
	}
	writers := []io.Writer{os.Stderr}
	if a.errLog != nil {
		writers = append(writers, a.errLog)
	}
	a.Logger.SetOutput(io.MultiWriter(append(writers, w)...))
}

// Build loads config (default path when path == "") and wires every module.
// Provider selection comes from config only; no provider is hardcoded here.
func Build(path string) (built *App, buildErr error) {
	cfg, err := config.LoadForAgent(path)
	if err != nil {
		return nil, fmt.Errorf("app: %w", err)
	}
	logger, el := newAppLogger(cfg)
	defer func() {
		if buildErr != nil && el != nil {
			_ = el.Close()
		}
	}()
	active, err := cfg.ActiveProvider()
	if err != nil {
		return nil, fmt.Errorf("app: active provider: %w", err)
	}
	provider, err := model.NewProvider(ModelProviderConfig(active))
	if err != nil {
		return nil, fmt.Errorf("app: provider %q: %w", active.Name, err)
	}
	// Free-pool warm-up (M-H4): discover the pool at startup so
	// the first turn does not pay the catalog fetch and the
	// context window below is the pool's real minimum. Bounded
	// and failure-proof like the probe: a catalog outage logs a
	// warning and the first turn retries under the same bounds.
	if active.FreePool != nil && active.FreePool.Enabled {
		if n, werr := model.WarmFreePool(context.Background(), provider); werr != nil {
			logger.Printf("free pool: catalog discovery failed at startup (%v); first turn will retry, no paid fallback", werr)
		} else {
			logger.Printf("free pool: native router on, %d eligible free model(s) discovered (never paid)", n)
		}
	}
	// Live context-window detection (P2-2): probe the provider's
	// /models endpoint once at startup so a model whose window
	// differs from the static table (a new free model, the
	// aggregator's moving or-free pool window) is budgeted
	// correctly without a code change. Bounded and failure-proof
	// by design (model.DetectContextWindow): a dead endpoint
	// costs at most the probe timeout and the static table
	// applies — startup never fails on the probe. The log line
	// is the operator surface for which window is in force.
	if active.FreePool != nil && active.FreePool.Enabled {
		// The router is not probed: its window is the smallest
		// eligible pool window from the warm-up discovery.
		window, _ := model.ContextWindow(provider)
		logger.Printf("context window: provider %s model %s window %d tokens (free-pool minimum)", active.Name, model.FreePoolModelName, window)
	} else if window, detected := model.DetectContextWindow(context.Background(), provider); detected {
		logger.Printf("context window: provider %s model %s window %d tokens (detected via /models)", active.Name, active.Model, window)
	} else {
		logger.Printf("context window: provider %s model %s window %d tokens (static table fallback)", active.Name, active.Model, window)
	}
	// Planning store: created here so the daemon owns it — it is
	// passed to the registry in ToolDeps (the planning tools share
	// it) and to the subagent executor (children plan into the same
	// chat's files). Pointed at the data dir so todo/task state
	// persists per chat (rc9 B2 gap: without this the store stays
	// in-memory and planning state is lost on restart).
	planningStore := tools.NewPlanningStore("")
	if err := planningStore.SetDataDir(cfg.DataDir); err != nil {
		return nil, fmt.Errorf("app: planning store: %w", err)
	}
	// Shared computer-use budget (F-A23W2-14 / F-M2R-16): one
	// counter for ground + screenshot + input, owned by the
	// parent registry and charged (never reset) by every child
	// registry — created here so both the registry and the
	// subagent executor below receive the same instance.
	captureBudget := tools.NewCaptureBudget()
	registry, err := tools.DefaultRegistryWithDeps(tools.ToolDeps{
		AccessMode:         cfg.AccessMode,
		SandboxCfg:         cfg.Sandbox,
		TrustedEgressCIDRs: cfg.TrustedEgressCIDRs,
		TrustedProxies:     cfg.TrustedProxies,
		PlanningStore:      planningStore,
		// M-E5: cron_schedule validates a per-job provider/model
		// override against this live config at schedule time.
		CronOverrideValidator: cronOverrideValidator(cfg),
		CaptureBudget:         captureBudget,
		CaptureBudgetOwner:    true,
		ImageGen:              imageGenDeps(cfg),
		TTS:                   ttsDeps(cfg),
		Browser:               browserDeps(cfg),
		Media:                 mediaDeps(cfg),
		AuxVision:             auxVisionDeps(cfg),
	})
	if err != nil {
		return nil, err
	}
	mem, err := memory.NewFileStore(cfg.DataDir)
	if err != nil {
		return nil, fmt.Errorf("app: memory: %w", err)
	}
	agent, err := core.NewAgent(cfg, provider, registry, mem)
	if err != nil {
		_ = mem.Close()
		return nil, fmt.Errorf("app: agent: %w", err)
	}
	agent.SetLogger(logger)

	// Hook bus (rc9, audit P0 #6): loads executables from
	// <dataDir>/hooks ONLY — never from the repo working directory.
	// A missing hooks dir means "no hooks", not an error; bad hooks
	// are skipped and logged, never fatal. The bus is installed on
	// the global agent here and on every per-chat agent at build
	// time (see chats.go), and re-asserted in Handle so a provider
	// switch (which rebuilds the agent) cannot silently drop it.
	hookBus := hooks.NewBus(cfg.DataDir)
	// Runtime hook failures go through the app logger so the
	// error-log tee captures them (M-F8 review P2-2); the bus's
	// default logger writes straight to stderr.
	hookBus.SetLogger(logger)
	for _, err := range hookBus.LoadErrors() {
		logger.Printf("hooks: %v", err)
	}
	if hookBus.HasHooks() {
		logger.Printf("hooks: %d PreToolUse, %d PostToolUse, %d Stop hook(s) loaded",
			hookBus.Count(hooks.EventPreToolUse), hookBus.Count(hooks.EventPostToolUse), hookBus.Count(hooks.EventStop))
	}
	agent.SetHooks(hookBus)

	// MCP client (rc9, audit P0 #7): starts the servers configured
	// in <dataDir>/mcp.json ONLY and registers their tools
	// (mcp__<server>__<tool>) on the registry, so the permission
	// gate, redaction and caps apply to them like any built-in
	// tool. See wireMCP: a missing config means "no MCP
	// configured", and a bad config or a failing server never
	// fails the build.
	mcpMgr := wireMCP(cfg.DataDir, registry, logger)

	// Memory v2: typed memories (with a one-time migration of the
	// JSON facts), session-memory extraction, and the layers the
	// Telegram memory commands use. Best-effort by design — see
	// wireMemoryV2.
	typedStore, sessionLog, typedAdapter, driftRoot, mistakeRecorder := wireMemoryV2(logger, cfg.DataDir, mem, agent, cfg.BackgroundReviewSettings().Enabled, cfg.HybridRetrievalEnabled())

	// app is declared here so the usage-sink closure below can close
	// over it: it is assigned at the return, and the closure only runs
	// during turns (after Build returns), so it always sees the live
	// App.
	var app *App

	// Subagents: each spawn runs a FRESH child Agent (see
	// subagent.go) — the old executor called agent.Run on the
	// SHARED agent, which deadlocks (runMu is held for the whole
	// parent turn) and pollutes the parent's history. The child
	// shares only the provider (concurrent-safe) and the typed
	// memories (read-only view). The chain accessor is resolved
	// at spawn time (not build time): app.fallbackChain is only
	// set after the App is assembled below, so the executor must
	// read it through the closure, never capture a nil chain.
	mgr := subagent.NewManagerWithExecutorAndStore(4, newSubagentExecutor(provider, cfg, typedAdapter, logger, hookBus, planningStore, captureBudget, func() *model.FailoverChain { return app.fallbackChain }, func() *security.AuditLog {
		if app == nil {
			return nil
		}
		return app.Audit
	}), cfg.DataDir)

	// Model-visible subagent tools, registered on the PARENT
	// registry only (children get a registry without them, so no
	// recursion). The usage sink resolves the CURRENT agent on every
	// call: when the parent consumes a finished result, its tokens
	// are added to the parent turn's usage — and after a provider
	// switch rebuilds the agent, tokens accrue to the live agent,
	// not the orphaned one the tools were constructed with.
	// Registering after agent creation is safe: Registry.Register is
	// concurrency-safe, and the agent loop reads a.tools.Definitions()
	// fresh on every step, so tools registered here are visible to
	// subsequent runs.
	sink := tools.UsageSinkFunc(func(n int) {
		if app == nil {
			return
		}
		if ag := app.agent(); ag != nil {
			ag.AddSubagentUsage(n)
		}
	})
	subagentTools, err := tools.NewSubagentTools(mgr, sink, tools.RoleSupport{
		Resolve: func(name string) (roles.Role, error) {
			if app == nil {
				return roles.Role{}, fmt.Errorf("app: not built")
			}
			return app.resolveRole(name)
		},
		ResolveModel: func(pin string) error {
			if app == nil {
				return fmt.Errorf("app: not built")
			}
			return app.resolveRoleModel(pin)
		},
		Names: func() []string {
			if app == nil || app.Config == nil || strings.TrimSpace(app.Config.DataDir) == "" {
				return nil
			}
			return roles.Names(app.Config.DataDir)
		},
		DataDir: func() string {
			if app == nil || app.Config == nil {
				return ""
			}
			return app.Config.DataDir
		},
	})
	if err != nil {
		return nil, fmt.Errorf("app: subagent tools: %w", err)
	}
	for _, t := range subagentTools {
		if err := registry.Register(t); err != nil {
			return nil, fmt.Errorf("app: register subagent tool %q: %w", t.Name(), err)
		}
	}

	skillReg := loadSkills(cfg.DataDir, logger, knownToolNames(registry))
	// The skill tool is the model's invocation path for skills:
	// registered on the parent registry (children get a registry
	// without it — see newChildRegistry — so a subagent cannot
	// invoke skills, only the parent turn can). Registering after
	// agent creation is safe: the agent loop reads definitions
	// fresh on every step.
	if skillTool, err := tools.NewSkillTool(skillReg); err != nil {
		return nil, fmt.Errorf("app: skill tool: %w", err)
	} else if err := registry.Register(skillTool); err != nil {
		return nil, fmt.Errorf("app: register skill tool: %w", err)
	}
	agent.SetSkills(skillReg)
	// Skill lifecycle stats (M-I4): best-effort like the tool
	// journal — a corrupt/unreadable stats file is logged and
	// the daemon runs without counters, never a startup failure
	// and never a silent reset of the owner's history.
	var skillStats *skills.StatsStore
	if store, err := skills.OpenStatsStore(filepath.Join(cfg.DataDir, "skill-stats.json")); err != nil {
		logger.Printf("skill stats: disabled (%v); lifecycle counters are not recorded", err)
	} else {
		skillStats = store
		agent.SetSkillStats(store)
	}

	// The tool_search tool is the model's discovery path for the
	// deferred tools (see tools/tool_search.go): it needs the
	// registry to search, so it is registered late like the skill
	// tool. Registering after agent creation is safe for the same
	// reason — the agent loop reads definitions fresh on every
	// step, and the core set gains tool_search the moment it is
	// registered. Children get their own registry (see
	// newChildRegistry), which registers its own tool_search backed
	// by the child registry, so a child's deferred tools are
	// revealable exactly like the parent's.
	if searchTool, err := tools.NewToolSearchTool(registry); err != nil {
		return nil, fmt.Errorf("app: tool_search tool: %w", err)
	} else if err := registry.Register(searchTool); err != nil {
		return nil, fmt.Errorf("app: register tool_search tool: %w", err)
	}

	var audit *security.AuditLog
	audit, err = security.NewAuditLog(filepath.Join(cfg.DataDir, "audit.jsonl"))
	if err != nil {
		// Auditing must never block startup; log and continue unaudited.
		logger.Printf("audit: disabled (%v)", err)
	}

	app = &App{
		Config: cfg, Provider: provider, Tools: registry, Memory: mem,
		Agent: agent, Subagents: mgr, Skills: skillReg, SkillStats: skillStats, Audit: audit, Logger: logger,
		Budget:        budget.New(cfg.PerChatDailyTokenBudget),
		Origins:       origin.NewStore(nil),
		Runs:          runs.New(),
		Hooks:         hookBus,
		MCP:           mcpMgr,
		planningStore: planningStore,
		captureBudget: captureBudget,
		StartedAt:     time.Now(),
		typedStore:    typedStore, sessionLog: sessionLog, typedAdapter: typedAdapter, driftRoot: driftRoot,
		mistakeRecorder: mistakeRecorder, errLog: el,
	}
	// S6a: the role executor for role-spec subagent spawns, and the
	// built-in preset role files on first use. The executor resolves
	// the App through the closure and builds a role-scoped child per
	// spawn (see roles.go); the presets are written once and never
	// overwrite an owner-edited role.
	mgr.SetRoleExecutor(app.newRoleExecutor())
	app.ensureRoles()
	// Provider fallback chain (opt-in via config): the factory
	// resolves each chain entry through the App, so entries use
	// their configured models and keys and unconfigured entries
	// fail at build time (Validate already rejects them at load).
	// The chain is shared daemon-wide — one cooldown table across
	// all chats — and installed on the global agent here and on
	// every per-chat agent at build time (see
	// applyFallbackWiring), so no agent can silently lose the
	// chain on a rebuild.
	app.fallbackChain = model.NewFailoverChain(cfg.FallbackChain(), func(name string) (model.Provider, error) {
		p, _, _, err := app.resolveProvider(name)
		return p, err
	})
	app.applyFallbackWiring(agent)
	// Home: the daemon default, so a failover on the global agent
	// restores to the default at the next turn.
	agent.SetHomeProvider(cfg.DefaultProvider)
	// Budget persistence (Audit 5 F-A5-P2-19): without a file, a
	// daemon restart resets every chat's daily spend to zero. The
	// file holds today's per-chat totals (atomic write-temp+rename
	// in budget.SetFile); a stale day loads as empty.
	// Daily usage alert threshold (F-A18-11, rc24): an absolute
	// token count per chat per day; 0 disables the alert. It is
	// independent of the budget limit — it fires with an
	// unlimited budget exactly as with a finite one.
	// Budget timezone (F-08): inject the configured zone before
	// SetFile so the persisted day is compared in the new zone.
	// A zone that fails to resolve fails Build loudly naming the
	// zone — never a silent UTC fallback.
	budgetLoc, err := cfg.BudgetLocation()
	if err != nil {
		return nil, fmt.Errorf("app: %w", err)
	}
	app.Budget.SetLocation(budgetLoc)
	if budgetLoc != time.UTC {
		logger.Printf("budget: daily reset timezone %s (midnight local)", budgetLoc)
	}
	app.Budget.SetAlertThreshold(cfg.DailyBudgetAlertThresholdTokens)
	if cfg.DailyBudgetAlertThresholdTokens > 0 {
		logger.Printf("budget: daily usage alert threshold %d tokens per chat (owner notified once per chat per day)", cfg.DailyBudgetAlertThresholdTokens)
	}
	if n, err := app.Budget.SetFile(filepath.Join(cfg.DataDir, "budget.json")); err != nil {
		logger.Printf("budget: persist disabled (%v); usage is in-memory only", err)
	} else if n > 0 {
		logger.Printf("budget: restored today's usage for %d chat(s) from %s", n, filepath.Join(cfg.DataDir, "budget.json"))
	}
	// Per-session transcript (audit P0 #4): the CLI/global agent
	// records every stored turn into the live session transcript
	// under <DataDir>/sessions/. Best-effort — see
	// wireGlobalTranscript.
	app.wireGlobalTranscript()
	// Durable tool journal (F-A9-1): per-update records of
	// completed tool calls, so a turn killed mid-execution and
	// re-delivered after a restart replays recorded results
	// instead of re-running its tools. Best-effort like the
	// audit log above: a journal that cannot be opened is
	// logged and the daemon runs without one (the pre-journal
	// behaviour), never a startup failure.
	if journal, err := core.NewToolJournal(filepath.Join(cfg.DataDir, "tool-journal")); err != nil {
		logger.Printf("tool journal: disabled (%v); re-delivered turns may re-run tools", err)
	} else {
		app.toolJournal = journal
		agent.SetToolJournal(journal)
	}
	return app, nil
}

// ToolJournal returns the app's durable per-update tool-call
// journal (F-A9-1), or nil when the app has none (hand-built
// Apps, or a journal that could not be opened at Build).
func (a *App) ToolJournal() *core.ToolJournal {
	if a == nil {
		return nil
	}
	return a.toolJournal
}

// SetToolJournal installs the durable per-update tool-call
// journal on the app and on its global agent. It is setup-time
// only (tests, and Build): per-chat agents pick it up at build
// time from the app (see AgentForChat), so a journal installed
// after a chat's agent was built applies to that chat's next
// agent rebuild, not to a run in flight.
func (a *App) SetToolJournal(j *core.ToolJournal) {
	if a == nil {
		return
	}
	a.toolJournal = j
	if a.Agent != nil {
		a.Agent.SetToolJournal(j)
	}
}

// Local is the provider-free slice of the app: config, tools, memory
// and skills. Commands that never call a model (config show, status,
// tools, memory, skills) build this instead of the full app, so they
// keep working even when the configured provider has no API key yet.
// This is the single local-wiring path: cmd/orion used to duplicate
// it with different error handling, and the two copies drifted.
type Local struct {
	Config *config.Config
	Tools  *tools.Registry
	Memory memory.Store
	Skills *skills.Registry
	// MCP is the MCP client manager started from <dataDir>/mcp.json
	// (rc9); nil when no MCP servers are configured. Closed by
	// Local.Close.
	MCP *mcp.Manager
	// Logger is the local logger (stderr + error-log tee), retained
	// so the CLI gate (F-26) reports through it like the App path.
	Logger *log.Logger
	// Audit is the hash-chained audit log, opened LAZILY by
	// NewCLIPermissionGate (`orion tools exec`, F-26) — nil until
	// then, so read-only local commands (config/status/tools list)
	// never create audit files as a side effect.
	Audit *security.AuditLog
	// errLog is the M-F8 error log tee'd from the local logger;
	// closed by Local.Close. Nil when disabled/unopenable.
	errLog *errlog.Log
}

// imageGenDeps converts the config's image_generation section to
// the tools-side endpoint (P2-8a). Absent config converts to the
// zero deps: image_generate stays registered but gated off, and
// no request is ever made. The credential pool travels in memory
// only — it is the named provider's existing pool, never a second
// copy on disk.
func imageGenDeps(cfg *config.Config) tools.ImageGenDeps {
	provider, baseURL, model, keys, outputDir, enabled := cfg.ImageGenerationEndpoint()
	if !enabled {
		return tools.ImageGenDeps{}
	}
	return tools.ImageGenDeps{
		Provider:  provider,
		BaseURL:   baseURL,
		Model:     model,
		APIKeys:   keys,
		OutputDir: outputDir,
	}
}

// auxVisionDeps resolves the aux-vision route screenshot/ground
// describe captures through when the main model cannot see
// images (or-free). Explicit aux_vision config wins; otherwise
// auto-discovery over already-configured entries, in order:
// free-pool openrouter (pool filters to vision models), then a
// keyed vision entry (deepseek-flash, Claude 4.5, gpt-4o), then
// an ollama vision entry. Merged default entries without keys
// never count — presence is not configuration. No route = zero
// deps; the tools capture first and deny only the description.
// A provider that fails to build yields zero deps (explicit
// misconfig already failed config validation at load).
// resolveAuxVision is the single route resolution auxVisionDeps
// and AuxVisionRoute (config show) share, so the printed route can
// never drift from the route the tools would use. Source is
// "explicit" or "auto-discovered"; when ok is false, reason says
// why no route resolved (never a secret).
func resolveAuxVision(cfg *config.Config) (entry config.ProviderConfig, providerName, modelName, source, reason string, ok bool) {
	if cfg == nil {
		return entry, "", "", "", "no config loaded", false
	}
	providerName, modelName, explicit := cfg.AuxVisionSettings()
	if explicit {
		var err error
		providerName, modelName, err = cfg.ResolveProviderModel(providerName, modelName)
		if err != nil {
			return entry, "", "", "", "explicit aux_vision does not resolve to a configured provider/model", false
		}
		var found bool
		entry, found = lookupEntry(cfg, providerName)
		if !found {
			return entry, "", "", "", "explicit aux_vision does not resolve to a configured provider/model", false
		}
		entry.Name = providerName
		// Pin rule (side_calls precedent): an explicit model
		// different from the entry's bypasses its free pool.
		if entry.FreePool != nil && entry.FreePool.Enabled &&
			!strings.EqualFold(strings.TrimSpace(modelName), entryModel(cfg, entry)) {
			fp := *entry.FreePool
			fp.Enabled = false
			entry.FreePool = &fp
		}
		entry.Model = modelName
		return entry, providerName, modelName, "explicit", "", true
	}
	var found bool
	entry, providerName, modelName, found = discoverAuxVision(cfg)
	if !found {
		return entry, "", "", "", "no keyed vision-capable provider entry to auto-discover (set \"aux_vision\" to pin a route)", false
	}
	return entry, providerName, modelName, "auto-discovered", "", true
}

// AuxVisionRoute reports the resolved aux-vision route for
// operator surfaces (`orion config show`): provider/model plus
// source ("explicit"/"auto-discovered"), or ok=false with the
// reason no route resolved. The provider build is checked too, so
// a route that would yield zero deps is reported as none, not
// claimed. No secret is ever returned.
func AuxVisionRoute(cfg *config.Config) (providerName, modelName, source, reason string, ok bool) {
	entry, providerName, modelName, source, reason, ok := resolveAuxVision(cfg)
	if !ok {
		return "", "", "", reason, false
	}
	if _, err := model.NewProvider(ModelProviderConfig(entry)); err != nil {
		return "", "", "", "resolved aux provider failed to build", false
	}
	return providerName, modelName, source, "", true
}

// auxVisionDeps builds the primary aux route (resolveAuxVision,
// unchanged) plus a fallback chain (token P5): every other
// discovered vision route in discovery order, deduped against
// the primary, skipping routes whose provider fails to build.
// One empty/error response no longer kills vision for the turn.
func auxVisionDeps(cfg *config.Config) tools.AuxVisionDeps {
	entry, providerName, modelName, _, _, ok := resolveAuxVision(cfg)
	if !ok {
		return tools.AuxVisionDeps{}
	}
	primary, ok := buildAuxVisionDeps(entry, providerName, modelName)
	if !ok {
		return tools.AuxVisionDeps{}
	}
	for _, route := range discoverAuxVisionRoutes(cfg) {
		if route.provider == providerName && route.model == modelName {
			continue
		}
		if fb, ok := buildAuxVisionDeps(route.entry, route.provider, route.model); ok {
			primary.Fallbacks = append(primary.Fallbacks, fb)
		}
	}
	return primary
}

func buildAuxVisionDeps(entry config.ProviderConfig, providerName, modelName string) (tools.AuxVisionDeps, bool) {
	provider, err := model.NewProvider(ModelProviderConfig(entry))
	if err != nil {
		return tools.AuxVisionDeps{}, false
	}
	// F33 route identity: endpoint + credential hash, never the
	// provider/model name and never the raw key. An empty base
	// URL means the provider kind's built-in default endpoint,
	// so that default is the endpoint identity; a changed key or
	// endpoint yields a new identity and is never benched by the
	// old route's 401/402.
	endpoint := strings.TrimSpace(entry.BaseURL)
	if endpoint == "" {
		endpoint = "default-endpoint:" + strings.ToLower(strings.TrimSpace(providerName))
	}
	credentials := append([]string{entry.APIKey}, entry.APIKeys...)
	return tools.AuxVisionDeps{
		Provider: providerName,
		Model:    modelName,
		RouteKey: tools.AuxVisionRouteKey(endpoint, credentials...),
		Describe: func(ctx context.Context, image []byte, mimeType, prompt string) (string, model.Usage, error) {
			resp, err := provider.Chat(ctx, model.ChatRequest{
				MaxTokens: 1024,
				Messages: []model.Message{
					{Role: "system", Content: "You describe screenshots accurately for a text-only assistant. Transcribe visible text exactly; never invent text, buttons or state you cannot see."},
					{Role: "user", Content: prompt, Images: []model.ImageContent{{Data: image, MIMEType: mimeType}}},
				},
			})
			if err != nil {
				if resp != nil {
					return "", resp.Usage, err
				}
				return "", model.Usage{}, err
			}
			return resp.Message.Content, resp.Usage, nil
		},
	}, true
}

func lookupEntry(cfg *config.Config, name string) (config.ProviderConfig, bool) {
	for k, e := range cfg.Providers {
		if strings.EqualFold(strings.TrimSpace(k), strings.TrimSpace(name)) {
			return e, true
		}
	}
	return config.ProviderConfig{}, false
}

func entryModel(cfg *config.Config, e config.ProviderConfig) string {
	if m := strings.TrimSpace(e.Model); m != "" {
		return m
	}
	return strings.TrimSpace(cfg.Model)
}

type auxVisionRoute struct {
	entry    config.ProviderConfig
	provider string
	model    string
}

func discoverAuxVision(cfg *config.Config) (config.ProviderConfig, string, string, bool) {
	routes := discoverAuxVisionRoutes(cfg)
	if len(routes) == 0 {
		return config.ProviderConfig{}, "", "", false
	}
	r := routes[0]
	return r.entry, r.provider, r.model, true
}

// discoverAuxVisionRoutes lists every auto-discoverable vision
// route in preference order: free-pool openrouter, then keyed
// deepseek/anthropic/openai, then ollama. The first is the
// primary when no explicit aux_vision is set; the rest form the
// fallback chain.
func discoverAuxVisionRoutes(cfg *config.Config) []auxVisionRoute {
	var routes []auxVisionRoute
	if e, ok := lookupEntry(cfg, "openrouter"); ok && e.FreePool != nil && e.FreePool.Enabled && e.HasAPIKey() {
		e.Name = "openrouter"
		e.Model = model.FreePoolModelName
		routes = append(routes, auxVisionRoute{e, "openrouter", model.FreePoolModelName})
	}
	for _, name := range []string{"deepseek", "anthropic", "openai", "ollama"} {
		e, ok := lookupEntry(cfg, name)
		if !ok {
			continue
		}
		m := entryModel(cfg, e)
		if !model.SupportsVision(name, m) {
			continue
		}
		if providerNeedsAPIKey(name) && !e.HasAPIKey() {
			continue
		}
		e.Name = name
		e.Model = m
		routes = append(routes, auxVisionRoute{e, name, m})
	}
	return routes
}

// ttsDeps converts the config's text_to_speech section to the
// tools-side local synthesizer (P2-8b). The backend/model stay
// resolved while the toggle is OFF so the tool's disabled
// error can name the configured backend; Enabled is the
// explicit toggle and nothing execs while it is false.
func ttsDeps(cfg *config.Config) tools.TTSDeps {
	s := cfg.TextToSpeechSettings()
	return tools.TTSDeps{
		Enabled:   s.Enabled,
		Backend:   s.Backend,
		Voice:     s.Voice,
		ModelDir:  s.ModelDir,
		Python:    s.Python,
		Command:   s.Command,
		OutputDir: s.OutputDir,
	}
}

// browserDeps converts the config's browser section to the
// tools-side browser configuration (P2-8c). Absent config
// converts to the zero deps: browser stays registered but gated
// off, and no browser process is ever launched.
func browserDeps(cfg *config.Config) tools.BrowserDeps {
	binary, noSandbox, enabled := cfg.BrowserSettings()
	sessionEnabled, bidiPort := cfg.BrowserSessionSettings()
	if !enabled && !sessionEnabled {
		return tools.BrowserDeps{}
	}
	return tools.BrowserDeps{
		Enabled:        enabled,
		Binary:         binary,
		NoSandbox:      noSandbox,
		SessionEnabled: sessionEnabled,
		BiDiPort:       bidiPort,
	}
}

// SpeechSynthesizer returns the gated local synthesizer the
// Telegram voice-reply pipeline speaks through (M-J2). It is
// disabled unless config text_to_speech.enabled is set —
// constructing it never enables synthesis, and the per-chat
// /voice toggle is checked separately by the gateway.
func (a *App) SpeechSynthesizer() *tools.SpeechSynthesizer {
	if a == nil || a.Config == nil {
		return tools.NewSpeechSynthesizer(tools.TTSDeps{}, tools.MediaDeps{})
	}
	return tools.NewSpeechSynthesizer(ttsDeps(a.Config), mediaDeps(a.Config))
}

// mediaDeps converts the config's media section to the
// tools-side MEDIA policy (M-J1 fix round 1): screenshot's
// send_to_user staging validates sendability against it
// before promising a media_tag the gateway would refuse.
func mediaDeps(cfg *config.Config) tools.MediaDeps {
	mc := cfg.Media.Resolve()
	return tools.MediaDeps{
		Configured: true,
		Enabled:    mc.Enabled,
		AllowDirs:  mc.AllowDirs,
		MaxBytes:   mc.MaxBytes,
		AccessMode: cfg.AccessMode,
	}
}

// BuildLocal loads config (default path when path == "") and wires the
// provider-free modules, mirroring Build's config/tools/memory/skills
// steps (including its skills error handling: a partially broken
// skills dir is logged, not fatal, and a stat failure other than
// "missing" is logged instead of silently skipped).
func BuildLocal(path string) (built *Local, buildErr error) {
	cfg, err := config.Load(path)
	if err != nil {
		return nil, fmt.Errorf("app: %w", err)
	}
	logger, el := newAppLogger(cfg)
	defer func() {
		if buildErr != nil && el != nil {
			_ = el.Close()
		}
	}()
	// Planning store persistence, as in Build: without this the
	// CLI's todo/task state stays in-memory and is lost on exit.
	// The store is created here and passed to the registry in
	// ToolDeps (the planning tools share it).
	planningStore := tools.NewPlanningStore("")
	if err := planningStore.SetDataDir(cfg.DataDir); err != nil {
		return nil, fmt.Errorf("app: planning store: %w", err)
	}
	registry, err := tools.DefaultRegistryWithDeps(tools.ToolDeps{
		AccessMode:            cfg.AccessMode,
		SandboxCfg:            cfg.Sandbox,
		TrustedEgressCIDRs:    cfg.TrustedEgressCIDRs,
		TrustedProxies:        cfg.TrustedProxies,
		PlanningStore:         planningStore,
		CronOverrideValidator: cronOverrideValidator(cfg),
		ImageGen:              imageGenDeps(cfg),
		TTS:                   ttsDeps(cfg),
		Browser:               browserDeps(cfg),
		Media:                 mediaDeps(cfg),
		AuxVision:             auxVisionDeps(cfg),
	})
	if err != nil {
		return nil, err
	}
	mem, err := memory.NewFileStore(cfg.DataDir)
	if err != nil {
		return nil, fmt.Errorf("app: memory: %w", err)
	}
	// MCP tools FIRST, as in Build: wireMCP registers the
	// mcp__<server>__<tool> tools on the registry before loadSkills
	// derives the known-tool set, so a skill whose ## Tools names
	// an MCP tool does not warn "unknown tool" (F-A21-9). BuildLocal
	// used to load skills first, so the CLI's runtime known-tool
	// set never contained MCP names even though the tools were
	// registered moments later. The manager is retained on the
	// Local and closed by Local.Close, so no server process is
	// left behind; the local commands never call a model, so the
	// servers are started for listing only.
	mcpMgr := wireMCP(cfg.DataDir, registry, logger)
	skillReg := loadSkills(cfg.DataDir, logger, knownToolNames(registry))
	if skillTool, err := tools.NewSkillTool(skillReg); err != nil {
		return nil, fmt.Errorf("app: skill tool: %w", err)
	} else if err := registry.Register(skillTool); err != nil {
		return nil, fmt.Errorf("app: register skill tool: %w", err)
	}
	return &Local{Config: cfg, Tools: registry, Memory: mem, Skills: skillReg, MCP: mcpMgr, Logger: logger, errLog: el}, nil
}

// wireMCP starts the MCP servers configured in <dataDir>/mcp.json
// and registers their tools on registry. It is shared by Build (the
// manager is retained on the App and closed at shutdown) and
// BuildLocal (listing only). It never returns an error and never
// fails the caller: a missing config means "no MCP configured"
// (nil manager), a malformed config is logged loudly and MCP stays
// off, a server that fails to start or list is recorded in
// StartErrors and skipped, and a registration failure is logged
// with the tools that did register kept. A bad mcp.json must never
// brick the daemon or a local command.
func wireMCP(dataDir string, registry *tools.Registry, logger *log.Logger) *mcp.Manager {
	m, err := mcp.StartManager(dataDir, logger)
	if err != nil {
		logger.Printf("mcp: disabled (%v)", err)
		return nil
	}
	if m == nil {
		return nil
	}
	for name, err := range m.StartErrors() {
		logger.Printf("mcp: server %q failed to start: %v", name, err)
	}
	if tools := m.Tools(); len(tools) > 0 {
		if err := registry.RegisterAll(tools); err != nil {
			// A duplicate name here is near-impossible (the
			// mcp__ prefix is distinct from built-ins and the
			// manager dedupes); log it and keep the tools that
			// did register rather than failing the build.
			logger.Printf("mcp: some tools failed to register: %v", err)
		}
	}
	return m
}

// knownToolNames returns the tool names registered on reg, plus
// "skill": the skill tool is registered right after loadSkills, so
// it is not listed yet, but a skill may always name it (the agent
// loop never blocks it). The daemon passes this into loadSkills so
// ## Tools validation (F-A17-14) knows the live tools — built-ins,
// subagent tools and MCP tools — instead of only the built-in set.
func knownToolNames(reg *tools.Registry) []string {
	names := []string{"skill"}
	if reg == nil {
		return names
	}
	for _, t := range reg.List() {
		names = append(names, t.Name())
	}
	return names
}

// applySkillWiring installs the skill registry and the M-I4
// lifecycle stats store on an agent. Every agent build/rebuild
// path must go through here: a site that sets only the registry
// silently stops lifecycle counting after a provider switch or
// chat-agent rebuild (the Audit 4 B P1-1 class).
func (a *App) applySkillWiring(agent *core.Agent) {
	if a == nil || agent == nil {
		return
	}
	agent.SetSkills(a.Skills)
	agent.SetSkillStats(a.SkillStats)
}

// ReloadSkills re-reads the skills directory without restarting
// the daemon (F-A17-15, wired to /skills reload): new/changed
// files load, removed files drop. The reload swaps the registry's
// contents in place, so the agent and the skill tool — which hold
// the same registry pointer — see the new skills on their next
// use, with no rebuild. A directory that cannot be read at all
// leaves the loaded skills untouched (see Registry.Reload).
func (a *App) ReloadSkills() (int, error) {
	if a == nil || a.Config == nil {
		return 0, errors.New("app: ReloadSkills called on uninitialised App")
	}
	if a.Skills == nil {
		return 0, errors.New("app: ReloadSkills: no skills registry")
	}
	return a.Skills.Reload(filepath.Join(a.Config.DataDir, "skills"))
}

// loadSkills loads skills from the user data dir ONLY
// (<dataDir>/skills) — never from the repo working directory, so a
// checked-out project can never smuggle skill instructions into the
// agent. Before loading it seeds the curated builtin defaults
// (M-D2) into that dir: first run only per default, never over a
// user file or edit, and a deleted default stays deleted (see
// skills.SeedDefaults). Seeding failure is logged, not fatal — the
// skills already on disk still load. A partially broken dir is
// likewise logged, not fatal. A stat failure other than "missing"
// (e.g. permission denied) is logged instead of silently skipped.
// knownTools extends the ## Tools validation set (F-A17-14):
// unknown names warn at load instead of silently never matching a
// tool. ReloadSkills deliberately does not re-seed: reload is a
// pure re-read of the directory as the user left it.
func loadSkills(dataDir string, logger *log.Logger, knownTools []string) *skills.Registry {
	reg := skills.NewRegistry()
	reg.SetKnownTools(knownTools)
	skillDir := filepath.Join(dataDir, "skills")
	// Seed only into an absolute data dir: an empty/relative
	// dataDir (config validation rejects it, but loadSkills must
	// not trust that) would otherwise create ./skills in whatever
	// directory the process happens to run from.
	if !filepath.IsAbs(skillDir) {
		logger.Printf("skills: not seeding builtin defaults into non-absolute data dir %q", dataDir)
	} else if res, err := skills.SeedDefaults(skillDir); err != nil {
		logger.Printf("skills: seeding builtin defaults failed: %v", err)
	} else if res.Seeded+res.Updated > 0 {
		logger.Printf("skills: seeded %d builtin default skills (%d updated) in %s", res.Seeded, res.Updated, skillDir)
	}
	if _, err := os.Stat(skillDir); err == nil {
		if _, err := reg.LoadDir(skillDir); err != nil {
			logger.Printf("skills: some skills failed to load: %v", err)
		}
	} else if !os.IsNotExist(err) {
		logger.Printf("skills: cannot stat skills dir %s: %v", skillDir, err)
	}
	return reg
}

// Close releases the local state's memory store and stops any MCP
// servers started by BuildLocal. It is safe on a nil or
// partially-built Local.
func (l *Local) Close() error {
	if l == nil {
		return nil
	}
	var errs []error
	if l.MCP != nil {
		if err := l.MCP.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	if l.Memory != nil {
		if err := l.Memory.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	if l.errLog != nil {
		if err := l.errLog.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// truncateRunes shortens s to at most n runes, appending "..." when it
// truncates. Truncating by runes (not bytes) keeps the result valid
// UTF-8: a byte slice at an arbitrary offset can split a multi-byte
// rune, which the old detail[:200] byte truncation did.
func truncateRunes(s string, n int) string {
	runes := []rune(s)
	if len(runes) <= n {
		return s
	}
	return string(runes[:n]) + "..."
}

// Handle runs one user input through the agent and audits the turn.
// It is the shared handler for the CLI channel and the Telegram gateway:
// same agent, same memory, whichever channel the input came from.
//
// The audited detail is redacted BEFORE truncation: truncating first
// could cut a secret in half, leaving a fragment that no longer matches
// any secret pattern and would land in the audit log in the clear.
func (a *App) Handle(ctx context.Context, input string) (string, error) {
	reply, _, err := a.HandleWithStats(ctx, input)
	return reply, err
}

// HandleWithStats is Handle plus the turn's TurnStats, so the CLI
// can render the same tokens+cache footer Telegram shows — a CLI
// proof turn's token count is readable from the CLI output
// itself, including on a ceiling/same-error stop (stats are
// captured from TurnFinished, which fires on every exit path).
// The turn is metered to budget bucket 0 (locks 6b, D5(i)):
// pre-flight Check with projection, mid-turn abort, post-turn
// record — the same enforcement runChatTurn gives Telegram
// chats, so a finite daily cap can no longer be bypassed by
// running the turn from the CLI instead.
func (a *App) HandleWithStats(ctx context.Context, input string) (string, *core.TurnStats, error) {
	if a == nil || a.agent() == nil {
		err := errors.New("app: Handle called on uninitialised App (nil Agent)")
		// Global-path refusal (slice 7): the turn never ran, so
		// it writes the refused record on chat 0 instead of
		// vanishing from the failure baseline. Nil-safe.
		a.logTurnRefused(0, err)
		return "", nil, err
	}
	// Serialise global turns (locks 6b): the mid-turn budget
	// hook lives on the shared global agent, so concurrent
	// global turns must not overwrite/clear each other's hook.
	// Lock 0 is never a Telegram chat; per-chat turns take
	// their own locks and are unaffected.
	lock := a.turnLock(globalBudgetChatID)
	lock.Lock()
	defer lock.Unlock()
	// Capture the agent once: the budget hook, skill/hook
	// re-assertion and the run itself must all land on the
	// same agent even if a provider switch lands mid-turn.
	agent := a.agent()
	clearBudgetCheck, err := a.checkGlobalTurnBudget(agent, input)
	if err != nil {
		a.logTurnRefused(globalBudgetChatID, err)
		return "", nil, err
	}
	defer clearBudgetCheck()
	// Re-assert the skill registry on the current agent: a provider
	// switch rebuilds the agent (see SwitchProvider), and the
	// rebuild path must not silently drop skill discovery. This is
	// idempotent — SetSkills just installs the pointer.
	a.applySkillWiring(agent)
	// Same for the hook bus: a provider switch rebuilds the agent
	// (see SwitchProvider in commands.go, which does not re-apply
	// hooks itself), so re-assert it here on every turn — a switch
	// must never silently drop the hook policy.
	agent.SetHooks(a.Hooks)
	// M-D4: attribute mistake-ledger findings from this turn to
	// the live global session.
	ctx = a.withGlobalMistakeSource(ctx)
	// Vision gate (F-M2R-3): mark the run context with the
	// provider/model, so ground/screenshot refuse the capture on
	// a model that cannot see images instead of returning an
	// image the model can never read.
	providerName := ""
	if p := a.provider(); p != nil {
		providerName = p.Name()
	}
	ctx = tools.WithVisionInfo(ctx, providerName, a.activeModel())
	// F-M2R-32: also tell the tools directly whether this model
	// can see images, so ground refuses vision_only on a
	// non-vision model instead of returning an unusable image
	// as a coverage mode.
	ctx = tools.WithVisionSupport(ctx, model.SupportsVision(a.defaultProviderName(), a.activeModel()))
	// M-A1 (P1-4, P2-20): capture the TurnFinished stats with a
	// per-run handler — exactly the mechanism HandleStream uses —
	// so this global path (`orion run`, `orion chat`) logs the
	// turn's usage like the per-chat path. The handler only
	// observes: RunWithEventHandler behaves exactly like Run
	// otherwise, and no agent-wide handler is installed on the
	// global agent in production, so no events are diverted.
	var stats *core.TurnStats
	reply, err := agent.RunWithEventHandler(ctx, input, func(ev core.ProgressEvent) {
		if ev.Kind == core.EventTurnFinished {
			servingProvider, servingModel := ev.ServingProvider, ev.ServingModel
			if servingProvider == "" {
				servingProvider = providerName
			}
			if servingModel == "" {
				servingModel = a.activeModel()
			}
			stats = &core.TurnStats{
				Provider:                 servingProvider,
				Model:                    servingModel,
				Tokens:                   ev.Usage.TotalTokens,
				PromptTokens:             ev.Usage.PromptTokens,
				CompletionTokens:         ev.Usage.CompletionTokens,
				SubagentTokens:           ev.SubagentTokens,
				SideTokens:               ev.SideTokens,
				CacheHitTokens:           ev.Usage.CacheHit(),
				CacheReported:            ev.Usage.CacheReported,
				CacheCoveredPromptTokens: ev.Usage.CoveredPrompt(),
				CachePromptTokens:        ev.Usage.CachePrompt(),
				Steps:                    ev.Step,
				Duration:                 ev.Duration,
				MemoriesUsed:             ev.MemoriesUsed,
				ToolCalls:                ev.ToolCalls,
				GateDeniedCalls:          ev.GateDeniedCalls,
				ToolErrors:               ev.ToolErrors,
				FallbackHops:             ev.FallbackHops,
				ProviderUsage:            ev.ProviderUsage,
				ServingUsage:             ev.ServingUsage,
				ServingModels:            ev.ServingModels,
				UsageSource:              ev.UsageSource,
				EstimatedTokens:          ev.EstimatedTokens,
				UsageDelta:               ev.UsageDelta,
				EstPromptTokens:          ev.EstPromptTokens,
				SoftStepBudget:           ev.SoftStepBudget,
				HistoryTokens:            ev.HistoryTokens,
				RecallItems:              ev.RecallItems,
				RevealedTools:            ev.RevealedTools,
				ToolResultBytes:          ev.ToolResultBytes,
				ToolResultMaxBytes:       ev.ToolResultMaxBytes,
				ToolCapHits:              ev.ToolCapHits,
				ToolBytesSaved:           ev.ToolBytesSaved,
				FirstCall:                ev.FirstCall,
			}
		}
	})
	// Chat 0 is the global (non-chat) turn path: `orion run` and
	// `orion chat` have no chat ID. Record the spend to bucket
	// 0 first (locks 6b; even on error — the tokens were
	// spent), then log it.
	a.recordGlobalTurnUsage(ctx, stats)
	a.stampTrustState(stats)
	a.logTurnUsage(0, stats, err)
	if a.Audit != nil {
		_, _ = a.Audit.Append("user", "agent_run", truncateRunes(security.RedactSecrets(input), 200))
	}
	return reply, stats, err
}

// stampTrustState fills the trust-state fields (M-G5) from the
// effective config: sandbox state as loaded (config file +
// ORION_SANDBOX env already applied by config.Load), redaction
// always on (security.RedactSecrets has no off switch), stamped
// unless footer_trust_state=false. The state is log-only now
// (turn log sandbox=/redaction= tags; the reply footer shows
// tokens + cache hit, plus the routed model on custom
// aggregator turns). Nil stats/config is a no-op.
func (a *App) stampTrustState(stats *core.TurnStats) {
	if stats == nil || a == nil || a.Config == nil {
		return
	}
	stats.TrustState = a.Config.FooterTrustState == nil || *a.Config.FooterTrustState
	stats.SandboxOn = a.Config.Sandbox.Enabled
	// Enabled-but-unavailable must not render as "on" (M-G5 fix
	// round 1, P3): sandbox.Available probes once and caches for
	// the process lifetime, so this is cheap after first use.
	stats.SandboxUnavailable = stats.TrustState && stats.SandboxOn && !sandbox.Available()
	stats.RedactionOn = true
}

// auditDecisionRecorder builds the M-G5 approval-decision recorder
// shared by the parent gate and subagent child gates: one
// approval_decision audit append per decision (tool, decision,
// source, chat — never arguments). Recording is fail-open by
// design: a failed append is logged, never silent, and never
// changes the decision itself — a broken audit log must not wedge
// approvals, and the gap stays visible in the daemon log.
func auditDecisionRecorder(audit *security.AuditLog, logger *log.Logger) func(permissions.DecisionRecord) {
	return func(rec permissions.DecisionRecord) {
		decision := "denied"
		if rec.Approved {
			decision = "approved"
		}
		detail := security.FormatApprovalDecisionDetail(rec.Tool, decision, rec.Source, rec.ChatID)
		if _, err := audit.Append("system", security.ApprovalDecisionAction, detail); err != nil && logger != nil {
			logger.Printf("audit: record approval decision for tool %q failed: %v", rec.Tool, err)
		}
	}
}

// NewPermissionGate builds the permission/confirmation gate
// (P1-O2) shared by every Telegram entrypoint (F-A6-3): oriond,
// `orion daemon` and `orion telegram poll` all call this one
// constructor instead of each wiring a gate (or, as before rc11,
// forgetting to). Rules persist under the data dir
// (permissions.json, 0600); a load error is logged and the gate
// starts with no rules rather than refusing startup. The prompter
// is the caller's: it sends the approval prompt on that
// entrypoint's gateway. The gate is installed on the app
// (SetPermissionGate) before it is returned, so per-chat agents
// built afterwards carry it, and the global agent gets it now.
// A nil prompter builds a gate that denies every gated call
// (fail closed). Callers must still install their callback
// handler on the gateway, or approvals can never be answered.
func (a *App) NewPermissionGate(prompter permissions.Prompter) (*permissions.Gate, error) {
	return a.newPermissionGate(prompter, true)
}

// NewCLIPermissionGate builds the permission gate for the local
// CLI entrypoints (`orion run`, `orion chat` — audit F-03;
// `orion tools exec` via Local.NewCLIPermissionGate — F-26). It
// shares the Telegram constructor's audit recorder, logger and
// install step, but deliberately carries NO rule store and NO
// pending-card store:
//
//   - No rules: every destructive/network call prompts (or is
//     auto-approved only by an explicit --yes, or denied on a
//     non-TTY stdin — the caller's prompter decides). A standing
//     "always allow" tapped on Telegram, including a legacy
//     global rule, must never silently auto-approve a local CLI
//     call the operator did not just approve, and the terminal
//     approver persists no rule of its own.
//   - No card store: a CLI run must never restore, expire or
//     forget Telegram approval cards, and a terminal prompt is
//     answered in-process or not at all — persisting it for a
//     later daemon restart would only record a decision for a
//     turn that no longer exists.
//
// Tool classes are installed here from the registry: the Telegram
// path installs them in messaging.WireTelegram, which the CLI
// never calls.
func (a *App) NewCLIPermissionGate(prompter permissions.Prompter) (*permissions.Gate, error) {
	return a.newPermissionGate(prompter, false)
}

// buildCLIGate is the one CLI-gate construction core shared by
// App.NewCLIPermissionGate (run/chat) and
// Local.NewCLIPermissionGate (tools exec, F-26), so the two
// surfaces cannot drift: no rule store, no pending-card store,
// access mode + egress identity resolver from config, tool
// classes from the registry (MCP mcp__* tools classify
// ClassNetwork by prefix), decision recorder into the audit log
// when one is open.
func buildCLIGate(cfg *config.Config, registry *tools.Registry, audit *security.AuditLog, logger *log.Logger, prompter permissions.Prompter) *permissions.Gate {
	gate := permissions.NewGate(nil, prompter)
	gate.SetAccessMode(cfg.AccessMode)
	// Egress slice 4 (D5): script forms resolve/hash/scan at gate
	// time in the tools layer (sandbox view owner) so the card
	// binds the exact bytes and the exec seam can re-check them.
	gate.SetIdentityResolver(tools.NewEgressIdentityResolver(cfg.Sandbox, cfg.AccessMode))
	if registry != nil {
		gate.SetToolClasses(registry.ToolClasses())
	}
	// M-G5: every approval decision lands in the hash-chained
	// audit log (tool, decision, source, chat — never arguments).
	if audit != nil {
		gate.SetDecisionRecorder(auditDecisionRecorder(audit, logger))
	}
	gate.SetLogger(logger)
	return gate
}

// NewCLIPermissionGate builds the CLI permission gate for
// `orion tools exec` (F-26) on the provider-free Local: the same
// gate shape as run/chat (buildCLIGate), so a gated tool prompts
// on the terminal, auto-approves only under an explicit --yes
// (the caller's prompter decides), and is denied fail-closed on
// a non-TTY stdin — a script invoking the binary can no longer
// run file_write/shell_exec/MCP ungated. The audit log is opened
// lazily here (best-effort, logged, never blocking — Build's
// policy) so read-only local commands stay side-effect-free;
// AuditToolsExec then records each invocation. There is no
// spawn carder: subagent_spawn through tools exec has no role
// executor in the Local and prompts with the generic summary.
func (l *Local) NewCLIPermissionGate(prompter permissions.Prompter) (*permissions.Gate, error) {
	if l == nil || l.Config == nil {
		return nil, errors.New("app: NewCLIPermissionGate called on uninitialised Local (nil Config)")
	}
	if l.Audit == nil && l.Config.DataDir != "" {
		audit, err := security.NewAuditLog(filepath.Join(l.Config.DataDir, "audit.jsonl"))
		if err != nil {
			if l.Logger != nil {
				l.Logger.Printf("audit: disabled (%v)", err)
			}
		} else {
			l.Audit = audit
		}
	}
	return buildCLIGate(l.Config, l.Tools, l.Audit, l.Logger, prompter), nil
}

// AuditToolsExec records one `orion tools exec` invocation in
// the hash-chained audit log (F-26): tool + outcome only, never
// arguments. Gated decisions are ALSO recorded by the gate's
// decision recorder; this entry is what covers safe tools (no
// approval decision happens) and ties the outcome to the exec.
// A nil audit log (open failed, already logged) is a no-op.
func (l *Local) AuditToolsExec(tool, outcome string) error {
	if l == nil || l.Audit == nil {
		return nil
	}
	detail := fmt.Sprintf("tool=%s outcome=%s", permissions.NormalizeToolName(tool), outcome)
	_, err := l.Audit.Append("system", "tools_exec", detail)
	return err
}

// newPermissionGate is the shared gate constructor. telegram=true
// is the daemon shape (persisted per-chat rules, pending-card
// store, cron rule warning); telegram=false is the CLI shape
// above. The decision recorder and logger wiring are identical,
// so CLI decisions land in the same hash-chained audit log.
func (a *App) newPermissionGate(prompter permissions.Prompter, telegram bool) (*permissions.Gate, error) {
	if a == nil || a.Config == nil {
		return nil, errors.New("app: NewPermissionGate called on uninitialised App (nil Config)")
	}
	if !telegram {
		// CLI shape: the shared buildCLIGate core (also used by
		// Local for `tools exec`, F-26), plus the App-only spawn
		// carder and install step.
		gate := buildCLIGate(a.Config, a.Tools, a.Audit, a.Logger, prompter)
		// S6a: a subagent_spawn that names a role gets the
		// resolved role card (tools, scopes, budget, model,
		// shell/sandbox flags) and — when the role can do
		// destructive work — prompts every time and never
		// honours/persists an "always allow" rule.
		gate.SetSpawnCarder(a.spawnCard)
		a.SetPermissionGate(gate)
		return gate, nil
	}
	rulePath := ""
	if a.Config.DataDir != "" {
		rulePath = filepath.Join(a.Config.DataDir, "permissions.json")
	}
	ruleStore := permissions.NewRuleStore(rulePath)
	if err := ruleStore.LoadError(); err != nil && a.Logger != nil {
		a.Logger.Printf("permissions: file unusable, starting with no rules: %v", err)
	}
	gate := permissions.NewGate(ruleStore, prompter)
	gate.SetAccessMode(a.Config.AccessMode)
	// Egress slice 4 (D5): script forms resolve/hash/scan at gate
	// time in the tools layer (sandbox view owner) so the card
	// binds the exact bytes and the exec seam can re-check them.
	gate.SetIdentityResolver(tools.NewEgressIdentityResolver(a.Config.Sandbox, a.Config.AccessMode))
	// S6a spawn carder: see the CLI branch above.
	gate.SetSpawnCarder(a.spawnCard)
	// M-G5: every approval decision lands in the hash-chained
	// audit log (tool, decision, source, chat — never arguments),
	// so `orion audit approvals` can list recent decisions and
	// `orion audit verify` covers them.
	if a.Audit != nil {
		gate.SetDecisionRecorder(auditDecisionRecorder(a.Audit, a.Logger))
	}
	// Gate diagnostics (e.g. a failed approval-card send) go
	// through the app logger so the error-log tee captures them
	// (M-F8 review P2-2). Nil Logger is ignored by the setter.
	gate.SetLogger(a.Logger)
	// M-F9: pending approval/question cards persist across restart
	// in one signed 0600 store under the data dir; restore/resolve
	// entries go to the hash-chained audit log when one is open.
	if telegram && a.Config.DataDir != "" {
		cardStore := permissions.NewPendingCardStore(filepath.Join(a.Config.DataDir, "pending-cards.json"))
		if a.Audit != nil {
			cardStore.SetAudit(func(action, detail string) {
				_, _ = a.Audit.Append("system", action, detail)
			})
		}
		gate.SetPendingCardStore(cardStore)
	}
	a.SetPermissionGate(gate)
	// F-C3: the cron_schedule tool warns at schedule time when
	// this chat holds persisted "always allow" rules for gated
	// tools — rules a scheduled turn now ignores. Wired here,
	// in the one shared constructor, so every entrypoint that
	// builds a gate (oriond, `orion daemon`, `orion telegram
	// poll`) warns from the same live store. A nil registry (a
	// hand-built App) is a no-op inside the setter.
	if telegram {
		tools.SetCronScheduleRuleStore(a.Tools, ruleStore)
	}
	return gate, nil
}

// Close shuts the app down: subagents first, then the per-chat
// agents (P1-O3 — each saves its chat store and closes only that
// store), then the global agent (which saves and closes the shared
// memory), then the MCP servers. It is safe on a zero or
// partially-built App: nil subagents/agent are skipped instead of
// panicking.
func (a *App) Close() error {
	if a == nil {
		return nil
	}
	if a.Subagents != nil {
		a.Subagents.Shutdown()
	}
	var errs []error
	if err := a.closeChatAgents(); err != nil {
		errs = append(errs, err)
	}
	if a.Agent != nil {
		if err := a.Agent.Shutdown(); err != nil {
			errs = append(errs, err)
		}
	}
	// Retry pending budget deltas (locks S2): after subagent,
	// chat-agent and global-agent shutdown so shutdown-turn
	// Records are included, before MCP/errLog close. Save is
	// retry-pending only — nothing pending writes nothing.
	if a.Budget != nil {
		if err := a.Budget.Save(); err != nil {
			errs = append(errs, err)
		}
	}
	// Release the global live transcript after the agent stops
	// appending to it (per-chat S6 caller audit; per-chat
	// transcripts close in closeChatAgents). Nil it so a
	// re-wire after an in-process restart reopens cleanly
	// instead of reusing a closed handle.
	if a.globalTranscript != nil {
		if err := a.globalTranscript.Close(); err != nil {
			errs = append(errs, err)
		}
		a.globalTranscript = nil
	}
	// MCP servers last: a turn in flight (or a subagent) may still
	// be calling one while the agents shut down, and killing the
	// servers first would turn those calls into errors.
	if a.MCP != nil {
		if err := a.MCP.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	// Flush debounced skill-lifecycle counters (tool calls,
	// blocked, failed invokes) so shutdown does not lose the
	// final window.
	if a.SkillStats != nil {
		if err := a.SkillStats.Flush(); err != nil {
			errs = append(errs, err)
		}
	}
	if a.errLog != nil {
		if err := a.errLog.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
