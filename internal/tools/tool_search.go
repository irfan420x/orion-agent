// Package tools — tool deferral (Orion Core-style) and the tool_search tool.
//
// A provider call carries every registered tool's definition, and
// the definitions dominate the prompt: at the 2026-12-11
// measurement, 32 tools cost ~8,711 tokens (CountTokens, wire
// JSON) on EVERY call, re-sent at every step —
// see docs/token-deferral-measurement.md. Most turns use a handful
// of tools, so most of that is dead weight.
//
// Deferral splits the registry into two sets:
//
//   - core tools (coreToolNames): sent on every provider call.
//   - deferred tools: everything else. They stay registered and
//     callable, but their definitions are NOT sent — until the model
//     finds one with the tool_search tool, which reveals it for the
//     rest of the turn (see core.executeToolSearchTool).
//
// The split is by NAME against coreToolNames, so a tool registered
// late (skill, subagent_*, MCP tools) is classified the same way:
// in the core set only if named there, deferred otherwise. The
// registry's Definitions() still returns everything — it is the
// listing/CLI path, not the per-call path; only the agent's
// toolDefinitions() applies the split.
//
// The tool_search tool is registered late by app.Build (it needs the
// registry to search, like the skill tool needs the skills
// registry): there is deliberately no init() factory for it.
//
// Its description carries a browsable catalog of the deferred
// tools (name + one-line purpose, generated from the registry), so
// the model picks a tool by purpose and searches its exact name
// instead of guessing a keyword that may match nothing (P2-5). The
// catalog is the one deliberate give-back against the deferral
// saving: 193 of the ~5,100 tokens/call deferral cut, pinned by
// TestToolSearchCatalogTokenBudget (guardrail ~600).
package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/permissions"
)

// ToolSearchRevealedPrefix marks the first line of a tool_search
// result: "REVEALED: name1, name2" or "REVEALED: none". The agent
// loop parses this line to learn which tools the search revealed
// (see core.executeToolSearchTool); the format is the contract
// between this tool and the agent, so both sides use this const.
const ToolSearchRevealedPrefix = "REVEALED:"

// maxToolSearchResults bounds how many tools one search reveals:
// a broad query must not flood the turn with definitions.
const maxToolSearchResults = 5

// coreToolNames is the set of tools sent on every provider call:
// the everyday path (current info, files, shell, math, time,
// skills, code search) plus tool_search itself — the discovery
// path must be visible, or the deferred tools could never be
// reached. ask_user_question, glob and process_list moved to the
// deferred set in token-cut slice A (measured net ~-779
// CountTokens/call: their definitions left every call, three
// catalogue purpose lines came back); grep followed in the
// token floor slice r212 (469 CT/call, 2nd-largest core
// definition, code-search only; net ~-454 CT/call) — silently
// reverted by the stale-base browser promotion 45929e70 and
// restored in round 222. Reveals persist for the session, so
// the one tool_search step is paid once per session.
var coreToolNames = map[string]bool{
	"calculator":  true,
	"datetime":    true,
	"file_edit":   true,
	"file_list":   true,
	"file_read":   true,
	"file_write":  true,
	"shell_exec":  true,
	"skill":       true,
	"tool_search": true,
	"web_fetch":   true,
	"web_search":  true,
}

// IsCoreTool reports whether name is in the core set (sent on every
// provider call). Names are folded like the registry keys.
func IsCoreTool(name string) bool {
	return coreToolNames[permissions.NormalizeToolName(name)]
}

// CoreDefinitions returns model-facing definitions for the core
// tools only, in registry (sorted-name) order. It is the per-call
// path: the agent's toolDefinitions() starts here and adds the
// tools tool_search revealed this session.
func (r *Registry) CoreDefinitions() []model.ToolDefinition {
	out := make([]model.ToolDefinition, 0)
	for _, t := range r.List() {
		if IsCoreTool(t.Name()) {
			out = append(out, t.Definition())
		}
	}
	return out
}

