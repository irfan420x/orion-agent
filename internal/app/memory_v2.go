// Memory v2 wiring: the typed-memory adapter for core's recall v2,
// and the App-level helpers the Telegram /memory and /compress
// commands use.
//
// The adapter maps memory.TypedStore onto the typed-memory source
// interface core's recall v2 expects. The interface is unexported in
// core, so it is satisfied structurally here: the adapter's methods
// match it exactly, and core's SetTypedMemorySource accepts the
// adapter without this package naming the interface.
package app

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/irfan/orion/internal/config"
	"github.com/irfan/orion/internal/core"
	"github.com/irfan/orion/internal/memory"
	"github.com/irfan/orion/internal/review"
)

// typedStoreAdapter adapts *memory.TypedStore to core's typed-memory
// source. Stale memories are filtered out of ListTypedMemories so
// drift-verified-stale memories are never re-surfaced, even across
// restarts; LoadTypedMemory still loads them (the /memory listing
// shows stale memories until the user forgets them).
type typedStoreAdapter struct {
	ts *memory.TypedStore
}

func newTypedStoreAdapter(ts *memory.TypedStore) *typedStoreAdapter {
	return &typedStoreAdapter{ts: ts}
}

// ListTypedMemories returns all non-stale typed memories, converting
// memory.TypedMemory to core's shape (Type as a plain string; Path is
// unused by recall and left empty).
func (a *typedStoreAdapter) ListTypedMemories() ([]core.TypedMemory, error) {
	if a == nil || a.ts == nil {
		return nil, fmt.Errorf("app: typed memory store unavailable")
	}
	ms, err := a.ts.List()
	if err != nil {
		return nil, err
	}
	out := make([]core.TypedMemory, 0, len(ms))
	for _, m := range ms {
		if m.Stale {
			continue
		}
		out = append(out, core.TypedMemory{
			Name:        m.Name,
			Description: m.Description,
			Type:        string(m.Type),
			Body:        m.Body,
			Provenance:  string(m.Provenance),
			UpdatedAt:   m.UpdatedAt,
		})
	}
	return out, nil
}

// LoadTypedMemory loads one typed memory by name.
func (a *typedStoreAdapter) LoadTypedMemory(name string) (core.TypedMemory, error) {
	if a == nil || a.ts == nil {
		return core.TypedMemory{}, fmt.Errorf("app: typed memory store unavailable")
	}
	m, found, err := a.ts.Load(name)
	if err != nil {
		return core.TypedMemory{}, err
	}
	if !found {
		return core.TypedMemory{}, fmt.Errorf("app: typed memory %q not found", name)
	}
	return core.TypedMemory{
		Name:        m.Name,
		Description: m.Description,
		Type:        string(m.Type),
		Body:        m.Body,
		Provenance:  string(m.Provenance),
		UpdatedAt:   m.UpdatedAt,
	}, nil
}

// MarkTypedMemoryStale persists the drift-verified stale marker for a
// memory. core's Agent calls this (best-effort) through the same
// interface check when drift verification condemns a memory.
func (a *typedStoreAdapter) MarkTypedMemoryStale(name string) error {
	if a == nil || a.ts == nil {
		return fmt.Errorf("app: typed memory store unavailable")
	}
	return a.ts.MarkStale(name)
}

// mistakeLedgerAdapter adapts *review.Ledger to core's
// mistake-recorder interface (structural, like typedStoreAdapter:
// core names no review types).
type mistakeLedgerAdapter struct {
	ledger *review.Ledger
	// store is the proposal store the ledger writes to, shared
	// with the review trigger/cards so one in-process Store (one
	// mutex) serves every proposal path in the daemon (M-I3).
	store *review.Store
	// onProposed, when set, is called with each NEW pending
	// proposal a finding creates (threshold crossing or
	// re-proposal), so the app can deliver an approve/deny card
	// (M-I3). Set once at wiring time by the review loop; nil
	// means proposals wait for `orion review list` / the nightly
	// delivery sweep. Guarded by mu (M-I3 fix 1 P3: the wiring
	// write raced RecordMistake reads) and always invoked
	// ASYNCHRONOUSLY (P2-7: card delivery must never block the
	// user turn that recorded the finding).
	mu         sync.RWMutex
	onProposed func(review.Proposal)
}

