package core

// greet1341 (Irfan screenshot 2026-12-23 23:01 SGT): /new
// then "হাই" got "Started in the background: হাই" plus a
// terminal card of skill-tool calls
// ({"name":"bengali-replies","task":"reply to user"} x3).
//
// Root cause: no direct/trivial turn lane existed. Step 1
// always offered the full core tool set and the skill
// catalogue rode every turn, so a trivial greeting matched
// the bengali-replies description and the provider invoked
// the skill instead of replying; skill is exempt from the
// repeat-success guard (repeat1182.go) and re-invoking the
// active skill returns success (skills.go), so it looped.
// In parallel the unconditional 1.5s detach
// (messaging/detach.go) acked it as background work.
//
// Fix, deterministic budget/routing only — NO language or
// greeting word list (Irfan 2026-12-22: the provider
// understands the language). DirectTurnText1341 classifies
// by shape alone: one short token of letters/marks. Such a
// turn starts tool-free (no tool definitions offered)
// with one steer: answer directly in the user's language,
// or reply the exact sentinel when the message needs
// tools, an action, or context continuation. The provider
// decides semantically; code only bounds. The sentinel —
// or a tool-call response on the tool-free step, which is
// never executed — escapes to the normal tool lane on the
// next step, so a short command ("play", "yes, do it" in
// one token) still reaches tools, one cheap call later.
// The messaging gateway uses the same predicate to hold
// the detach ack while the turn stays direct: foreground,
// single message. On escape core emits
// EventDirectEscape1343 (detachack1343) and the gateway
// arms its detach window, so escaped slow work still gets
// exactly one background ack.

import (
	"strings"
	"unicode"

	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/permissions"
)

// directNeedsTools1341 is the exact escape sentinel. It is
// framework protocol, never delivered to the user: run()
// intercepts it before the final-answer path.
const directNeedsTools1341 = "ORION_NEEDS_TOOLS"

// directSteer1341 rides only on a direct turn's first call.
const directSteer1341 = "This is a very short message. If it is conversational and needs no tools, answer directly in the user's language, briefly — do not claim any action was taken. If it asks for an action, information that needs a tool, or confirms/continues a previous task, reply with exactly ORION_NEEDS_TOOLS and nothing else."

// directEscapeSteer1341 rides the escape step: tools are
// back, the sentinel exchange is not part of the task.
const directEscapeSteer1341 = "Tools are now available. Carry out the user's message above with tools as needed; do not mention the previous exchange."

// maxDirectRunes1341 bounds the direct lane to a single
// short token. Six runes covers short greetings in Latin
// and Bengali script by shape; anything longer, multi-word,
// or carrying digits/operators/paths is a normal turn.
const maxDirectRunes1341 = 6

// DirectTurnText1341 reports whether text is a trivial
// single-token message eligible for the direct lane:
// trimmed, one field, 1..6 runes of letters/marks with
// optional trailing punctuation. Digits, operators, URLs,
// paths and multi-word text never qualify — they may need
// tools by construction. Exported for the messaging
// gateway's detach suppression (same predicate, no drift).
func DirectTurnText1341(text string) bool {
	t := strings.TrimSpace(text)
	if t == "" {
		return false
	}
	// Trailing sentence punctuation does not change the
	// shape ("hi!", "হাই।").
	t = strings.TrimRight(t, "!.?,।…")
	if t == "" {
		return false
	}
	runes := []rune(t)
	if len(runes) > maxDirectRunes1341 {
		return false
	}
	for _, r := range runes {
		if !unicode.IsLetter(r) && !unicode.IsMark(r) {
			return false
		}
	}
	return true
}

// directDetour1341 reports whether a direct-step tool-call
// batch is only the skill/tool_search detour (the defect:
// loading a workflow instead of replying or acting). Such
// a batch is dropped and the turn escapes to the normal
// lane, where the model re-plans with tools offered. Any
// real tool call in the batch makes it executable work.
func directDetour1341(calls []model.ToolCall) bool {
	if len(calls) == 0 {
		return false
	}
	for _, tc := range calls {
		switch permissions.NormalizeToolName(tc.Name) {
		case "skill", "tool_search":
		default:
			return false
		}
	}
	return true
}