// DeferredDefinitions returns model-facing definitions for the
// deferred tools (everything registered that is not core), in
// registry order. It is a listing helper for tests and the
// measurement note; the per-call path never sends these unless a
// tool_search revealed them.
func (r *Registry) DeferredDefinitions() []model.ToolDefinition {
	out := make([]model.ToolDefinition, 0)
	for _, t := range r.List() {
		if !IsCoreTool(t.Name()) {
			out = append(out, t.Definition())
		}
	}
	return out
}

// SearchDeferred finds deferred tools matching query, best first.
// An exact deferred-tool name matches ONLY that tool
// (browser-cost-293): the catalog tells the model to search the
// exact name and call the revealed tool, so substring-matching
// that name against other descriptions only drags unused tools
// into the result payload and into every later call's
// definitions (tool_search("launch") also revealed browser+input:
// 3073-token result, 3149 tokens/call of definitions). A purpose
// phrase still discovers multiple candidates below.
// An exact tool name (core or deferred, r420) reveals only that
// tool — a query of "web_search" must not surface an unrelated
// deferred tool whose description happens to contain "web" or
// "search". Matching is otherwise by
// word: every query word must appear in the tool's name or
// description (a name hit weighs more than a description hit), so
// "schedule a reminder" finds cron_schedule and "take a
// screenshot" finds screenshot. Core tools never match — they are
// already visible, so searching for one is a no-op, not a reveal.
// An empty query matches nothing. At most limit tools are
// returned (limit <= 0 means the default).
func (r *Registry) SearchDeferred(query string, limit int) []Tool {
	if limit <= 0 {
		limit = maxToolSearchResults
	}
	// Exact tool name: reveal only that tool. Core tools are
	// included (r420): post-browser steps narrow definitions to
	// tool_search + revealed, so an exact core name must reveal
	// its definition back or the catalogue would be a dead end.
	// When the core definition is already offered the reveal is
	// a deduped no-op (core.toolDefinitions).
	if folded := permissions.NormalizeToolName(query); folded != "" {
		for _, t := range r.List() {
			if permissions.NormalizeToolName(t.Name()) == folded {
				return []Tool{t}
			}
		}
	}
	words := searchWords(query)
	if len(words) == 0 {
		return nil
	}
	type scored struct {
		tool  Tool
		score int
	}
	var hits []scored
	for _, t := range r.List() {
		if IsCoreTool(t.Name()) {
			continue
		}
		name := strings.ToLower(t.Name())
		desc := strings.ToLower(t.Description())
		score := 0
		matched := 0
		nameHit := false
		for _, w := range words {
			switch {
			case strings.Contains(name, w):
				score += 2
				matched++
				nameHit = true
			case strings.Contains(desc, w):
				score++
				matched++
			}
		}
		// r1203 routing1203: a multi-word purpose query must
		// match at least two distinct words (or the tool name)
		// to reveal. Any-word scoring filled the reveal slots
		// with single-word description hits (song1202:
		// subagent_*+cron_once revealed on a song download,
		// five irrelevant definitions riding every later
		// step). No match returns REVEALED: none, steering
		// the model to a listed core tool. Single-word and
		// exact-name discovery are unchanged.
		if len(words) > 1 && matched < 2 && !nameHit {
			continue
		}
		if score > 0 {
			hits = append(hits, scored{tool: t, score: score})
		}
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].score != hits[j].score {
			return hits[i].score > hits[j].score
		}
		return hits[i].tool.Name() < hits[j].tool.Name()
	})
	if len(hits) > limit {
		hits = hits[:limit]
	}
	out := make([]Tool, 0, len(hits))
	for _, h := range hits {
		out = append(out, h.tool)
	}
	return out
}

// searchWords splits a query into folded search words: lowercase,
// split on anything that is not a letter or digit, with stopwords
// dropped — a bare "a" or "the" matches every description and
// would drown the ranking. An empty query yields no words.
func searchWords(query string) []string {
	var words []string
	var cur strings.Builder
	flush := func() {
		if cur.Len() > 0 {
			if w := cur.String(); !searchStopwords[w] {
				words = append(words, w)
			}
			cur.Reset()
		}
	}
	for _, r := range strings.ToLower(query) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r > 127 {
			cur.WriteRune(r)
		} else {
			flush()
		}
	}
	flush()
	return words
}