func (a *mistakeLedgerAdapter) setOnProposed(fn func(review.Proposal)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.onProposed = fn
}

func (a *mistakeLedgerAdapter) proposedHook() func(review.Proposal) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.onProposed
}

func (a *mistakeLedgerAdapter) RecordMistake(kind, subject, rule, how, source string) error {
	if a == nil || a.ledger == nil {
		return fmt.Errorf("app: mistake ledger unavailable")
	}
	// Never-store guard (M-I3): an extracted user correction can
	// name a secret ("don't use the wifi password …"). Such a
	// finding is dropped here, before the ledger persists its
	// subject/rule to disk — silently, like every best-effort
	// finding, and with no content logged. This only CALLS the
	// existing gate; the gate code is frozen (M-I1).
	if _, refused := memory.NeverStoreCategoryFields(subject, rule, how); refused {
		return nil
	}
	res, err := a.ledger.Record(review.Finding{
		Kind: kind, Subject: subject, Rule: rule, How: how, Source: source,
	})
	if err == nil && res.Proposed && a.store != nil {
		if hook := a.proposedHook(); hook != nil {
			// Async (P2-7/F37): delivery (a Telegram send) must
			// not block the turn, and neither may the proposal
			// fetch that precedes it — store.Get scans under
			// the store mutex, so doing it on the caller path
			// coupled ledger-write timing to notifier/store
			// contention. The record is already persisted by
			// ledger.Record above; fetch + hook run in the
			// goroutine. A failed fetch leaves the proposal
			// for the nightly sweep, as before. The hook
			// bounds its context; claim-before-send in
			// deliverProposal keeps this exactly-once against
			// the sweep.
			store, id := a.store, res.ProposalID
			go func() {
				if p, gerr := store.Get(id); gerr == nil {
					hook(p)
				}
			}()
		}
	}
	return err
}

// wireMistakeLedger opens the deterministic mistake ledger
// (M-D4) over the M-D1 proposal store — but only under the same
// opt-in as the background-review loop
// (background_review.enabled, default OFF): an owner who never
// enabled review must not find ledger proposals waiting in
// `orion review list`, and a disabled wiring creates no review
// directory at all. Best-effort like the rest of Memory v2: a
// failure logs and returns nil (findings are then discarded, as
// before M-D4), never failing startup.
func wireMistakeLedger(logger *log.Logger, dataDir string, enabled bool) *mistakeLedgerAdapter {
	if !enabled {
		return nil
	}
	store, err := review.NewStore(dataDir)
	if err != nil {
		if logger != nil {
			logger.Printf("memory: mistake ledger unavailable (%v); repeated-mistake proposals disabled", err)
		}
		return nil
	}
	ledger, err := review.NewLedger(store)
	if err != nil {
		if logger != nil {
			logger.Printf("memory: mistake ledger unavailable (%v); repeated-mistake proposals disabled", err)
		}
		return nil
	}
	if logger != nil {
		logger.Printf("memory: mistake ledger wired (deterministic, threshold %d distinct sessions; proposals are owner-gated)", review.MistakeThreshold)
	}
	return &mistakeLedgerAdapter{ledger: ledger, store: store}
}

