package core

// directsec1342 (Flag3 security): greet1341's direct step
// offers ZERO tools and steers the provider to answer or
// reply the exact ORION_NEEDS_TOOLS sentinel. But the
// response handling only dropped/escaped a
// skill/tool_search-only batch (directDetour1341) or the
// sentinel — any other hallucinated tool call fell through
// to normal execution, including RESTRICTED tools
// (permissions.Classify != ClassSafe: shell_exec,
// file_write, browser, launch, code_exec, input, network
// tools, MCP tools, and unclassified names, which classify
// fail-closed destructive). A bare greeting could thus get
// a shell command executed (ungated) or approval-prompted
// (gated) even though no tool was ever offered and the
// user asked for no action; tool reveal/deferral was
// bypassed the same way. The agent.go step comment claimed
// a direct-step tool call is "never executed" — that held
// only for the skill detour.
//
// Fix: a direct-step batch containing any restricted call
// is DENIED whole — not executed (the safe siblings do not
// run either, so a restricted call cannot ride in beside
// one) and not escaped to the tool lane (escape would let
// the model re-plan the same restricted call with tools
// offered, on a message that requested no action). The
// turn ends with the denial reply below; a user who did
// want an action re-sends the full request, which takes
// the normal lane. The sentinel escape, the skill detour
// escape, and safe-tool execution stay as greet1341
// shipped: only the restricted class changes.

import (
	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/permissions"
)

// directDeniedReply1342 is the terminal reply for a denied
// direct-step restricted batch. Bilingual because the
// direct lane is language-agnostic by shape (no word list
// may decide the reply language) and no further provider
// call is made to localise it.
const directDeniedReply1342 = "কিছুই চালাইনি — এই ছোট্ট মেসেজে কোনো টুল চালানোর অনুমতি ছিল না। দরকার হলে পুরো কথাটা লিখে পাঠাও।\nNothing was run — no tool was authorised for this short message. If you need an action, please write the full request."

// directRestricted1342 counts the restricted calls in a
// direct-step batch: every call whose permission class is
// not ClassSafe. Classify normalises the name (a folded
// "SHELL_EXEC" is shell_exec) and fails closed, so an
// unclassified hallucinated name counts as restricted.
func directRestricted1342(calls []model.ToolCall) int {
	n := 0
	for _, tc := range calls {
		if permissions.Classify(tc.Name) != permissions.ClassSafe {
			n++
		}
	}
	return n
}