// searchStopwords are query words too common to rank on: they
// appear in nearly every tool description.
var searchStopwords = map[string]bool{
	"a": true, "an": true, "the": true, "to": true, "of": true,
	"for": true, "and": true, "or": true, "in": true, "on": true,
	"with": true, "you": true, "your": true, "it": true, "is": true,
	"do": true, "does": true, "can": true, "i": true, "me": true,
	"my": true, "by": true, "at": true, "from": true, "that": true,
	"this": true, "use": true, "using": true, "into": true,
}

// toolSearchTool is the model-facing tool_search tool, backed by
// the tools registry it searches. Construct it with
// NewToolSearchTool; it is registered late by app.Build, after the
// registry exists (like the skill tool).
type toolSearchTool struct {
	reg *Registry
}

// NewToolSearchTool builds the "tool_search" tool backed by reg. A
// nil registry is a constructor error: the tool must fail at wiring
// time, never panic later on a nil dereference mid-turn.
func NewToolSearchTool(reg *Registry) (Tool, error) {
	if reg == nil {
		return nil, fmt.Errorf("tools: tool_search requires a non-nil tools registry")
	}
	return &toolSearchTool{reg: reg}, nil
}

func (t *toolSearchTool) Name() string { return "tool_search" }

// RiskClass declares the tool safe: it only looks up tool
// descriptions in the registry and returns them.
func (t *toolSearchTool) RiskClass() permissions.Class { return permissions.ClassSafe }

// deferredCatalogPurpose is the one-line purpose shown for each
// deferred tool in tool_search's catalog, derived from the tool's
// own Description (purpose-first, no new capabilities claimed).
// The catalog itself is generated from the registry — names and
// order always match what is registered — and a test pins this
// map to the deferred set, so adding a deferred tool without a
// one-liner (or leaving a stale one behind) fails the suite.
// Tools with no entry (late-registered MCP tools) fall back to a
// purpose derived from their description at catalog time.
var deferredCatalogPurpose = map[string]string{
	"ask_user_question": "ask the user a question and wait for the answer",
	"glob":              "find files by glob pattern",
	"grep":              "search file contents by regex or literal pattern",
	"process_list":      "list running processes",
	"cron_cancel":       "cancel a scheduled cron job by id",
	"cron_enable":       "re-enable a disabled cron job by id",
	"cron_list":         "list this chat's scheduled cron jobs",
	"cron_once":         "schedule a one-shot prompt at a future time",
	"cron_schedule":     "schedule a recurring prompt on a cron expression",
	"enter_plan_mode":   "present a plan and wait for user approval",
	"exit_plan_mode":    "abandon the pending plan, unblocking destructive tools",
	"ground":            "map screen elements with numbers for precise clicking",
	"image_generate":    "generate an image from a text prompt (needs image provider config)",
	"input":             "move, click, scroll, drag, type, or press keys on the desktop",
	"launch":            "open an app, file or URL on the desktop with fallbacks",
	"screenshot":        "take a desktop screenshot the model can see",
	"self_setup":        "check missing machine capabilities and propose owner-run setup",
	"subagent_list":     "list subagent tasks and their status",
	"subagent_result":   "fetch a subagent task's result by id",
	"subagent_spawn":    "delegate independent work to a background subagent",
	"subagent_stop":     "cancel a running subagent task by id",
	"task_create":       "create a durable planning task for this session",
	"text_to_speech":    "convert text to spoken Bengali audio WAV (needs text_to_speech enabled)",
	"browser":           "DOM-first browser extract + Firefox navigate/snapshot/click/type/scroll (BiDi)",
	"code_exec":         "run a python/javascript snippet in the sandbox, return output",
	"task_get":          "fetch one planning task by id",
	"task_list":         "list this session's planning tasks",
	"task_update":       "update a planning task's fields or status",
	"todo_write":        "set or read the session plan checklist",
	"place_search":      "search a named place near a location",
	"place_nearby":      "nearest mosque/ATM/food around a location",
	"geocode":           "address/place name to coordinates",
	"reverse_geocode":   "coordinates to nearest address",
	"route":             "directions and travel time between places",
	"weather":           "structured weather forecast for a place and date range",
}

