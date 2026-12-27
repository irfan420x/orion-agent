// Token-cut slice A: ask_user_question, glob and process_list move
// from the core set (sent on every provider call) to the deferred
// set (hidden until tool_search reveals them). Measured before the
// move: core wire = 4,008 CountTokens (TestToolSearchCatalogTokenBudget
// log at 5b389f7; night3-token-cuts-measured.md), the three tools
// 429 + 324 + 74 CT, catalogue give-back ~45 CT, net ~-779 CT/call.
package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/model"
)

var defer3Names = []string{"ask_user_question", "glob", "process_list"}

func TestDefer3CoreExcludesDeferredIncludes(t *testing.T) {
	reg := fullTestRegistry(t)
	core := map[string]bool{}
	for _, d := range reg.CoreDefinitions() {
		core[d.Name] = true
	}
	deferred := map[string]bool{}
	for _, d := range reg.DeferredDefinitions() {
		deferred[d.Name] = true
	}
	for _, name := range defer3Names {
		if core[name] {
			t.Fatalf("CoreDefinitions() must not contain %q (deferred in token-cut slice A)", name)
		}
		if !deferred[name] {
			t.Fatalf("DeferredDefinitions() must contain %q", name)
		}
		if IsCoreTool(name) {
			t.Fatalf("IsCoreTool(%q) = true, want false", name)
		}
	}
	if len(core) != 11 {
		t.Fatalf("core set = %d tools, want 11 (15 - 3 deferred - grep r212)", len(core))
	}
	if len(deferred) != 35 {
		t.Fatalf("deferred set = %d tools, want 35 (23 + 3 + self_setup + launch + 5 location + grep r212 + weather F21)", len(deferred))
	}
}

func TestDefer3CatalogueAndSearchReveal(t *testing.T) {
	reg := fullTestRegistry(t)
	tool, ok := reg.Get("tool_search")
	if !ok {
		t.Fatal("tool_search not registered")
	}
	entries := catalogEntries(t, tool.Description())
	catalogued := map[string]bool{}
	for _, e := range entries {
		catalogued[e[0]] = true
	}
	for _, name := range defer3Names {
		if !catalogued[name] {
			t.Fatalf("tool_search catalogue must list %q so the model can discover it", name)
		}
		// Exact-name search ranks the tool first and the
		// tool_search result reveals it (REVEALED first line).
		found := reg.SearchDeferred(name, 5)
		if len(found) == 0 || found[0].Name() != name {
			t.Fatalf("SearchDeferred(%q) = %v, want %q first", name, toolNames(found), name)
		}
		out, err := tool.Execute(context.Background(), json.RawMessage(`{"query":"`+name+`"}`))
		if err != nil {
			t.Fatalf("tool_search Execute(%q): %v", name, err)
		}
		firstLine := strings.SplitN(out, "\n", 2)[0]
		if !strings.HasPrefix(firstLine, "REVEALED: "+name) {
			t.Fatalf("tool_search(%q) first line = %q, want REVEALED: %s...", name, firstLine, name)
		}
		if !strings.Contains(out, "Parameters:") {
			t.Fatalf("tool_search(%q) result must carry the schema, got:\n%s", name, out)
		}
	}
}

// The wire/estimator size must drop by roughly the measured net
// (-779 CT/call): the three definitions leave every call, only
// three catalogue purpose lines come back.
func TestDefer3WireSizeDrops(t *testing.T) {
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
	// Estimator basis (internal/model estimateToolDefinitionTokens):
	// CountTokens over the JSON of the definitions as sent.
	estimator := func(defs []model.ToolDefinition) int {
		b, err := json.Marshal(defs)
		if err != nil {
			t.Fatalf("marshal definitions: %v", err)
		}
		return model.CountTokens(string(b))
	}
	const beforeCoreWire = 4008 // measured at 5b389f7, 15 core tools
	core := reg.CoreDefinitions()
	gotWire := wire(core)
	gotEst := estimator(core)
	var searchDef model.ToolDefinition
	for _, d := range core {
		if d.Name == "tool_search" {
			searchDef = d
		}
	}
	t.Logf("core wire tokens=%d (before %d, delta %d), core estimator tokens=%d, tool_search wire tokens=%d (before 452)",
		gotWire, beforeCoreWire, gotWire-beforeCoreWire, gotEst, wire([]model.ToolDefinition{searchDef}))
	if gotWire >= beforeCoreWire-700 {
		t.Fatalf("core wire = %d CT, want < %d (before %d, measured net ~-779)", gotWire, beforeCoreWire-700, beforeCoreWire)
	}
}
