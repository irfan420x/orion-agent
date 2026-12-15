// Package core — tool deferral: the revealed-tool set and the
// tool_search interception.
//
// toolDefinitions() (see skills.go) sends only the core tools on
// every provider call; deferred tools are hidden until the model
// finds one with the tool_search tool. The reveal is session
// state (P2-6): it persists across turns for the Agent's
// lifetime — one Agent is one chat session (Telegram) or the CLI
// process — so a tool revealed in turn 1 is callable in turn 2
// without a second search. It is cleared only at a session
// boundary (ResetRevealedTools: /new, resume to a different
// session), never at turn end. A provider switch rebuilds the
// Agent but is not a new session, so the app carries the set
// over (RestoreRevealedTools). Compaction does not clear it:
// compaction summarises history inside the same session, and the
// cap below bounds what the surviving definitions cost. The set
// is in-memory only: a daemon restart starts clean and the model
// re-searches — the minimal honest choice, no on-disk reveal
// state to go stale.
//
// The tool_search tool itself is stateless (it just searches the
// registry and returns matches); activation — which tools are
// revealed — is agent-loop state, owned here, exactly like the
// skill tool's activation lives in executeSkillTool.
package core

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/tools"
)

// maxRevealedTools bounds session accumulation: a revealed tool's
// full definition joins every subsequent provider call in the
// session (the P2-6 trade — it saves a search step + result each
// turn), so the set is capped and revealing beyond the cap
// evicts the least-recently-revealed tool (re-searchable, never
// lost). 10 is two full searches' worth (one search reveals at
// most 5, tools.maxToolSearchResults), so a single search can
// never evict its own matches, while a long session that touches
// many deferred tools cannot silently re-inflate every call to
// the full deferred set.
const maxRevealedTools = 10

// revealTools adds names to the session's revealed set, in reveal
// order: the next provider call — and every later call this
// session — offers them alongside the core tools. Re-revealing a
// tool refreshes its recency. Beyond maxRevealedTools the
// least-recently-revealed names are evicted. Names that are not
// registered tools are ignored at definition time
// (toolDefinitions looks each name up in the registry), so a
// stale name can never conjure a tool.
func (a *Agent) revealTools(names []string) {
	a.activeMu.Lock()
	defer a.activeMu.Unlock()
	a.revealToolsLocked(names)
}

// revealToolsLocked is revealTools with activeMu already held.
func (a *Agent) revealToolsLocked(names []string) {
	for _, name := range names {
		if strings.TrimSpace(name) == "" {
			continue
		}
		// Refresh recency: drop any existing entry, re-append.
		for i, n := range a.revealed {
			if n == name {
				a.revealed = append(a.revealed[:i], a.revealed[i+1:]...)
				break
			}
		}
		a.revealed = append(a.revealed, name)
	}
	if len(a.revealed) > maxRevealedTools {
		a.revealed = append([]string(nil), a.revealed[len(a.revealed)-maxRevealedTools:]...)
	}
}

// revealedToolNames returns the revealed tool names in sorted
// order, for a deterministic definition list.
func (a *Agent) revealedToolNames() []string {
	a.activeMu.Lock()
	defer a.activeMu.Unlock()
	out := append([]string(nil), a.revealed...)
	sort.Strings(out)
	return out
}

// RevealedTools returns the session's revealed tool names in
// reveal order (least-recently-revealed first). The app reads it
// to carry reveals across an agent rebuild within the same
// session (provider switch); the order preserves eviction
// recency across the rebuild.
func (a *Agent) RevealedTools() []string {
	a.activeMu.Lock()
	defer a.activeMu.Unlock()
	return append([]string(nil), a.revealed...)
}

// RestoreRevealedTools replaces the revealed set with names (in
// reveal order), applying the same cap as revealTools. It is the
// carry-over half of an agent rebuild: the app restores the old
// agent's RevealedTools onto its replacement so a provider
// switch does not force a re-search.
func (a *Agent) RestoreRevealedTools(names []string) {
	a.activeMu.Lock()
	defer a.activeMu.Unlock()
	a.revealed = nil
	a.revealToolsLocked(names)
}

// ResetRevealedTools ends the session's reveal set: the next
// provider call offers core + catalog only. Called at a session
// boundary (/new, resume to a different session) — never at turn
// end (P2-6).
func (a *Agent) ResetRevealedTools() {
	a.activeMu.Lock()
	defer a.activeMu.Unlock()
	a.revealed = nil
}