// catalogPurpose returns the one-line purpose for a deferred tool:
// the curated line when there is one, else the first sentence of
// the tool's own description, capped at a word boundary so an
// unknown (e.g. MCP) tool still browses sensibly and one verbose
// description cannot blow the catalog's token budget.
func catalogPurpose(t Tool) string {
	if p, ok := deferredCatalogPurpose[t.Name()]; ok {
		return p
	}
	desc := strings.TrimSpace(t.Description())
	if i := strings.Index(desc, ". "); i >= 0 {
		desc = desc[:i]
	}
	desc = strings.TrimRight(desc, ".")
	const maxPurpose = 72
	if len(desc) > maxPurpose {
		desc = desc[:maxPurpose]
		if i := strings.LastIndex(desc, " "); i > 0 {
			desc = desc[:i]
		}
		desc = strings.TrimRight(desc, " ,;:(")
	}
	if desc == "" {
		return "hidden tool"
	}
	return desc
}

// Description embeds the browsable deferred-tool catalog,
// generated from the registry on every call: a tool registered
// after tool_search (MCP tools register late) appears without any
// list to update, and the order is registry order, so the text is
// stable for a given registry — it is re-sent on every provider
// call and prompt caching depends on that stability.
func (t *toolSearchTool) Description() string {
	var entries []string
	for _, tool := range t.reg.List() {
		if IsCoreTool(tool.Name()) {
			continue
		}
		entries = append(entries, tool.Name()+": "+catalogPurpose(tool))
	}
	const intro = "Reveal a hidden tool: search by its exact name or purpose from this catalog, then call the revealed tool on your next step."
	if len(entries) == 0 {
		return intro
	}
	return intro + " Hidden tools: " + strings.Join(entries, "; ") + "."
}

func (t *toolSearchTool) Definition() model.ToolDefinition {
	return model.ToolDefinition{
		Name:        t.Name(),
		Description: t.Description(),
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"query": map[string]any{
					"type":        "string",
					"description": "Exact hidden-tool name from the catalog, or a purpose phrase.",
				},
			},
			"required": []string{"query"},
		},
	}
}

// Execute searches the deferred tools for query and returns the
// matches with their full schemas, so the model can call a revealed
// tool correctly on its next step. The first line is the
// machine-readable reveal contract (ToolSearchRevealedPrefix): the
// agent loop parses it to add the tools to the turn's offered
// definitions. The schema is deliberately complete — a revealed
// tool the model cannot call for want of its parameters would be
// a second round-trip for nothing.
func (t *toolSearchTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	var parsed struct {
		Query string `json:"query"`
	}
	if err := json.Unmarshal(args, &parsed); err != nil {
		return "", &ToolError{Tool: t.Name(), Kind: "invalid_args", Err: fmt.Errorf("query must be a string: %v", err)}
	}
	query := strings.TrimSpace(parsed.Query)
	if query == "" {
		return "", &ToolError{Tool: t.Name(), Kind: "invalid_args", Err: fmt.Errorf("query must not be empty: describe the tool you need")}
	}
	matches := t.reg.SearchDeferred(query, maxToolSearchResults)
	if len(matches) == 0 {
		return fmt.Sprintf("%s none\nNo hidden tool matches %q. Search by an exact name from the catalog in the tool_search description, or use a listed tool instead.", ToolSearchRevealedPrefix, query), nil
	}
	names := make([]string, 0, len(matches))
	var b strings.Builder
	for _, m := range matches {
		names = append(names, m.Name())
	}
	fmt.Fprintf(&b, "%s %s\n", ToolSearchRevealedPrefix, strings.Join(names, ", "))
	for _, m := range matches {
		def := m.Definition()
		params, _ := json.Marshal(def.Parameters)
		fmt.Fprintf(&b, "\n- %s: %s\n  Parameters: %s\n", def.Name, def.Description, params)
	}
	b.WriteString("These tools are now available: call one by name on your next step.")
	return b.String(), nil
}