// wireMemoryV2 opens the typed-memory layer (migrating the JSON facts
// into typed files on first open) and the session log, and wires both
// into the agent. Every step is best-effort: a failure degrades to v1
// recall rather than failing startup — the daemon must stay up even
// if the typed layer cannot open. It returns the opened layers (nil
// when unavailable) for the App to keep for the Telegram commands,
// plus the typed-store adapter the parent agent uses — subagent
// children get a read-only view over the same adapter (see
// readOnlyTypedSource in subagent.go), never the adapter itself,
// because the adapter can persist stale markers. The fourth return
// is the drift root (the repo root when discoverable, "" otherwise —
// driftCheck then falls back to the process working directory).
// The fifth is the M-D4 mistake-ledger recorder (nil unless
// background_review is enabled — see wireMistakeLedger).
// The wiring itself lives in applyMemoryV2Wiring, shared with
// SwitchProvider, so a provider switch never silently drops Memory
// v2 (Audit 4 B P1-1).
func wireMemoryV2(logger *log.Logger, dataDir string, mem *memory.FileStore, agent *core.Agent, reviewEnabled bool, hybridRetrieval bool) (*memory.TypedStore, *memory.SessionLog, *typedStoreAdapter, string, *mistakeLedgerAdapter) {
	var ts *memory.TypedStore
	var typedAdapter *typedStoreAdapter
	if store, err := memory.NewTypedStore(dataDir); err != nil {
		logger.Printf("memory: typed store unavailable (%v); typed recall disabled", err)
	} else {
		ts = store
	}
	if ts != nil {
		typedAdapter = newTypedStoreAdapter(ts)
	}
	var slog *memory.SessionLog
	if l, err := memory.NewSessionLog(dataDir); err != nil {
		logger.Printf("memory: session log unavailable (%v); session extraction disabled", err)
	} else {
		slog = l
	}
	// Backfill (M-D3): promote v1 facts + the global session-
	// extraction log into typed memories at startup. Idempotent
	// (slug + content-hash dedup), so this is a no-op once done.
	// The counts are ALWAYS logged: the pre-M-D3 migration result
	// was discarded, which is how an empty typed store stayed
	// invisible. Per-chat session logs are deliberately NOT
	// promoted here — session memory is per-chat by design (see
	// chats.go); the owner can include them explicitly via
	// `orion memory backfill --include-chat-sessions`.
	if ts != nil {
		opts := memory.BackfillOptions{Facts: mem}
		if slog != nil {
			opts.SessionPaths = []string{slog.Path()}
		}
		rep, err := ts.Backfill(opts)
		if err != nil {
			logger.Printf("memory: typed backfill failed (%v); typed recall continues with existing memories", err)
		} else {
			logger.Printf("memory: typed backfill created=%d skipped=%d duplicate=%d redacted=%d malformed=%d",
				rep.Created, rep.Skipped, rep.Duplicate, rep.Redacted, rep.Malformed)
		}
	}
	driftRoot := findDriftRoot(logger)
	recorder := wireMistakeLedger(logger, dataDir, reviewEnabled)
	applyMemoryV2WiringTo(agent, typedAdapter, slog, driftRoot, recorder, hybridRetrieval)
	return ts, slog, typedAdapter, driftRoot, recorder
}

// applyMemoryV2WiringTo is the single shared wiring step: the
// typed-memory source, the session-memory appender, the drift
// root and the mistake-ledger recorder, applied to agent.
// wireMemoryV2 uses it for the first agent; App.applyMemoryV2Wiring
// uses it for every replacement agent built by SwitchProvider, and
// the per-chat agent builders use it with the chat's own session
// log. A nil layer is skipped — wiring is best-effort, never fatal.
func applyMemoryV2WiringTo(agent *core.Agent, typedAdapter *typedStoreAdapter, slog *memory.SessionLog, driftRoot string, recorder *mistakeLedgerAdapter, hybridRetrieval bool) {
	if agent == nil {
		return
	}
	if typedAdapter != nil {
		agent.SetTypedMemorySource(typedAdapter)
	}
	if slog != nil {
		agent.SetSessionMemoryAppender(slog)
	}
	if driftRoot != "" {
		agent.SetDriftRoot(driftRoot)
	}
	if recorder != nil {
		agent.SetMistakeRecorder(recorder)
	}
	// M-I2 hybrid retrieval follows the config on every
	// (re)wiring, so a provider/chat agent rebuild never
	// silently drops or enables it.
	agent.SetHybridRetrieval(hybridRetrieval)
}