// parseRevealedNames reads the machine-readable first line of a
// tool_search result ("REVEALED: name1, name2" or "REVEALED:
// none", see tools.ToolSearchRevealedPrefix). It reports whether
// the line was present at all: a result without it is not a
// tool_search result, and nothing is revealed from it.
func parseRevealedNames(result string) ([]string, bool) {
	line := result
	if i := strings.Index(line, "\n"); i >= 0 {
		line = line[:i]
	}
	line = strings.TrimSpace(line)
	if !strings.HasPrefix(line, tools.ToolSearchRevealedPrefix) {
		return nil, false
	}
	rest := strings.TrimSpace(strings.TrimPrefix(line, tools.ToolSearchRevealedPrefix))
	if rest == "" || rest == "none" {
		return nil, true
	}
	var out []string
	for _, part := range strings.Split(rest, ",") {
		if name := strings.TrimSpace(part); name != "" {
			out = append(out, name)
		}
	}
	return out, true
}

// executeToolSearchTool runs a "tool_search" tool call: the
// registry searches the deferred tools and returns the matches
// with their schemas, and this method owns the reveal state — the
// matches join the session's offered definitions (see
// toolDefinitions), so the model can call one on its next step.
// The registry call goes through ExecuteResult (the tool returns
// no images) so the typed cap-hit flag survives for turn-log
// instrumentation, mirroring executeSkillTool.
//
// The second return value is the typed failure signal for turn
// outcome counting. The skill restriction still applies to the
// reveal: a match the active skill forbids stays hidden, and the
// result says so — the model is never told a tool is available
// that it cannot call.
// The tool itself is stateless and cannot know the skill state;
// the filter lives here, in exactly one place.
func (a *Agent) executeToolSearchTool(ctx context.Context, tc model.ToolCall, args json.RawMessage) (tools.ToolResult, bool) {
	res, err := a.tools.ExecuteResult(ctx, tc.Name, args)
	result := res.Text
	if err != nil {
		a.logf("tool %q failed: %v", tc.Name, err)
		return tools.TextOnly(fmt.Sprintf("Error executing tool %q: %v", tools.BoundEchoedName(tc.Name), err)), true
	}
	revealed, ok := parseRevealedNames(result)
	if !ok || len(revealed) == 0 {
		return res, false
	}
	var kept, withheld []string
	for _, name := range revealed {
		if allowed, _ := a.skillAllows(name); allowed {
			kept = append(kept, name)
		} else {
			withheld = append(withheld, name)
		}
	}
	if len(kept) > 0 {
		// Token P3 (Hermes analysis 2026-12-15): a re-reveal of
		// tools already in the session set re-pasted 6-7 KB of
		// descriptions per call (88k resent tokens in one turn).
		// Already-revealed matches return a one-line note; only
		// genuinely new reveals carry the full result.
		already := make(map[string]bool, len(a.revealed))
		for _, n := range a.revealed {
			already[n] = true
		}
		allKnown := true
		for _, n := range kept {
			if !already[n] {
				allKnown = false
				break
			}
		}
		a.revealTools(kept)
		if allKnown && len(withheld) == 0 {
			res.Text = tools.ToolSearchRevealedPrefix + strings.Join(kept, ", ") +
				"\nAlready revealed in this session — call the tool directly, do not tool_search again."
			return res, false
		}
	}
	if len(withheld) > 0 {
		verb := "is"
		if len(withheld) > 1 {
			verb = "are"
		}
		bounded := make([]string, len(withheld))
		for i, name := range withheld {
			bounded[i] = tools.BoundEchoedName(name)
		}
		note := fmt.Sprintf("\nNote: %s %s not available while the active skill restricts tools.", strings.Join(bounded, ", "), verb)
		// The note is appended after the registry capped the
		// result; reserve it so the total model-visible text
		// still fits MaxResultBytes (fix round 1, P2-1). The
		// head/tail truncation keeps the REVEALED first line.
		if capBytes := a.tools.MaxResultBytes(); len(result)+len(note) > capBytes {
			budget := capBytes - len(note)
			if budget < 1 {
				budget = 1
			}
			result = tools.TruncateToolResult(result, budget)
			res.Truncated = true
		}
		result += note
	}
	res.Text = result
	return res, false
}
