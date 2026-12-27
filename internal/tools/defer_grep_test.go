// Token floor slice (round 212): grep moves from the core set
// (sent on every provider call) to the deferred set (hidden until
// tool_search reveals it). Measured at main d7515a4: core wire =
// 3,292 CountTokens over 12 tools, grep alone 469 (2nd largest,
// schema-heavy), catalogue give-back ~15, net ~-454 CT/call —
// ~8.4% of the ~5,403 CT fixed per-call floor. Same pattern as
// token-cut slice A (defer3_test.go). Reveals persist for the
// session, so a coding session pays one tool_search step once.
package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/model"
)

func TestDeferGrepCoreExcludesDeferredIncludes(t *testing.T) {
	reg := fullTestRegistry(t)
	core := map[string]bool{}
	for _, d := range reg.CoreDefinitions() {
		core[d.Name] = true
	}
	deferred := map[string]bool{}
	for _, d := range reg.DeferredDefinitions() {
		deferred[d.Name] = true
	}
	if core["grep"] {
		t.Fatal("CoreDefinitions() must not contain \"grep\" (deferred in token floor slice r212)")
	}
	if !deferred["grep"] {
		t.Fatal("DeferredDefinitions() must contain \"grep\"")
	}
	if IsCoreTool("grep") {
		t.Fatal("IsCoreTool(\"grep\") = true, want false")
	}
	if len(core) != 11 {
		t.Fatalf("core set = %d tools, want 11 (12 - grep)", len(core))
	}
	if len(deferred) != 35 {
		t.Fatalf("deferred set = %d tools, want 35 (33 + grep + weather F21)", len(deferred))
	}
}

func TestDeferGrepCatalogueAndSearchReveal(t *testing.T) {
	reg := fullTestRegistry(t)
	tool, ok := reg.Get("tool_search")
	if !ok {
		t.Fatal("tool_search not registered")
	}
	entries := catalogEntries(t, tool.Description())
	catalogued := false
	for _, e := range entries {
		if e[0] == "grep" {
			catalogued = true
		}
	}
	if !catalogued {
		t.Fatal("tool_search catalogue must list \"grep\" so the model can discover it")
	}
	found := reg.SearchDeferred("grep", 5)
	if len(found) == 0 || found[0].Name() != "grep" {
		t.Fatalf("SearchDeferred(\"grep\") = %v, want grep first", toolNames(found))
	}
	out, err := tool.Execute(context.Background(), json.RawMessage(`{"query":"grep"}`))
	if err != nil {
		t.Fatalf("tool_search Execute(\"grep\"): %v", err)
	}
	firstLine := strings.SplitN(out, "\n", 2)[0]
	if !strings.HasPrefix(firstLine, "REVEALED: grep") {
		t.Fatalf("tool_search(\"grep\") first line = %q, want REVEALED: grep...", firstLine)
	}
	if !strings.Contains(out, "Parameters:") {
		t.Fatalf("tool_search(\"grep\") result must carry the schema, got:\n%s", out)
	}
}

// The wire size must drop by roughly the measured net (~-454
// CT/call): grep's definition leaves every call, only its
// catalogue purpose line comes back.
func TestDeferGrepWireSizeDrops(t *testing.T) {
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
	const beforeCoreWire = 3292 // measured at d7515a4, 12 core tools
	core := reg.CoreDefinitions()
	gotWire := wire(core)
	t.Logf("core wire tokens=%d (before %d, delta %d)", gotWire, beforeCoreWire, gotWire-beforeCoreWire)
	if gotWire >= beforeCoreWire-400 {
		t.Fatalf("core wire = %d CT, want < %d (before %d, measured net ~-454)", gotWire, beforeCoreWire-400, beforeCoreWire)
	}
}
