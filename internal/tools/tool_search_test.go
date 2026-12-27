// Tool deferral (Orion Core-style): a small core set is sent on every
// provider call; the rest are hidden but discoverable through the
// tool_search tool, which reveals them for the rest of the turn.
package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/permissions"
	"github.com/irfan/orion/internal/skills"
	"github.com/irfan/orion/internal/subagent"
)

// fullTestRegistry mirrors app.Build: DefaultRegistry + the
// late-registered skill tool + the four subagent tools + tool_search.
func fullTestRegistry(t *testing.T) *Registry {
	t.Helper()
	reg, err := DefaultRegistry()
	if err != nil {
		t.Fatalf("DefaultRegistry: %v", err)
	}
	skillTool, err := NewSkillTool(skills.NewRegistry())
	if err != nil {
		t.Fatalf("NewSkillTool: %v", err)
	}
	if err := reg.Register(skillTool); err != nil {
		t.Fatalf("Register skill: %v", err)
	}
	mgr := subagent.NewManagerWithExecutor(4, func(ctx context.Context, brief string) (string, subagent.Usage, error) {
		return "child done", subagent.Usage{}, nil
	})
	subTools, err := NewSubagentTools(mgr, UsageSinkFunc(func(int) {}))
	if err != nil {
		t.Fatalf("NewSubagentTools: %v", err)
	}
	for _, st := range subTools {
		if err := reg.Register(st); err != nil {
			t.Fatalf("Register %s: %v", st.Name(), err)
		}
	}
	searchTool, err := NewToolSearchTool(reg)
	if err != nil {
		t.Fatalf("NewToolSearchTool: %v", err)
	}
	if err := reg.Register(searchTool); err != nil {
		t.Fatalf("Register tool_search: %v", err)
	}
	return reg
}

func TestToolSearchCoreDefinitions(t *testing.T) {
	reg := fullTestRegistry(t)
	core := reg.CoreDefinitions()
	got := map[string]bool{}
	for _, d := range core {
		got[d.Name] = true
	}
	// The core set is the everyday path: current info, files,
	// shell, math, time, skills, and tool_search itself (the
	// discovery path must be visible). ask_user_question, glob
	// and process_list are deferred (token-cut slice A); grep
	// is deferred too (token floor slice r212).
	wantCore := []string{
		"calculator", "datetime", "file_edit", "file_list",
		"file_read", "file_write", "shell_exec", "skill",
		"tool_search", "web_fetch", "web_search",
	}
	if len(core) != len(wantCore) {
		t.Fatalf("CoreDefinitions() = %d tools, want %d: %v", len(core), len(wantCore), core)
	}
	for _, name := range wantCore {
		if !got[name] {
			t.Fatalf("CoreDefinitions() missing %q", name)
		}
	}
	// Nothing deferred may leak into the core set.
	for _, name := range []string{"ask_user_question", "glob", "grep", "process_list", "input", "ground", "screenshot", "image_generate", "text_to_speech", "browser", "launch", "code_exec", "cron_schedule", "cron_once", "task_create", "todo_write", "enter_plan_mode", "subagent_spawn"} {
		if got[name] {
			t.Fatalf("CoreDefinitions() must not contain deferred tool %q", name)
		}
	}
	// The deferred set is everything else registered: 35 tools
	// (image_generate joined it in M-C9a, P2-8a; text_to_speech
	// in M-C9b, P2-8b; browser in M-C9c, P2-8c; code_exec in
	// M-C9d, P2-8d; cron_once in M-F4, P3-5; ask_user_question,
	// glob and process_list in token-cut slice A; the five
	// location tools place_search/place_nearby/geocode/
	// reverse_geocode/route in the location milestone; grep in
	// token floor slice r212; weather in F21).
	def := reg.DeferredDefinitions()
	if len(def) != 35 {
		t.Fatalf("DeferredDefinitions() = %d tools, want 35", len(def))
	}
}