// applyMemoryV2Wiring re-applies the Memory v2 wiring to agent: the
// typed-memory source, the session-memory appender and the drift
// root. Build applies it to the first agent via wireMemoryV2;
// SwitchProvider applies it to every replacement agent, so typed
// recall, feedback injection, drift checking and session extraction
// survive a /model switch (Audit 4 B P1-1). A nil layer is skipped,
// exactly as in wireMemoryV2 — wiring is best-effort, never fatal.
func (a *App) applyMemoryV2Wiring(agent *core.Agent) {
	if a == nil {
		return
	}
	applyMemoryV2WiringTo(agent, a.typedAdapter, a.sessionLog, a.driftRoot, a.mistakeRecorder, a.Config.HybridRetrievalEnabled())
}

// findDriftRoot locates the repo root for drift verification: the
// nearest ancestor of the working directory containing a go.mod.
// The daemon starts in the repo checkout, so this is the tree drift
// should verify against; when no go.mod is found (CLI run from
// elsewhere) it returns "" and driftCheck falls back to the working
// directory, as before. The root is logged so a wrong-tree
// verification is visible, not silent (Audit 4 B P2-5's accident —
// drift verified against cwd only because the daemon happened to
// start in the repo — is now explicit).
func findDriftRoot(logger *log.Logger) string {
	wd, err := os.Getwd()
	if err != nil {
		return ""
	}
	dir := wd
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			if logger != nil {
				logger.Printf("memory: drift root %s", dir)
			}
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}

// withGlobalMistakeSource marks ctx with the CLI/global session
// identity for mistake-ledger attribution (M-D4): findings from
// this turn count toward that session, distinct from every other
// session/chat. No live session id leaves ctx unmarked and core
// falls back to its per-agent source.
func (a *App) withGlobalMistakeSource(ctx context.Context) context.Context {
	if a == nil || a.mistakeRecorder == nil {
		return ctx
	}
	if id := a.CurrentSessionID(); id != "" {
		return core.WithMistakeSource(ctx, "session:"+id)
	}
	return ctx
}

// TypedMemories lists the typed memories (nil store degrades to an
// empty list, so hand-built Apps without Memory v2 wiring still work).
func (a *App) TypedMemories() ([]memory.TypedMemory, error) {
	if a == nil || a.typedStore == nil {
		return nil, nil
	}
	return a.typedStore.List()
}

// ForgetTypedMemory deletes the typed memory named name and returns
// the name. A missing typed store is an error (unlike the listing,
// forgetting must not silently pretend it worked).
func (a *App) ForgetTypedMemory(name string) (string, error) {
	if a == nil || a.typedStore == nil {
		return "", fmt.Errorf("app: typed memory store unavailable")
	}
	if err := a.typedStore.Delete(name); err != nil {
		return "", err
	}
	return name, nil
}

// SaveFeedbackMemory creates a feedback memory from an explicit
// user confirmation — the ONLY way a feedback memory is created
// (Audit 4 A P1-3). The model never calls this: it is wired to the
// /memory feedback command, so a standing rule enters the store
// only when the user types it themselves. The memory is built by
// NewFeedbackMemory, which marks it user provenance, and
// TypedStore.Save enforces the same rule at the store layer.
func (a *App) SaveFeedbackMemory(name, rule, why, how string) (string, error) {
	if a == nil || a.typedStore == nil {
		return "", fmt.Errorf("app: typed memory store unavailable")
	}
	desc := strings.TrimSpace(rule)
	if r := []rune(desc); len(r) > 120 {
		desc = string(r[:117]) + "..."
	}
	m, err := memory.NewFeedbackMemory(memory.SaveCorrection, name, desc, rule, why, how)
	if err != nil {
		return "", err
	}
	if err := a.typedStore.Save(m); err != nil {
		return "", err
	}
	return name, nil
}

