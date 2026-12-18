package core

// r420 lane A costtrim420 (Atlas 97b1942c: DDG chain+title PASS
// 28,274 tok, over the 25k bar): the step after an interactive
// or simple-browser batch offered the full core catalogue
// (11 tools, pinned <=4,168 wire tok/step) plus revealed
// browser, though that step is answer-or-browser. Definitions
// narrow to tool_search + skill + the revealed tail (stable
// prefix dropped, named cache tradeoff like r404). Nothing is
// unreachable: exact tool_search reveals any core tool back
// (tools.SearchDeferred r420, deduped in toolDefinitions), and
// r442 keeps a revealed core definition in the narrowed set —
// simpleBrowserFlow stays latched across a tool_search batch, so
// without that keep the revealed tool was offered nowhere
// (Vega 99273ec5 simple-flow escape trap).

import (
	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/permissions"
)

// narrowDefsAfterBrowser420 keeps tool_search/skill/browser and
// any revealed core tool (r442) from the core prefix (first
// stable defs) plus every revealed def after it. Revealed names
// compare folded, matching toolDefinitionsWithStable. A revealed
// tool absent from defs (e.g. skill-filtered out) stays absent —
// narrowing never resurrects. Nil stays nil.
func narrowDefsAfterBrowser420(defs []model.ToolDefinition, stable int, revealed []string) []model.ToolDefinition {
	if defs == nil {
		return nil
	}
	if stable < 0 {
		stable = 0
	}
	if stable > len(defs) {
		stable = len(defs)
	}
	keep := make(map[string]bool, len(revealed)+3)
	for _, name := range revealed {
		keep[permissions.NormalizeToolName(name)] = true
	}
	keep["tool_search"] = true
	keep["skill"] = true
	keep["browser"] = true
	out := make([]model.ToolDefinition, 0, len(defs)-stable+2)
	for i, d := range defs {
		if i >= stable || keep[permissions.NormalizeToolName(d.Name)] {
			out = append(out, d)
		}
	}
	return out
}