func TestToolSearchFindsDeferred(t *testing.T) {
	reg := fullTestRegistry(t)
	// Exact name reveals only that tool (browser-cost-293);
	// purpose-phrase discovery still finds related tools:
	// "screenshot elements" matches ground (its description is
	// about screenshot elements).
	found := reg.SearchDeferred("screenshot", 5)
	names := toolNames(found)
	if len(names) != 1 || names[0] != "screenshot" {
		t.Fatalf("SearchDeferred(screenshot) = %v, want exactly [screenshot]", names)
	}
	found = reg.SearchDeferred("screenshot elements", 5)
	names = toolNames(found)
	if !contains(names, "ground") {
		t.Fatalf("SearchDeferred(screenshot elements) = %v, want ground among the matches", names)
	}
	found = reg.SearchDeferred("schedule a reminder", 5)
	names = toolNames(found)
	if !contains(names, "cron_schedule") {
		t.Fatalf("SearchDeferred(schedule a reminder) = %v, want cron_schedule among them", names)
	}
	// r420: an exact core name reveals only that tool (escape
	// when post-browser narrowing dropped the core catalogue);
	// it must not surface unrelated deferred tools.
	found = reg.SearchDeferred("web_search", 5)
	if len(found) != 1 || found[0].Name() != "web_search" {
		t.Fatalf("SearchDeferred(web_search) = %v, want exactly [web_search]", toolNames(found))
	}
	if found := reg.SearchDeferred("zzzznothing", 5); len(found) != 0 {
		t.Fatalf("SearchDeferred(zzzznothing) = %v, want none", toolNames(found))
	}
	if found := reg.SearchDeferred("", 5); len(found) != 0 {
		t.Fatalf("SearchDeferred(\"\") = %v, want none", toolNames(found))
	}
}

func TestToolSearchToolExecute(t *testing.T) {
	reg := fullTestRegistry(t)
	tool, ok := reg.Get("tool_search")
	if !ok {
		t.Fatal("tool_search not registered")
	}
	out, err := tool.Execute(context.Background(), json.RawMessage(`{"query":"screenshot"}`))
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	firstLine := strings.SplitN(out, "\n", 2)[0]
	if !strings.HasPrefix(firstLine, "REVEALED:") || !strings.Contains(firstLine, "screenshot") {
		t.Fatalf("Execute result must start with 'REVEALED: ...screenshot...', got first line:\n%s", firstLine)
	}
	// The full schema rides in the result so the model can call
	// the tool correctly on its next step.
	if !strings.Contains(out, "screenshot") || !strings.Contains(out, "Parameters:") {
		t.Fatalf("Execute result must carry the revealed tool's schema, got:\n%s", out)
	}
	out, err = tool.Execute(context.Background(), json.RawMessage(`{"query":"zzzznothing"}`))
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !strings.HasPrefix(out, "REVEALED: none") {
		t.Fatalf("Execute with no match must start with 'REVEALED: none', got:\n%s", out)
	}
}

func TestToolSearchRequiresRegistry(t *testing.T) {
	if _, err := NewToolSearchTool(nil); err == nil {
		t.Fatal("NewToolSearchTool(nil) must fail at wiring time, not panic mid-turn")
	}
}

func TestToolSearchGateSafe(t *testing.T) {
	if got := permissions.Classify("tool_search"); got != permissions.ClassSafe {
		t.Fatalf("gate classifies tool_search as %v, want Safe (read-only lookup)", got)
	}
}

// catalogEntries parses the "Hidden tools: name: purpose; ..." tail
// of tool_search's description into its entries, in order.
func catalogEntries(t *testing.T, desc string) [][2]string {
	t.Helper()
	const marker = "Hidden tools: "
	i := strings.Index(desc, marker)
	if i < 0 {
		t.Fatalf("tool_search description has no %q catalog:\n%s", marker, desc)
	}
	tail := strings.TrimSuffix(desc[i+len(marker):], ".")
	var out [][2]string
	for _, entry := range strings.Split(tail, "; ") {
		name, purpose, ok := strings.Cut(entry, ": ")
		if !ok || name == "" || purpose == "" {
			t.Fatalf("catalog entry %q is not \"name: purpose\"", entry)
		}
		out = append(out, [2]string{name, purpose})
	}
	return out
}