// SessionMemoryText returns the current session-memory.md content
// ("" when absent or unwired), for /compress to draw on.
func (a *App) SessionMemoryText(ctx context.Context) (string, error) {
	if a == nil || a.sessionLog == nil {
		return "", nil
	}
	return a.sessionLog.Read()
}

// BackfillMemory runs one typed-memory backfill against the
// configured data dir, for `orion memory backfill`. It opens the v1
// store read-only in effect: the store is never Saved or Closed, so
// memory.json stays byte-identical. The global session log is
// always a source; per-chat session logs are included only when
// includeChatSessions is set, because session memory is per-chat by
// design and promoting it into the shared typed store is an
// explicit owner choice (see chats.go).
func BackfillMemory(dryRun, includeChatSessions bool) (memory.BackfillReport, error) {
	cfg, err := config.Load("")
	if err != nil {
		return memory.BackfillReport{}, fmt.Errorf("app: %w", err)
	}
	mem, err := memory.NewFileStore(cfg.DataDir)
	if err != nil {
		return memory.BackfillReport{}, fmt.Errorf("app: memory: %w", err)
	}
	ts, err := memory.NewTypedStore(cfg.DataDir)
	if err != nil {
		return memory.BackfillReport{}, fmt.Errorf("app: typed memory: %w", err)
	}
	paths := []string{filepath.Join(cfg.DataDir, "session-memory.md")}
	if includeChatSessions {
		paths = append(paths, chatSessionMemoryPaths(cfg.DataDir)...)
	}
	return ts.Backfill(memory.BackfillOptions{
		Facts:        mem,
		SessionPaths: paths,
		DryRun:       dryRun,
	})
}

// chatSessionMemoryPaths lists per-chat session-memory.md files
// under <dataDir>/chats, contained (memchats1329): a plain Glob
// followed a planted chats symlink — and symlinked per-chat dirs
// or session files — so outside session logs were read and
// promoted into the shared typed store. Mirrors
// refuseSymlinkReviewChatsDir (reviewroots1321): only the final
// chats component is Lstat'ed (Clean first, so a trailing-slash
// spelling cannot make Lstat follow the link) and a symlinked or
// non-directory chats is refused; enumeration then goes through
// os.OpenRoot anchored at dataDir so a post-check swap cannot
// escape either, symlinked per-chat entries are skipped
// (IsDir false), and each session file must Lstat regular
// through the root. Absent/unreadable chats yields no paths,
// preserving the old Glob-error-ignored semantics; the global
// session log is unaffected. Behaviour change: a legitimately
// symlinked <dataDir>/chats is refused for chat-session
// backfill; point dataDir at the real dir.
func chatSessionMemoryPaths(dataDir string) []string {
	chatsDir := filepath.Join(dataDir, "chats")
	info, err := os.Lstat(filepath.Clean(chatsDir))
	if err != nil || !info.IsDir() {
		return nil
	}
	root, err := os.OpenRoot(dataDir)
	if err != nil {
		return nil
	}
	defer root.Close()
	chats, err := root.Open("chats")
	if err != nil {
		return nil
	}
	entries, err := chats.ReadDir(-1)
	chats.Close()
	if err != nil {
		return nil
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names) // Glob returned sorted matches; keep order
	var paths []string
	for _, name := range names {
		rel := filepath.Join("chats", name, "session-memory.md")
		fi, err := root.Lstat(rel)
		if err != nil || !fi.Mode().IsRegular() {
			continue
		}
		paths = append(paths, filepath.Join(dataDir, rel))
	}
	return paths
}
