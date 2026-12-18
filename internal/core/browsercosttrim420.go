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
// a non-browser step restores the full catalogue next step.

import (
	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/permissions"
)

// narrowDefsAfterBrowser420 keeps tool_search/skill/browser from
// the core prefix (first stable defs) plus every revealed def
// after it. Nil stays nil.
func narrowDefsAfterBrowser420(defs []model.ToolDefinition, stable int) []model.ToolDefinition {
	if defs == nil {
		return nil
	}
	if stable < 0 {
		stable = 0
	}
	if stable > len(defs) {
		stable = len(defs)
	}
	out := make([]model.ToolDefinition, 0, len(defs)-stable+2)
	for i, d := range defs {
		if i >= stable {
			out = append(out, d)
			continue
		}
		switch permissions.NormalizeToolName(d.Name) {
		case "tool_search", "skill", "browser":
			out = append(out, d)
		}
	}
	return out
}