func TestToolSearchDescriptionCatalogsDeferredTools(t *testing.T) {
	reg := fullTestRegistry(t)
	tool, ok := reg.Get("tool_search")
	if !ok {
		t.Fatal("tool_search not registered")
	}
	desc := tool.Description()
	// Deterministic: the same registry yields the same description
	// on every call (it is re-sent on every provider call, so any
	// wobble would also break prompt caching).
	if again := tool.Description(); again != desc {
		t.Fatalf("Description() not stable:\n%s\nvs\n%s", desc, again)
	}
	if strings.Contains(desc, "\n") {
		t.Fatalf("catalog description must stay one line:\n%s", desc)
	}
	entries := catalogEntries(t, desc)
	// Exactly the deferred set, in registry order — generated from
	// the registry, so a renamed/added/removed tool cannot drift.
	deferred := reg.DeferredDefinitions()
	if len(entries) != len(deferred) {
		t.Fatalf("catalog has %d entries, want %d deferred tools: %v", len(entries), len(deferred), entries)
	}
	for i, d := range deferred {
		if entries[i][0] != d.Name {
			t.Fatalf("catalog entry %d = %q, want deferred tool %q (registry order)", i, entries[i][0], d.Name)
		}
		if IsCoreTool(entries[i][0]) {
			t.Fatalf("catalog must not duplicate core tool %q", entries[i][0])
		}
		// One short purpose line per tool, derived from its own
		// description — not the full schema text.
		if len(entries[i][1]) > 80 {
			t.Fatalf("catalog purpose for %q is %d chars, want <= 80: %q", d.Name, len(entries[i][1]), entries[i][1])
		}
	}
	// The curated purposes are pinned to the registry: every
	// deferred tool has one, and no stale/core name lingers in the
	// map. Adding a deferred tool fails here until its one-liner
	// is written — that is the point.
	if len(deferredCatalogPurpose) != len(deferred) {
		t.Fatalf("deferredCatalogPurpose has %d entries, want %d (one per deferred tool)", len(deferredCatalogPurpose), len(deferred))
	}
	for _, d := range deferred {
		if deferredCatalogPurpose[d.Name] == "" {
			t.Fatalf("deferred tool %q has no catalog purpose", d.Name)
		}
	}
	for name := range deferredCatalogPurpose {
		if IsCoreTool(name) {
			t.Fatalf("deferredCatalogPurpose contains core tool %q", name)
		}
		if _, ok := reg.Get(name); !ok {
			t.Fatalf("deferredCatalogPurpose contains unregistered tool %q", name)
		}
	}
}

// TestToolSearchCatalogTokenBudget pins the P2-5 guardrail: the
// catalog must not give back the deferral saving. Measured
// 2026-12-11 (docs/token-deferral-measurement.md method:
// model.CountTokens over the wire JSON {"type":"function",...}):
// tool_search was 167 tokens and the 15 core definitions 3,568
// before the catalog. The catalog may add at most ~600 tokens/call.
func TestToolSearchCatalogTokenBudget(t *testing.T) {
	reg := fullTestRegistry(t)
	wire := func(defs []model.ToolDefinition) int {
		type fn struct {
			Type     string               `json:"type"`
			Function model.ToolDefinition `json:"function"`
		}
		out := make([]fn, 0, len(defs))
		for _, d := range defs {
			out = append(out, fn{Type: "function", Function: d})
		}
		b, err := json.Marshal(out)
		if err != nil {
			t.Fatalf("marshal wire definitions: %v", err)
		}
		return model.CountTokens(string(b))
	}
	core := reg.CoreDefinitions()
	var searchDef model.ToolDefinition
	for _, d := range core {
		if d.Name == "tool_search" {
			searchDef = d
		}
	}
	const (
		beforeToolSearch = 167
		beforeCore       = 3568
		maxAdded         = 600
	)
	if got := wire([]model.ToolDefinition{searchDef}); got > beforeToolSearch+maxAdded {
		t.Fatalf("tool_search definition = %d wire tokens, want <= %d (before %d + %d catalog budget)", got, beforeToolSearch+maxAdded, beforeToolSearch, maxAdded)
	}
	if got := wire(core); got > beforeCore+maxAdded {
		t.Fatalf("core definitions = %d wire tokens, want <= %d (before %d + %d catalog budget)", got, beforeCore+maxAdded, beforeCore, maxAdded)
	}
	t.Logf("tool_search wire tokens=%d (before %d), core wire tokens=%d (before %d)", wire([]model.ToolDefinition{searchDef}), beforeToolSearch, wire(core), beforeCore)
}

func toolNames(ts []Tool) []string {
	out := make([]string, 0, len(ts))
	for _, t := range ts {
		out = append(out, t.Name())
	}
	return out
}

func contains(s []string, want string) bool {
	for _, v := range s {
		if v == want {
			return true
		}
	}
	return false
}
