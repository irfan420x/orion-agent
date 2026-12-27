// Package permissions implements Orion's permission/confirmation gate
// (external audit P1-O2).
//
// Before the gate, the only thing standing between the model and a
// destructive tool call was the shell denylist (an absolute block on
// known-bad commands) plus a line in the system prompt asking the
// model to confirm destructive actions — prompt text the model could
// ignore, and no check at all for file writes or network tools. The
// gate is a real enforcement point in the agent loop, before
// Registry.Execute:
//
//   - Every tool is classified (see Classify): safe tools run freely,
//     destructive tools (shell_exec, file_write, file_edit,
//     subagent_spawn — a child agent can run shell tools, so spawning
//     one must be gated or the gate is bypassable) and network tools
//     (web_fetch, web_search) need approval. The classification is
//     explicit and fail-closed (F-A21-1): every safe tool is listed
//     in the safeTools map, and a name in NO map classifies
//     ClassDestructive — an unclassified tool is never treated as
//     safe. Registry.Register additionally rejects unclassified
//     names outright, and Check denies them before consulting any
//     persisted rule, so an unknown tool can never execute ungated
//     even if Register was bypassed.
//   - A persisted rule store (permissions.json, 0600) holds
//     per-chat allow/deny rules (F-A16-3): an "always allow" tapped
//     in one chat applies to that chat only, never to other chats.
//     Rules written before rc22 carry no chat and load as legacy
//     global rules (see RuleStore); a deny rule is never prompted;
//     an allow rule never prompts either — EXCEPT in an unattended
//     (scheduled) turn (F-C3), where allow rules are ignored and
//     every gated tool is denied promptly without prompting:
//     nobody is present to approve, and a standing "always allow"
//     must never auto-run a destructive tool at 3am. Rules are
//     the user's standing decisions — for interactive turns.
//   - Anything else gated prompts the user through a Prompter — in
//     the daemon, a Telegram inline-keyboard message with Approve /
//     Deny / Always allow / Never allow buttons. The gate blocks the
//     agent loop until the user answers, the approval times out, or
//     the turn's context is cancelled. A denial is fed back to the
//     model as a "permission denied" tool result; it never crashes
//     the loop, and the model is told (in the system prompt) not to
//     retry a denied call.
//
// The shell denylist is checked by the gate itself before
// prompting. In default mode it stays ABSOLUTE: a denylisted
// command is denied without ever asking the user. In full mode
// (P0-5, main user) ordinary denylist hits lift to a fresh
// approval tap every time — never covered by, and never
// persisting, an always-allow rule — and only the named
// catastrophic exceptions (fork bomb, rm -rf /, disk wipe,
// fail-closed bounds; security/denylist_full.go) stay denied
// without asking. The tool layer enforces the same mode-aware
// denylist underneath as a second line of defence. Child gates
// never carry full mode, so children keep the absolute block.
//
// Scope: the gate applies to Telegram-driven turns (approval
// cards) and to local CLI runs (`orion run` / `orion chat`, audit
// F-03, and `orion tools exec`, F-26: terminal prompt, --yes
// auto-approve for scripts, non-TTY stdin fail-closed). A nil
// *Gate means "no gate installed" —
// core.Agent runs ungated; that is now only a hand-built/test
// configuration, not an entrypoint's.
package permissions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/irfan/orion/internal/accessmode"
	"github.com/irfan/orion/internal/browserargs"
	"github.com/irfan/orion/internal/launchargs"
	"github.com/irfan/orion/internal/security"
	"github.com/irfan/orion/internal/taskid"
)

// Class is the risk class of a tool.
type Class int

const (
	// ClassSafe tools run without approval: 24 tools on the
	// explicit safeTools allowlist below (calculator, file_read,
	// subagent list/result/stop, ...). Safe is never a default.
	ClassSafe Class = iota
	// ClassDestructive tools mutate the machine or spawn an agent
	// that can: 9 tools in the destructiveTools map below. A name
	// in none of the maps also classifies destructive (fail-closed).
	ClassDestructive
	// ClassNetwork tools send data off the machine or fetch remote
	// content the model then acts on: 13 tools in the networkTools
	// map below, plus every mcp__<server>__<tool> by prefix rule.
	ClassNetwork
)

// String renders the class for prompts and logs.
func (c Class) String() string {
	switch c {
	case ClassDestructive:
		return "destructive"
	case ClassNetwork:
		return "network"
	default:
		return "safe"
	}
}

// destructiveTools are the tools that mutate the machine (or, for
// subagent_spawn, delegate to a child agent that can mutate it).
// input is here because click/scroll/drag/type/key can
// activate, close, drop or submit things (its move op alone
// would be Safe, but one tool carries one class — the max
// over its ops; see input.go).
var destructiveTools = map[string]bool{
	"shell_exec":     true,
	"file_write":     true,
	"file_edit":      true,
	"subagent_spawn": true,
	"input":          true,
	// text_to_speech (P2-8b) execs a local synthesizer binary
	// and writes the audio file — the shell_exec/file_write
	// class, not network (the local backend sends nothing
	// off-machine). The child registry excludes it entirely.
	"text_to_speech": true,
	// browser (P2-8c) execs a local headless Chromium, runs page
	// JavaScript and makes network requests — the
	// shell_exec/file_write class, not merely network. Plan mode
	// refuses it and the child registry excludes it entirely.
	"browser": true,
	// launch (owner order 2026-12-14) execs local programs /
	// desktop entries on the owner's session — the shell_exec class
	// (plan mode refuses it; it stays in the child registry, where
	// the deny-by-default child gate denies it — ClassDestructive
	// with no approval surface in a child turn).
	"launch": true,
	// code_exec (P2-8d) execs an interpreter running
	// model-supplied code — always inside the sandbox with
	// no network and no unsandboxed fallback, but still the
	// shell_exec class: plan mode refuses it and the child
	// registry excludes it entirely.
	"code_exec": true,
}

// networkTools are the tools that move data off the machine or fetch
// remote content. cron_schedule and cron_once (M-F4) are here too
// (Audit 23 F-A23W2-15):
// it creates no network traffic itself, but a scheduled job is a
// persistent recurring agent turn, so creating one needs approval
// like a network call — the model must not commit the user to
// future unattended turns without being asked. ground and
// screenshot are here too, not in safeTools (F-M2R-6): a capture
// is read-only on the desktop, but the image is sent to the model
// provider — data leaves the machine — so the capture is a gated,
// disclosed action, never a silent auto-approved one.
// image_generate is here too (P2-8a): the prompt leaves the
// machine and the call spends the operator's provider balance, so
// it needs approval like any other network tool (and the child
// registry excludes it entirely — a subagent must never spend).
// The location tools (place_search, place_nearby, geocode,
// reverse_geocode, route) are here too: the query — and for
// nearby/reverse/route the user's own coordinates — leave the
// machine to the location provider, so the owner approves like
// web_search (an always-allow rule makes repeat use one tap for
// place-name/explicit calls; a shared-origin call prompts every
// time — see sharedOriginCall).
// They stay in the child registry like web_search, where the
// child gate denies every network tool.
var networkTools = map[string]bool{
	"cron_once":       true,
	"cron_schedule":   true,
	"web_fetch":       true,
	"web_search":      true,
	"ground":          true,
	"screenshot":      true,
	"image_generate":  true,
	"place_search":    true,
	"place_nearby":    true,
	"geocode":         true,
	"reverse_geocode": true,
	"route":           true,
	// weather (F21): the place/coords and date range leave the
	// machine to the geocoder + forecast provider, like geocode.
	"weather": true,
}

// safeTools are the tools that run without approval. This is an
// explicit allowlist, not a default: Classify returns
// ClassDestructive for any name in NONE of the three maps
// (F-A21-1), so a safe tool that is missing here can neither
// register nor run. ADD A TOOL HERE when adding a safe built-in
// tool — the declaration, this map and the factory set must agree
// (pinned by TestClassifyMapsMatchFactorySet).
//
// The entries that write state are safe only because of WHAT they
// write (F-A21-15): todo_write / task_create / task_update persist
// solely to Orion's own 0600 per-chat planning files, at paths
// derived from config and context — never a user-supplied path,
// never the shell, never the network. subagent_stop is safe
// because stopping a child is containment, not an effect: gating
// it would leave a runaway child running while approval is
// awaited. The remaining entries only read, compute, or manage
// the agent's own in-memory state.
var safeTools = map[string]bool{
	"ask_user_question": true,
	"calculator":        true,
	"cron_cancel":       true,
	"cron_enable":       true,
	"cron_list":         true,
	"datetime":          true,
	"enter_plan_mode":   true,
	"exit_plan_mode":    true,
	"file_list":         true,
	"file_read":         true,
	"glob":              true,
	"grep":              true,
	"process_list":      true,
	"self_setup":        true,
	"skill":             true,
	"subagent_list":     true,
	"subagent_result":   true,
	"subagent_stop":     true,
	"task_create":       true,
	"task_get":          true,
	"task_list":         true,
	"task_update":       true,
	"todo_write":        true,
	"tool_search":       true,
}

// NormalizeToolName is the ONE tool-name normaliser (research
// §4 rec. 1): trim surrounding whitespace and fold to lower
// case. Every tool-name entry point routes through it —
// Register and its duplicate check, RegisterFactory, the gate's
// Check denylist and applyResult, the rule store, and
// classification — so a name that differs from a mapped name
// only by case is that tool everywhere, never a second,
// unguarded identity (F-A22-6, F-A22-7). The folded form is the
// identity: map keys and every comparison use it, and the
// original display spelling is kept only on the tool itself
// (Tool.Name), never as a key. There is no second parallel map.
func NormalizeToolName(tool string) string {
	return strings.ToLower(strings.TrimSpace(tool))
}

// classifyKnown maps a normalised tool name to its explicit risk
// class. ok is false when the name is in none of the maps and is
// not an MCP tool: the class returned then is ClassDestructive
// (fail-closed), and the caller must treat the name as
// unclassified — Register rejects it, the gate denies it.
func classifyKnown(name string) (Class, bool) {
	if destructiveTools[name] {
		return ClassDestructive, true
	}
	if networkTools[name] {
		return ClassNetwork, true
	}
	if safeTools[name] {
		return ClassSafe, true
	}
	if strings.HasPrefix(name, "mcp__") {
		return ClassNetwork, true
	}
	return ClassDestructive, false
}

// Classify returns the risk class of a tool by name. The class is
// explicit: a tool in the destructive or network maps (or with the
// mcp__ prefix) is gated, a tool in the safeTools map runs freely,
// and a name in NONE of them is ClassDestructive — fail-closed
// (F-A21-1). There is no "unknown is safe" default: an unmapped
// name must be gated by every consumer that only consults Classify
// (the gate's backstop, plan-mode blocking, IsGated), and
// Registry.Register rejects unclassified names outright, so a new
// tool whose author forgot the maps can neither register nor run.
// MCP tools (mcp__<server>__<tool>) are ClassNetwork — a server is
// an external process with unknown capabilities, so every MCP tool
// needs approval when a gate is installed (rc9, audit P0 #7).
func Classify(tool string) Class {
	class, _ := classifyKnown(NormalizeToolName(tool))
	return class
}

// ClassifyKnown returns the risk class of a tool by name plus
// whether the name is explicitly classified — in one of the maps
// or an MCP (mcp__ prefix) tool. ok is false for an unclassified
// name (the class is still the fail-closed ClassDestructive).
// Register uses this to reject names the maps never heard of,
// instead of accepting them on a vacuous declaration agreement.
func ClassifyKnown(tool string) (Class, bool) {
	return classifyKnown(NormalizeToolName(tool))
}

// KnownTools returns the sorted names of every explicitly
// classified built-in tool (the three maps). MCP tools are not
// listed: they classify by the mcp__ prefix rule, not by name.
// The factory-set test pins this list to the built-in tools, so a
// map entry for a removed tool — or a built-in missing from the
// maps — fails loudly there.
func KnownTools() []string {
	out := make([]string, 0, len(destructiveTools)+len(networkTools)+len(safeTools))
	for name := range destructiveTools {
		out = append(out, name)
	}
	for name := range networkTools {
		out = append(out, name)
	}
	for name := range safeTools {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// IsGated reports whether the tool ever needs approval (i.e. it is
// not ClassSafe).
func IsGated(tool string) bool { return Classify(tool) != ClassSafe }

// Action is a persisted per-tool rule.
type Action string

const (
	// ActionAllow lets the tool run without prompting.
	ActionAllow Action = "allow"
	// ActionDeny refuses the tool without prompting.
	ActionDeny Action = "deny"
)

// Valid reports whether the action is a known rule action.
func (a Action) Valid() bool { return a == ActionAllow || a == ActionDeny }

// Rule is one persisted per-chat decision. ChatID 0 is a legacy
// global rule: it was written before rules were per-chat (rc22)
// and applies to every chat. Every rule written by rc22 or later
// carries the chat it was tapped in.
type Rule struct {
	ChatID int64  `json:"chat_id,omitempty"`
	Tool   string `json:"tool"`
	Action Action `json:"action"`
}

// approvalContext carries the chat and sender a gated tool call
// belongs to, through the agent run's context. The agent loop's
// tool context derives from the run context, so the gate sees it in
// Check without any change to the tool or model interfaces.
type approvalContext struct {
	chatID   int64
	senderID int64
}

type approvalContextKey struct{}

// WithApprovalContext returns ctx carrying the chat and sender the
// current turn belongs to. The daemon's turn handler sets it (from
// the Telegram update) before the agent runs; the gate reads it in
// Check to address the approval prompt at the right chat and to
// verify the approver is the requester (or the owner).
func WithApprovalContext(ctx context.Context, chatID, senderID int64) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, approvalContextKey{}, approvalContext{chatID: chatID, senderID: senderID})
}

// ApprovalContextFrom reads the chat/sender carried by ctx. ok is
// false when ctx carries none (e.g. a local CLI run, which never
// installs a gate anyway).
func ApprovalContextFrom(ctx context.Context) (chatID, senderID int64, ok bool) {
	if ctx == nil {
		return 0, 0, false
	}
	v, ok := ctx.Value(approvalContextKey{}).(approvalContext)
	if !ok {
		return 0, 0, false
	}
	return v.chatID, v.senderID, true
}

// unattendedContextKey is the context key for the unattended-turn
// marker (F-C3): a scheduled (cron) turn runs with nobody present,
// so it must never auto-allow through a persisted rule and must
// never wait on an approval prompt nobody will answer.
type unattendedContextKey struct{}

// WithUnattendedContext returns ctx marked as an unattended
// (scheduled) turn. Only the scheduled-turn runner sets it —
// cmd/oriond runScheduledTurn — so an interactive turn never
// carries it, and interactive behaviour is unchanged.
func WithUnattendedContext(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, unattendedContextKey{}, true)
}

// UnattendedFrom reports whether ctx marks an unattended
// (scheduled) turn.
func UnattendedFrom(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	v, _ := ctx.Value(unattendedContextKey{}).(bool)
	return v
}

// toolLessContextKey marks a turn that may call NO tools at all
// (M-J3 fix1 P1): a proactive watcher turn, whose prompt carries
// untrusted search content. Unattended alone only denies GATED
// tools — safe-class tools (cron_cancel, cron_enable, file_read,
// grep, planning writes, ask_user_question) would still run, so a
// poisoned snippet could cancel jobs or read files. Tool-less
// denies every tool, safe included, at the gate; the agent loop
// enforces it too, so a nil gate cannot bypass it.
type toolLessContextKey struct{}

// WithToolLessContext returns ctx marked tool-less (watcher turns).
func WithToolLessContext(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, toolLessContextKey{}, true)
}

// ToolLessFrom reports whether ctx marks a tool-less turn.
func ToolLessFrom(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	v, _ := ctx.Value(toolLessContextKey{}).(bool)
	return v
}

// ApprovalRequest is one gated tool call waiting on the user.
type ApprovalRequest struct {
	// ID is the opaque pending-request ID the callback data carries
	// (32 hex chars / 128 bits of randomness, never sequential).
	ID string
	// ChatID is the chat the prompt goes to; SenderID is the user
	// whose turn triggered the call (only they — or the owner —
	// may answer it).
	ChatID   int64
	SenderID int64
	// Tool and Arguments are the call as the model made it.
	Tool      string
	Arguments string
	// Restored is true for a card restored from the pending-card
	// store after a restart (M-F9): Arguments is empty (never
	// persisted — it can carry secrets) and StoredSummary carries
	// the redacted summary. Resolving it records the decision; it
	// does not run the tool (the waiting turn is gone).
	Restored      bool
	StoredSummary string
	// Card is the S6a role-aware spawn card when one applies
	// (subagent_spawn with a role); empty for every other call.
	Card string
	// Identity is the resolved egress identity for a detected
	// network form (D6 slice 2): the destination line the card
	// shows first and approvedCtx binds on approval. Nil for
	// every other call, restored cards included (their identity
	// line is already inside StoredSummary).
	Identity *EgressIdentity
}

// Summary renders the call for the approval prompt: the tool class
// plus the human-meaningful argument (command, path, URL, query),
// truncated and secret-redacted, never the raw JSON.
func (r ApprovalRequest) Summary() string {
	if r.Card != "" {
		return r.Card
	}
	if r.Identity != nil {
		// Identity first (D6): destination before command, so
		// truncation can only cut the command tail.
		return identitySummary(r.Tool, r.Arguments, r.Identity)
	}
	if r.StoredSummary != "" {
		// Sanitise on the way out too: a summary persisted
		// before sanitisation existed must not reach a
		// terminal raw (CLI gate review P2-3).
		return sanitizeSummaryText(r.StoredSummary)
	}
	return RequestSummary(r.Tool, r.Arguments)
}

// sanitizeSummaryText neutralises terminal/bidi controls in a
// summary before it is printed (CLI prompt, --yes log, approval
// card). The detail is model-controlled: a raw ESC sequence
// could clear or rewrite the prompt the operator is answering,
// a newline could fake a second "Approve? [y/N]" line, and bidi
// controls could visually reorder the command being approved
// (CLI gate review P2-3). Whitespace controls become a space
// (the summary is one line); other C0/C1 controls, DEL and bidi
// controls become U+FFFD so the tampering stays visible.
// Invalid UTF-8 bytes likewise become U+FFFD.
func sanitizeSummaryText(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch {
		case r == '\t' || r == '\n' || r == '\r' || r == '\u2028' || r == '\u2029':
			b.WriteRune(' ')
		case r < 0x20 || (r >= 0x7f && r <= 0x9f):
			b.WriteRune('\ufffd')
		case r == '\u061c' || r == '\u200e' || r == '\u200f' ||
			(r >= '\u202a' && r <= '\u202e') ||
			(r >= '\u2066' && r <= '\u2069'):
			b.WriteRune('\ufffd')
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// maxSummaryRunes caps the argument shown in an approval prompt.
const maxSummaryRunes = 200

// maxEgressSummaryRunes is the raised card budget for a detected
// egress form (D6, launch precedent): identity first, then the
// redacted command; truncation may cut the command tail, never
// the identity.
const maxEgressSummaryRunes = 4096

// identitySummary renders a detected egress call for the approval
// prompt: tool/class, the identity line, then the secret-redacted
// command. The identity line is exempt from secret redaction (the
// host is the decision, N-01 precedent) but still sanitised; the
// command is redacted as usual.
func identitySummary(tool, argsJSON string, id *EgressIdentity) string {
	prefix := fmt.Sprintf("%s (%s): %s", tool, Classify(tool), id.Line)
	cmd, _ := shellCommandArg(argsJSON)
	if NormalizeToolName(tool) == "launch" {
		// Identity first, then the canonical kind/target/argv
		// the approver is authorising (D7c).
		cmd = launchSummary(argsJSON)
	}
	cmd = strings.TrimSpace(security.RedactSecrets(cmd))
	if cmd == "" {
		return sanitizeSummaryText(prefix)
	}
	prefix += " | "
	if r := []rune(prefix + cmd); len(r) > maxEgressSummaryRunes {
		keep := maxEgressSummaryRunes - len([]rune(prefix)) - 1
		if keep < 0 {
			keep = 0
		}
		cmd = string([]rune(cmd)[:keep]) + "…"
	}
	return sanitizeSummaryText(prefix + cmd)
}

// RequestSummary renders a tool call for an approval prompt: the
// tool name and class plus the human-meaningful argument, truncated
// and secret-redacted. It never returns raw JSON: the prompt is a
// user-facing message, and the raw arguments can carry a secret the
// model pasted into a command.
func RequestSummary(tool, argsJSON string) string {
	if forms, detected := egressFormsFor(tool, argsJSON); detected {
		// Detected egress form (D6): identity-first card on
		// every surface, rendered by the default resolver.
		// The gate path prefers the resolved identity stored
		// on the request (Summary), which may come from an
		// injected resolver.
		id := renderEgressIdentity(NormalizeToolName(tool), forms)
		return identitySummary(tool, argsJSON, &id)
	}
	if summary, ok := fileCardSummary(tool, argsJSON); ok {
		return summary
	}
	class := Classify(tool)
	detail := ""
	budget := maxSummaryRunes
	if NormalizeToolName(tool) == "browser" {
		// One strict parser shared with the tool: the card shows
		// exactly the canonical call that will execute, or an
		// invalid-arguments marker — never a benign-looking
		// action decoded differently from the tool's reading.
		// The parser caps every shown field, so a larger budget
		// shows the whole target instead of truncating it away.
		// browserSummary redacts segment-wise itself: every
		// model/page-controlled segment is secret-redacted,
		// EXCEPT the canonical expect_origin, which must be
		// shown whole — it is the site being approved, and a
		// secret-shaped host label (sk-ant-...) redacted to
		// [REDACTED] would hide the decision (N-01 P3). So the
		// whole-detail RedactSecrets below must not re-run here.
		detail = browserSummary(argsJSON)
		budget = maxBrowserSummaryRunes
	} else if NormalizeToolName(tool) == "launch" {
		// Atlas review round 1 (P1): launch executes model-supplied
		// argv, so the card must show kind, target AND the whole
		// argv — one strict parser shared with the tool, a budget
		// that covers the parser's own caps.
		detail = launchSummary(argsJSON)
		budget = maxLaunchSummaryRunes
	} else {
		var raw map[string]json.RawMessage
		if err := json.Unmarshal([]byte(argsJSON), &raw); err == nil {
			detail = summaryArg(tool, raw)
		}
		if detail == "" {
			detail = strings.TrimSpace(argsJSON)
		}
		if isLocationTool(tool) {
			// Location cards carry every egress field (P2-2);
			// the budget covers the tool's own per-field caps
			// so truncation never cuts the centre/destination.
			budget = maxLocationSummaryRunes
		}
	}
	if NormalizeToolName(tool) != "browser" {
		detail = security.RedactSecrets(detail)
	}
	if r := []rune(detail); len(r) > budget {
		detail = string(r[:budget]) + "…"
	}
	detail = strings.TrimSpace(detail)
	if detail == "" {
		return sanitizeSummaryText(fmt.Sprintf("%s (%s)", tool, class))
	}
	return sanitizeSummaryText(fmt.Sprintf("%s (%s): %s", tool, class, detail))
}

// persistedSummary is the summary written to the pending-card
// store. Unlike RequestSummary (the live prompt, shown once to
// the owner), it never falls back to the raw arguments: for a
// tool with no summary argument only "tool (class)" is persisted,
// so an unpatterned secret in the arguments cannot sit in the
// store file (review fix round 1, M-F9 P3). For a detected egress
// form it persists exactly the hygienic identity line + tool/class
// and nothing else from the command (D6), so a restored card shows
// the identical identity without storing the command.
func persistedSummary(tool, argsJSON string, identity *EgressIdentity) string {
	if identity != nil {
		return sanitizeSummaryText(fmt.Sprintf("%s (%s): %s", tool, Classify(tool), identity.Line))
	}
	if NormalizeToolName(tool) == "browser" || NormalizeToolName(tool) == "launch" {
		return RequestSummary(tool, argsJSON)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal([]byte(argsJSON), &raw); err != nil || summaryArg(tool, raw) == "" {
		return fmt.Sprintf("%s (%s)", tool, Classify(tool))
	}
	return RequestSummary(tool, argsJSON)
}

// summaryArg picks the human-meaningful argument for a tool.
func summaryArg(tool string, raw map[string]json.RawMessage) string {
	// Fold for the switch (F-A22-6): a case-variant spelling
	// must still surface its command/path/URL in the prompt.
	tool = NormalizeToolName(tool)
	key := ""
	switch tool {
	case "shell_exec", "subagent_spawn":
		// shell_exec takes "command"; subagent_spawn takes "brief".
		if tool == "shell_exec" {
			key = "command"
		} else {
			key = "brief"
		}
	case "code_exec":
		key = "code"
	case "file_write", "file_edit":
		key = "path"
	case "web_fetch":
		key = "url"
	case "web_search":
		key = "query"
	case "geocode", "place_search", "place_nearby", "route", "reverse_geocode", "weather":
		// P2-2: every egress argument on the card, not just the
		// first field — coordinates/near/radius and route
		// destination+mode leave the machine exactly like
		// web_fetch's URL does.
		return locationSummary(tool, raw)
	case "launch":
		key = "target"
	default:
		return ""
	}
	var s string
	if v, ok := raw[key]; ok {
		if err := json.Unmarshal(v, &s); err == nil {
			return s
		}
		return string(v)
	}
	return ""
}

// maxLocationSummaryRunes: location tools cap text fields at 200
// runes; worst card is route (from+to+mode+labels ~450 runes).
// 640 shows every egress field whole.
const maxLocationSummaryRunes = 640

func isLocationTool(tool string) bool {
	switch NormalizeToolName(tool) {
	case "geocode", "place_search", "place_nearby", "route", "reverse_geocode", "weather":
		return true
	}
	return false
}

// locationSummary renders all egress arguments of a location tool
// call: query/category/address, centre (near name and/or lat,lon),
// radius, and for route both endpoints + mode. Fields are capped
// per-field (the tool itself refuses text over 200 runes) so one
// long field can never push another egress field off the card.
// Non-string/non-number values render as an explicit marker
// rather than raw JSON.
func locationSummary(tool string, raw map[string]json.RawMessage) string {
	text := func(key string) (string, bool) {
		v, ok := raw[key]
		if !ok {
			return "", false
		}
		var str string
		if err := json.Unmarshal(v, &str); err != nil {
			return key + "=<invalid>", true
		}
		str = cleanSummaryText(str)
		if r := []rune(str); len(r) > 210 {
			str = string(r[:210]) + "…"
		}
		return str, true
	}
	num := func(key string) (string, bool) {
		v, ok := raw[key]
		if !ok {
			return "", false
		}
		var f float64
		if err := json.Unmarshal(v, &f); err != nil {
			return key + "=<invalid>", true
		}
		return strconv.FormatFloat(f, 'f', -1, 64), true
	}
	var parts []string
	addText := func(label, key string) {
		if v, ok := text(key); ok && v != "" {
			if label != "" {
				parts = append(parts, label+" "+v)
			} else {
				parts = append(parts, v)
			}
		}
	}
	centre := func() {
		// origin:"shared" sends the owner's consented coordinates
		// to the provider; they are deliberately not in the args,
		// so the card names the egress in words.
		if v, ok := text("origin"); ok && v != "" {
			if strings.EqualFold(v, "shared") {
				parts = append(parts, "at your shared location")
			} else {
				parts = append(parts, "origin "+v)
			}
		}
		addText("near", "near")
		lat, hasLat := num("lat")
		lon, hasLon := num("lon")
		switch {
		case hasLat && hasLon:
			parts = append(parts, "at "+lat+", "+lon)
		case hasLat:
			parts = append(parts, "lat "+lat)
		case hasLon:
			parts = append(parts, "lon "+lon)
		}
	}
	switch tool {
	case "geocode":
		addText("", "address")
	case "place_search":
		addText("", "query")
		centre()
	case "place_nearby":
		addText("", "category")
		centre()
		if v, ok := num("radius_m"); ok {
			parts = append(parts, "radius "+v+" m")
		}
	case "route":
		// from/to "shared" is the consented origin endpoint:
		// name the egress, like origin:"shared" above.
		for _, field := range []string{"from", "to"} {
			if v, ok := text(field); ok && strings.EqualFold(v, "shared") {
				parts = append(parts, field+" your shared location")
			} else {
				addText(field, field)
			}
		}
		addText("mode", "mode")
	case "reverse_geocode":
		centre()
	case "weather":
		// Every egress field on the card: place or coords, the
		// explicit date range, granularity/hour window,
		// part-of-day, timezone and units.
		addText("", "place")
		centre()
		addText("granularity", "granularity")
		addText("from", "start_date")
		addText("to", "end_date")
		if v, ok := num("start_hour"); ok {
			parts = append(parts, "start_hour "+v)
		}
		if v, ok := num("end_hour"); ok {
			parts = append(parts, "end_hour "+v)
		}
		addText("part_of_day", "part_of_day")
		addText("timezone", "timezone")
		addText("units", "units")
	}
	return strings.Join(parts, " · ")
}

// maxBrowserSummaryRunes: browserargs caps selector/text at 192
// bytes, type value at 512 bytes and hosts at DNS length, so
// this budget always shows the whole decision-relevant target.
// Worst type card: fixed wording ~120 runes + canonical origin
// <=267 (https:// + 253-byte host + :port) + quoted selector
// <=578 + quoted value <=1538 (512 bytes, %q escaping a 2-byte
// non-printable rune to \uXXXX is the widest expansion) —
// total <=2503, plus the r647 grant notice (<=132 runes) =
// <=2635, under the 2720 budget, so truncation never cuts the
// origin, selector, value, closing delimiter or grant notice.
const maxBrowserSummaryRunes = 2720

// browserSessionAction reports whether a browser call drives the
// operator's logged-in existing session (vs one-shot headless
// extract), decided by the SAME strict parser the tool executes
// with. Session actions never honour or persist an "always
// allow" rule. Unparseable args fail closed as session: the gate
// cannot prove the call is a headless extract, so it prompts
// every time and the tool then refuses the invalid call.
func browserSessionAction(tool, argsJSON string) bool {
	if NormalizeToolName(tool) != "browser" {
		return false
	}
	a, err := browserargs.Parse([]byte(argsJSON))
	if err != nil {
		return true
	}
	return a.IsSession()
}

// ordinaryBrowser561 reports whether a browser call is ordinary
// browsing that full access must not block (r561, Atlas pivot
// 4b193ee7 priority 3): read-only or tab-navigation actions with
// no chained mutation. Click, type and navigate with a chained
// type/click leg mutate the operator's logged-in session and
// still prompt every time, in every mode. Unparseable args fail
// closed as not ordinary, decided by the same strict parser the
// tool executes with.
func ordinaryBrowser561(tool, argsJSON string) bool {
	if NormalizeToolName(tool) != "browser" {
		return false
	}
	a, err := browserargs.Parse([]byte(argsJSON))
	if err != nil {
		return false
	}
	switch a.Action {
	case "extract", "auto", "snapshot", "scroll", "verify":
		return true
	case "navigate":
		return a.Selector == "" && a.Text == "" && a.Value == ""
	}
	return false
}

// maxLaunchSummaryRunes: launchargs caps target at 512 bytes and
// argv at 16×256 bytes (plus the kind); this budget always shows the
// whole decision on the card instead of truncating it away.
const maxLaunchSummaryRunes = 4096

// cleanSummaryText strips control/format characters and trims, so a
// field cannot render differently than the bytes that execute.
func cleanSummaryText(v string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || (r >= 0x202a && r <= 0x202e) ||
			(r >= 0x2066 && r <= 0x2069) || r == 0x200e || r == 0x200f ||
			r == 0x061c || r == 0x2028 || r == 0x2029 || r == 0xfeff {
			return ' '
		}
		return r
	}, v))
}

// cleanTypeValue325b prepares a browser type value for the card:
// format/bidi characters are space-mapped like cleanSummaryText,
// but LF/TAB survive (the %q rendering escapes them visibly, so
// no raw newline can fake card lines) and nothing is trimmed —
// leading/trailing whitespace is part of what will be typed, and
// "a\nb" must never render identically to "a b" (r325b).
// browserargs already refuses every other control in the value;
// the mapping here is defense in depth.
func cleanTypeValue325b(v string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		if r < 0x20 || r == 0x7f || (r >= 0x202a && r <= 0x202e) ||
			(r >= 0x2066 && r <= 0x2069) || r == 0x200e || r == 0x200f ||
			r == 0x061c || r == 0x2028 || r == 0x2029 || r == 0xfeff {
			return ' '
		}
		return r
	}, v)
}

// launchSummary renders the canonical launch call for the approval
// prompt: kind, target and the whole argv (Atlas review round 1,
// P1 — the card used to show only target, hiding kind=binary and
// every model-supplied arg). Invalid args render as an explicit
// marker, never raw JSON and never a guessed benign call.
func launchSummary(argsJSON string) string {
	a, err := launchargs.Parse([]byte(argsJSON))
	if err != nil {
		return "launch call (invalid arguments hidden; the tool will refuse it)"
	}
	detail := "launch kind=" + a.Kind + " target=" + cleanSummaryText(a.Target)
	if len(a.Args) > 0 {
		parts := make([]string, 0, len(a.Args))
		for _, s := range a.Args {
			parts = append(parts, cleanSummaryText(s))
		}
		detail += " args=[" + strings.Join(parts, ", ") + "]"
	}
	if a.WaitMs > 0 {
		detail += fmt.Sprintf(" wait_ms=%d", a.WaitMs)
	}
	return detail
}

// launchRestrictedCall reports whether a launch call carries
// model-supplied argv or names a raw binary: such calls prompt
// every time and never honour/persist an "always allow" rule
// (Atlas review round 1, P1 — a standing allow earned on a benign
// launch must not cover an arg-bearing call). Decided by the same
// strict parser the tool executes with; unparseable args fail
// closed as restricted.
func launchRestrictedCall(tool, argsJSON string) bool {
	if NormalizeToolName(tool) != "launch" {
		return false
	}
	a, err := launchargs.Parse([]byte(argsJSON))
	if err != nil {
		return true
	}
	return len(a.Args) > 0 || a.Kind == "binary"
}

// sharedOriginCall reports whether a location call spends the
// owner's consented shared location (origin:"shared" on
// place_search/place_nearby, from/to:"shared" on route). Such
// calls prompt every time and never honour or persist an "always
// allow" rule — the browser-session precedent: consent to share a
// location for nearby searches is not standing approval to send
// those coordinates to a provider whenever the model asks, and an
// always-allow earned on a place-name search must not silently
// cover the owner's own coordinates. Unparseable args on a tool
// that can carry "shared" fail closed as shared.
func sharedOriginCall(tool, argsJSON string) bool {
	var fields []string
	switch NormalizeToolName(tool) {
	case "place_search", "place_nearby":
		fields = []string{"origin"}
	case "route":
		fields = []string{"from", "to"}
	default:
		return false
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal([]byte(argsJSON), &raw); err != nil {
		return true
	}
	for _, field := range fields {
		v, ok := raw[field]
		if !ok {
			continue
		}
		var str string
		if err := json.Unmarshal(v, &str); err != nil {
			return true // cannot prove it is not "shared"
		}
		if strings.EqualFold(strings.TrimSpace(str), "shared") {
			return true
		}
	}
	return false
}

// sessionSensitiveCall is the union of the "prompt every time"
// calls: browser session actions, arg-bearing/binary launches,
// shared-origin location calls and detected egress forms (D6:
// a standing always-allow earned on `ls` must never cover a
// future `curl …`).
func sessionSensitiveCall(tool, argsJSON string) bool {
	return browserSessionAction(tool, argsJSON) || launchRestrictedCall(tool, argsJSON) || sharedOriginCall(tool, argsJSON) || egressFreshCall(tool, argsJSON)
}

// browserSummary renders the canonical browser call for the
// approval prompt: action + target, never URL
// userinfo/query/fragment (session tokens live there).
// Snapshot acts on the current (first) Firefox tab, whose host
// the gate cannot know — the card says so explicitly instead
// of implying a known site. Click instead names the canonical
// expect_origin the operator is approving (N-01) FIRST, before
// the target, and the target is quoted with escapes visible:
// target text is page/model-controlled and can embed a fake
// "on https://evil.example (current Firefox tab...)" tail, so
// the real origin must be the first one read and the fake one
// must read as quoted text (N-01 P3). The tool re-checks the
// tab is still that origin immediately before clicking, so
// approving one site can never click another. Redaction is
// segment-wise here (RequestSummary does not re-redact browser
// detail): URL/target segments are secret-redacted, the
// canonical expect_origin is exempt and shown whole — a
// secret-shaped host label is still the site being approved.
// Invalid args render as an explicit marker, never raw JSON
// and never a guessed benign action.
func browserSummary(argsJSON string) string {
	a, err := browserargs.Parse([]byte(argsJSON))
	if err != nil {
		return "browser call (invalid arguments hidden; the tool will refuse it)"
	}
	clean := cleanSummaryText
	detail := "browser " + a.Action
	if a.Action == "navigate" || a.Action == "snapshot" || a.Action == "click" || a.Action == "type" || a.Action == "scroll" || a.Action == "accept_dialog" || a.Action == "enter_code" || a.Action == "verify" || a.Action == "chain" {
		detail += " via firefox"
	}
	switch a.Action {
	case "extract", "auto", "navigate":
		if strings.HasPrefix(strings.ToLower(a.URL), "data:") {
			detail += " data:text/html (inline)"
		} else if u, err := url.Parse(a.URL); err == nil && u.Host != "" {
			hidden := u.RawQuery != "" || u.ForceQuery || u.Fragment != ""
			u.User, u.RawQuery, u.ForceQuery, u.Fragment = nil, "", false, ""
			// Host whole (it is the decision); path capped with
			// an explicit marker so truncation is never silent.
			if r := []rune(u.Path); len(r) > 120 {
				u.Path = string(r[:120]) + "…"
			}
			detail += " " + security.RedactSecrets(u.String())
			if hidden {
				detail += " (query/fragment hidden)"
			}
		} else {
			detail += " " + security.RedactSecrets(clean(a.URL))
		}
	case "click":
		// Origin first, target quoted after it (see doc above).
		// %q escapes embedded quotes/backslashes, so the target
		// cannot break out of its delimiters and pose as card
		// wording; redaction runs on the target segment only.
		detail += " on " + a.ExpectOrigin + " (current Firefox tab; refused if the tab has moved to another origin);"
		if a.Selector != "" {
			detail += fmt.Sprintf(" selector=%q", security.RedactSecrets(clean(a.Selector)))
		} else {
			detail += fmt.Sprintf(" text=%q", security.RedactSecrets(clean(a.Text)))
		}
	case "type":
		// Origin first, then selector, then the exact value
		// being typed, quoted (same anti-spoof order as click).
		detail += " on " + a.ExpectOrigin + " (current Firefox tab; refused if the tab has moved to another origin);"
		if a.DefaultSelector406 {
			// r432 standalone defsel: card names the exact
			// fallback the executor will resolve (r406 wording).
			detail += fmt.Sprintf(" type into default selector (textarea[name=q] else input[name=q], exactly one visible match) value=%q",
				security.RedactSecrets(cleanTypeValue325b(a.Value)))
		} else {
			detail += fmt.Sprintf(" selector=%q value=%q",
				security.RedactSecrets(clean(a.Selector)), security.RedactSecrets(cleanTypeValue325b(a.Value)))
		}
	case "scroll":
		detail += " on " + a.ExpectOrigin + " (current Firefox tab; refused if the tab has moved to another origin);"
		if a.Selector != "" {
			detail += fmt.Sprintf(" selector=%q into view", security.RedactSecrets(clean(a.Selector)))
		} else {
			detail += " " + a.Direction
		}
	case "snapshot":
		detail += " of current Firefox tab"
	case "verify":
		// r650: read-only state assertion; origin first,
		// expected phrase quoted after it.
		detail += " on " + a.ExpectOrigin + " (current Firefox tab; refused if the tab has moved to another origin);"
		detail += fmt.Sprintf(" read the page and check it shows %q (no changes made)",
			security.RedactSecrets(clean(a.Text)))
	case "accept_dialog":
		// r648: origin first, exact dialog text quoted after
		// it (same anti-spoof order as click); the bound is
		// one matching confirm, once, within 2 minutes — every
		// other dialog still dismisses.
		detail += " on " + a.ExpectOrigin + " (current Firefox tab);"
		detail += fmt.Sprintf(" accept the next confirm dialog showing %q once within 2 minutes when the approved click re-runs; any other dialog is dismissed",
			security.RedactSecrets(clean(a.Text)))
	case "chain":
		// r652: origin first, then every leg quoted in order
		// (caps guarantee the whole chain fits the card);
		// navigate legs show path only, query hidden like
		// navigate. Stops at first refusal/origin move.
		detail += " on " + a.ExpectOrigin + " (current Firefox tab; refused if the tab has moved to another origin);"
		for i, leg := range a.Steps652 {
			switch leg.Kind {
			case "click_text":
				detail += fmt.Sprintf(" leg %d click text=%q;", i+1, security.RedactSecrets(clean(leg.Target)))
			case "click_selector":
				detail += fmt.Sprintf(" leg %d click selector=%q;", i+1, security.RedactSecrets(clean(leg.Target)))
			case "assert_text":
				// r682: read-only end-state assertion, quoted
				// like the standalone verify card.
				detail += fmt.Sprintf(" leg %d verify page shows %q (no changes made);", i+1, security.RedactSecrets(clean(leg.Target)))
			case "navigate_url":
				path := "/"
				if u, err := url.Parse(leg.Target); err == nil && u.Path != "" {
					path = u.Path
					if r := []rune(path); len(r) > 120 {
						path = string(r[:120]) + "…"
					}
				}
				detail += fmt.Sprintf(" leg %d navigate %s;", i+1, security.RedactSecrets(clean(path)))
			}
		}
		detail += " origin re-checked before every leg, stops on refusal"
	case "enter_code":
		// r649: origin first, selector quoted after it. The
		// card is the owner's consent to be asked for the
		// one-time code and have it typed once into that
		// field; the code itself is never in args/card/result.
		detail += " on " + a.ExpectOrigin + " (current Firefox tab; refused if the tab has moved to another origin);"
		detail += fmt.Sprintf(" ask you for the one-time code in chat and type it once into selector=%q; the code stays hidden from the model and history, expires in 3 minutes, and declining types nothing",
			security.RedactSecrets(clean(a.Selector)))
	}
	if a.Action == "navigate" && a.NavigateChain379b() {
		// r379b chained legs: the card names the whole chain —
		// site above (the bound origin), then type selector +
		// exact value, then click target — same quoting and
		// redaction as standalone click/type cards.
		if a.ChainType379b() && a.DefaultSelector406 {
			// r406: no selector was given; the card names the
			// exact fallback the executor will resolve.
			detail += fmt.Sprintf("; then type into default selector (textarea[name=q] else input[name=q], exactly one visible match) value=%q",
				security.RedactSecrets(cleanTypeValue325b(a.Value)))
		} else if a.ChainType379b() {
			detail += fmt.Sprintf("; then type into selector=%q value=%q",
				security.RedactSecrets(clean(a.Selector)), security.RedactSecrets(cleanTypeValue325b(a.Value)))
		}
		if a.MediaChain583() {
			// r583: the sentinel selector is not a click — the
			// executor opens the first video result itself.
			detail += "; then open the first video result and verify its title (no snapshot)"
		} else if sel, text, ok := a.ChainClick379b(); ok {
			if sel != "" {
				detail += fmt.Sprintf("; then click selector=%q", security.RedactSecrets(clean(sel)))
			} else {
				detail += fmt.Sprintf("; then click text=%q", security.RedactSecrets(clean(text)))
			}
		}
		detail += " (refused if the page lands on another origin)"
	}
	if a.Action == "auto" {
		detail += " (tries headless, then the Firefox session, then a real browser window)"
	}
	// r647: announce the task-scoped grant on the card that
	// creates it, so approval is informed. Wording is
	// conditional: the summary does not know the access mode,
	// and default mode never grants.
	if _, mutating := browserMutatingOrigin647("browser", argsJSON); mutating {
		detail += "; in full-access mode approving also allows further click/type on this origin in this task for 10 minutes without another card"
	}
	return detail
}

// pendingRequest is a registered approval wait: the request plus the
// channel Resolve delivers on. resolved records the outcome Resolve
// delivered (set under the gate mutex before the channel send), so a
// timer/cancel branch that fires in the same instant as a tap can
// prefer the delivered result instead of denying a call the user
// just approved (F-A5-P2-20).
//
// settled + timer close the race by construction (F-A6-P2-8): the
// timer branch, the cancellation branch and Resolve all settle the
// request through one mutex-guarded transition (see settle), so
// exactly one of them wins. The loser observes the winner's
// outcome: a Resolve that loses to the timer returns false (the
// callback handler then reports the request expired, instead of
// telling the user "Approved" for a call the gate denied), and a
// timer branch that loses to Resolve honours the approval. Before
// this, Resolve never stopped the timer and the timer branch only
// re-checked the recorded outcome — a tap landing after that
// re-check but before the expiry hook still produced "approved"
// on the card and "denied" in the loop.
type pendingRequest struct {
	req      ApprovalRequest
	ch       chan pendingResult
	resolved *pendingResult
	// timer is the approval-window timer Check armed for this
	// request (nil until Check creates it); Resolve stops it
	// under the gate mutex as part of settling, so a stopped
	// timer can never fire after the request is answered.
	timer *time.Timer
	// expiresAt bounds Resolve (M-F9): a tap after the card's
	// expiry is refused even if it races the timer.
	expiresAt time.Time
	// settled is true once exactly one of Resolve, the timer
	// branch or the cancellation branch has claimed the
	// request. It is read and written only under the gate
	// mutex, and settle is the only transition that sets it.
	settled bool
}

// pendingResult is what Resolve delivers: whether the user approved,
// and an optional rule to persist ("always allow" / "never allow").
type pendingResult struct {
	approved bool
	persist  *Action
}

// DefaultTimeout bounds how long the gate waits for an approval
// before denying. It is deliberately shorter than the default
// per-step tool timeout (120s), so a silent user produces a clean
// "approval timed out" denial instead of a context-cancellation
// error from the tool timeout.
const DefaultTimeout = 90 * time.Second

// Prompter asks the user to approve a request: it sends the prompt
// (in the daemon, a Telegram message with inline Approve/Deny
// buttons) and returns promptly. The gate waits for Resolve —
// invoked by the callback handler when the user taps a button —
// it does not wait inside the prompter. A prompter error denies the
// call (the user was never asked, so nothing may run).
type Prompter func(ctx context.Context, req ApprovalRequest) error

// Gate is the permission/confirmation gate. A nil *Gate means "no
// gate installed". A Gate with a nil Prompter denies
// every gated call: approval was requested but nobody can ask the
// user, so failing closed is the only safe answer.
//
// The gate is safe for concurrent use: several chats' turns may wait
// on approvals at once, and Resolve may arrive from the polling
// goroutine while Check waits.
type Gate struct {
	mu       sync.Mutex
	rules    *RuleStore
	prompter Prompter
	timeout  time.Duration
	pending  map[string]*pendingRequest
	// onExpire, when set via SetOnExpire, is called (once, outside
	// the gate mutex) when a pending request dies unanswered — the
	// approval window elapsed, or the turn was cancelled. The
	// daemon uses it to expire the approval card in place, so a
	// dead card never keeps live-looking buttons (the rc8 incident:
	// a tap on an already-timed-out card looks exactly like a
	// broken button). It is NOT called when Resolve answers the
	// request, nor when the prompter fails (no card was sent).
	// It must return promptly — spawn a goroutine for slow work
	// (a network call) — because Check calls it before returning
	// the denial.
	onExpire func(ApprovalRequest)
	// logger receives gate diagnostics (prompter failures and
	// other silent paths — F-A5-P2-22). It defaults to stderr;
	// SetLogger replaces it. loggerMu guards it.
	logger   *log.Logger
	loggerMu sync.RWMutex
	// toolClasses, when set via SetToolClasses, is the
	// per-tool risk class the tools framework collected from the
	// tools' own RiskClass() declarations. It can only RAISE a
	// tool's class, never lower it below the hardcoded maps
	// (see classify): the maps are the authority, and a
	// declaration that disagrees with them is rejected at
	// registration (Registry.Register), so the installed map
	// never downgrades a gated tool to Safe.
	// toolClassesMu guards it (a dedicated mutex, not mu, so
	// classify can never deadlock against a caller holding mu).
	toolClasses   map[string]Class
	toolClassesMu sync.RWMutex
	// cardStore, when set via SetPendingCardStore, persists
	// pending approval cards across restart (M-F9).
	cardStore *PendingCardStore
	// decisionRecorder, when set via SetDecisionRecorder, receives
	// every approval decision (M-G5 trust receipts) so the app can
	// append it to the hash-chained audit log. Guarded by
	// recorderMu, not mu: recording happens after Check/Resolve
	// release the gate mutex.
	decisionRecorder func(DecisionRecord)
	recorderMu       sync.RWMutex
	// sourcePrefix, when set (NewChildGate: "child-"; the CLI
	// approver: "cli-"/"cli-yes-"), is prepended to every
	// recorded decision's Source so decisions from different
	// surfaces are distinguishable in the audit log (M-G5 fix
	// round 1, P2-2; CLI gate review P3). Set at construction /
	// bind time, before the gate serves checks; read without a
	// lock like rules/prompter.
	sourcePrefix string
	// spawnCarder, when set via SetSpawnCarder (S6a), renders the
	// role-aware subagent_spawn approval card and flags a spawn that
	// must be approved fresh every time. Guarded by mu.
	spawnCarder SpawnCarder
	// childPolicy, when set via SetChildPolicy (S6a), is the child
	// role's allowlist + write-scope + shell policy. check consults it
	// right after the denylist / classification gates and before any
	// rule lookup or prompt: a child never prompts and never honours a
	// persisted rule. Guarded by mu.
	childPolicy *ChildPolicy
	// accessMode is the shared owner security mode. Zero =
	// default. Full (P0-5) lets denylist hits enter the approval
	// prompt fresh every time instead of the denylist pre-deny;
	// only catastrophic exceptions stay denylist-denied and
	// gated classes still ask. Child gates never get full set.
	accessMode accessmode.Mode
	// identityResolver, when set via SetIdentityResolver, maps
	// detected egress forms to the bound identity (D6).
	// Guarded by mu.
	identityResolver IdentityResolver
	// browserGrants647 holds task-scoped same-origin browser
	// approval grants (r647, gate_browsergrant647.go). Guarded
	// by mu; in-memory only, never persisted.
	browserGrants647 map[browserGrant647Key]*browserGrant647
}

// DecisionRecord is one permission-gate decision (M-G5): the tool,
// the chat, whether it was approved, and how the decision was
// reached. It deliberately carries no arguments — the audit record
// built from it must never contain argument contents.
type DecisionRecord struct {
	Tool     string
	ChatID   int64
	Approved bool
	// Source: prompt, prompt-always, prompt-never, restored,
	// restored-always, restored-never, restored-expired, rule,
	// denylist, unclassified, unattended, no-approver,
	// prompt-failed, timeout, cancelled. Child-gate decisions
	// carry the same sources with a "child-" prefix, CLI
	// decisions with "cli-" (terminal/fail-closed) or "cli-yes-"
	// (--yes auto-approval).
	Source string
}

// SetDecisionRecorder installs the approval-decision recorder
// (M-G5). Nil clears it. The recorder is called synchronously
// before Check/Resolve return, outside the gate mutex; it must be
// prompt (the app's recorder is one audit-log append). Recording
// is fail-open by design: a panicking recorder is recovered and
// logged, and the app's recorder logs a failed audit append
// without changing the decision — a broken audit log must not
// wedge approvals, and the gap stays visible in the daemon log
// rather than silent.
func (g *Gate) SetDecisionRecorder(fn func(DecisionRecord)) {
	if g == nil {
		return
	}
	g.recorderMu.Lock()
	g.decisionRecorder = fn
	g.recorderMu.Unlock()
}

// recordDecision delivers one decision to the recorder, if any.
func (g *Gate) recordDecision(rec DecisionRecord) {
	if g == nil {
		return
	}
	g.recorderMu.RLock()
	fn := g.decisionRecorder
	g.recorderMu.RUnlock()
	if fn == nil {
		return
	}
	if g.sourcePrefix != "" && !strings.HasPrefix(rec.Source, g.sourcePrefix) {
		rec.Source = g.sourcePrefix + rec.Source
	}
	defer func() {
		if r := recover(); r != nil {
			g.logf("approval decision recorder panicked for tool %q: %v", rec.Tool, r)
		}
	}()
	fn(rec)
}

// SetPendingCardStore installs the pending-card store and restores
// any approval cards left pending by a previous process: each is
// re-registered as pending (Restored, original expiry, timer armed
// for the remaining window) so a tap on the pre-restart card still
// resolves exactly once. Restoring is audit-logged per card.
func (g *Gate) SetPendingCardStore(store *PendingCardStore) {
	if g == nil || store == nil {
		return
	}
	g.mu.Lock()
	g.cardStore = store
	if g.pending == nil {
		g.pending = map[string]*pendingRequest{}
	}
	g.mu.Unlock()
	for _, c := range store.List("approval") {
		req := ApprovalRequest{ID: c.ID, ChatID: c.ChatID, SenderID: c.SenderID, Tool: c.Tool,
			Restored: true, StoredSummary: c.Summary}
		pr := &pendingRequest{req: req, ch: make(chan pendingResult, 1), expiresAt: c.ExpiresAt}
		g.mu.Lock()
		if _, exists := g.pending[c.ID]; exists {
			g.mu.Unlock()
			continue
		}
		g.pending[c.ID] = pr
		g.mu.Unlock()
		remaining := time.Until(c.ExpiresAt)
		timer := time.AfterFunc(remaining, func() {
			if g.settle(pr, nil) {
				g.forgetCard(c.ID)
				store.Audit("pending_card_expire", "approval "+c.ID+" tool "+c.Tool)
				// M-G5 fix round 1 (P2-2): an unanswered
				// restored card is a denied decision and is
				// recorded like any other; the settle win
				// guarantees exactly once vs an expired
				// Resolve racing this timer.
				g.recordDecision(DecisionRecord{
					Tool: NormalizeToolName(req.Tool), ChatID: req.ChatID,
					Approved: false, Source: "restored-expired",
				})
				if hook := g.onExpireHook(); hook != nil {
					hook(req)
				}
			}
		})
		g.mu.Lock()
		pr.timer = timer
		g.mu.Unlock()
		store.Audit("pending_card_restore", "approval "+c.ID+" tool "+c.Tool)
		g.logf("restored pending approval %s tool %q chat %d (expires %s)", c.ID, c.Tool, c.ChatID, c.ExpiresAt.Format(time.RFC3339))
	}
}

// PendingCardStore returns the installed card store, or nil. The
// messaging wiring shares it with the question registry so both
// card kinds live in one signed store.
func (g *Gate) PendingCardStore() *PendingCardStore {
	if g == nil {
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.cardStore
}

// NoteCardMessage records the sent card's message ID in the store
// (so a restored card's expiry edit can address it).
func (g *Gate) NoteCardMessage(id string, msgID int64) {
	store := g.PendingCardStore()
	if store == nil {
		return
	}
	if c, ok := store.Get(id); ok {
		c.MsgID = msgID
		if err := store.Put(c); err != nil {
			g.logf("approval request %s: persist card message id failed: %v", id, err)
		}
	}
}

// forgetCard removes a settled card from the store (no-op
// without one). A save failure is logged, never swallowed: the
// card is deleted in memory and the store retries/flushes on the
// next save, but until one succeeds an answered card could
// reappear after a restart (review fix round 1, M-F9 P3).
func (g *Gate) forgetCard(id string) {
	if store := g.PendingCardStore(); store != nil {
		if err := store.Remove(id); err != nil {
			g.logf("approval request %s: remove pending card failed (will retry on next save): %v", id, err)
		}
	}
}

// NewGate builds a gate over rules (may be nil: no standing rules)
// with prompter (may be nil: every gated call is denied). Use
// SetTimeout to override DefaultTimeout.
func NewGate(rules *RuleStore, prompter Prompter) *Gate {
	return &Gate{
		rules:    rules,
		prompter: prompter,
		timeout:  DefaultTimeout,
		pending:  map[string]*pendingRequest{},
		logger:   log.New(os.Stderr, "orion/permissions: ", log.LstdFlags),
	}
}

// SetAccessMode installs the shared owner security mode (config
// access_mode). Call at construction, before checks. Nil-safe.
func (g *Gate) SetAccessMode(mode accessmode.Mode) {
	if g == nil {
		return
	}
	g.accessMode = mode.Normalize()
}

// SetSourcePrefix sets the audit-source prefix prepended to
// every recorded decision (see sourcePrefix). Call it at
// construction/bind time, before the gate serves checks — it is
// read without a lock on the recording path. Nil-safe.
func (g *Gate) SetSourcePrefix(prefix string) {
	if g == nil {
		return
	}
	g.sourcePrefix = prefix
}

// NewChildGate builds the non-interactive, deny-by-default gate for
// subagent child agents (F-A23-2). A child turn has no approval
// surface — no Telegram card can be shown for it and no user is
// present in the child turn — so the gate is built with no rule
// store and no prompter: every gated (destructive or network) tool
// is denied PROMPTLY with "no approver is configured", never
// prompted and never left waiting the approval window. ClassSafe
// tools still run, so a child keeps the read/compute tools it
// needs (file_read, grep, calculator, task_create). The tools a
// gate cannot restrain because they are classified safe (ground,
// screenshot) are removed from the child registry instead
// (internal/app newChildRegistry), and input is both removed
// there and denied here (ClassDestructive) — either control
// alone closes the hole, and both together survive a future
// registry or classification change to one of them.
func NewChildGate() *Gate {
	g := NewGate(nil, nil)
	// M-G5 fix round 1 (P2-2): child decisions are recorded with
	// a "child-" source prefix (e.g. child-no-approver) once the
	// app wires a recorder, so approval history distinguishes a
	// subagent's denied gated call from the parent gate's.
	g.sourcePrefix = "child-"
	return g
}

// Rules returns the gate's standing-rule store, or nil when the
// gate has none (a nil-rules gate prompts for everything). It
// exists so the daemon can wire the owner-only /rules command
// (F-A17-6) to the same store the gate consults — list, delete
// and scope operate on the live rules, never on a copy. The
// store pointer is fixed at construction, so reading it needs
// no lock.
func (g *Gate) Rules() *RuleStore {
	if g == nil {
		return nil
	}
	return g.rules
}

// SetLogger replaces the gate's diagnostic logger. A nil logger is
// ignored. It never blocks on a waiting Check.
func (g *Gate) SetLogger(l *log.Logger) {
	if g == nil || l == nil {
		return
	}
	g.loggerMu.Lock()
	defer g.loggerMu.Unlock()
	g.logger = l
}

// logf writes a formatted diagnostic line, never panicking on a nil
// logger.
func (g *Gate) logf(format string, args ...any) {
	if g == nil {
		return
	}
	g.loggerMu.RLock()
	l := g.logger
	g.loggerMu.RUnlock()
	if l != nil {
		l.Printf(format, args...)
	}
}

// SetTimeout overrides how long Check waits for an approval. A
// non-positive value restores DefaultTimeout.
func (g *Gate) SetTimeout(d time.Duration) {
	if g == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if d <= 0 {
		d = DefaultTimeout
	}
	g.timeout = d
}

// SetToolClasses installs the per-tool risk classes the tools
// framework collected from the tools' own RiskClass()
// declarations. The map is copied, so later mutation of the
// caller's map cannot change the gate. A nil/empty map clears the
// installed classes (the hardcoded maps then decide alone).
// Installed classes can only RAISE a tool's class, never lower
// it: classify() returns the hardcoded maps' answer whenever
// Classify calls the tool destructive or network, and consults
// the installed map only for tools Classify calls safe (see
// classify). Tools absent from the map fall back to Classify, so
// MCP tools (mcp__ prefix) and unknown tools are unaffected.
// Safe for concurrent use with Check.
func (g *Gate) SetToolClasses(classes map[string]Class) {
	if g == nil {
		return
	}
	g.toolClassesMu.Lock()
	defer g.toolClassesMu.Unlock()
	if len(classes) == 0 {
		g.toolClasses = nil
		return
	}
	m := make(map[string]Class, len(classes))
	for name, class := range classes {
		if name = NormalizeToolName(name); name != "" {
			m[name] = class
		}
	}
	g.toolClasses = m
}

// classify returns the risk class of a tool. The hardcoded maps
// (Classify) are the authority: a tool Classify calls destructive
// or network is gated even if an installed declaration says safe
// — the installed map can only raise a tool Classify calls safe,
// never lower one Classify gates. The two must agree for every
// built-in tool — Register enforces that at registration time —
// so in production the installed map never changes what Classify
// decides; this is the fail-closed backstop for a hand-built map
// (a test, or a future caller that bypasses Register).
func (g *Gate) classify(tool string) Class {
	tool = NormalizeToolName(tool)
	base := Classify(tool)
	if g == nil {
		return base
	}
	if base != ClassSafe {
		return base
	}
	g.toolClassesMu.RLock()
	declared, ok := g.toolClasses[tool]
	g.toolClassesMu.RUnlock()
	if !ok {
		return base
	}
	return declared
}

// SetOnExpire installs the hook called when a pending request dies
// unanswered (timeout or turn cancellation). A nil hook removes it.
// It is safe for concurrent use with a waiting Check: the hook is
// read once, outside the gate mutex, when the request expires.
func (g *Gate) SetOnExpire(fn func(ApprovalRequest)) {
	if g == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.onExpire = fn
}

// onExpireHook returns the installed expiry hook, or nil.
func (g *Gate) onExpireHook() func(ApprovalRequest) {
	if g == nil {
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.onExpire
}

// Timeout returns the approval wait bound.
func (g *Gate) Timeout() time.Duration {
	if g == nil {
		return DefaultTimeout
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.timeout <= 0 {
		return DefaultTimeout
	}
	return g.timeout
}

// Check decides whether the tool call may run. It returns
// (true, "", approvedCtx) when allowed and (false, reason, ctx)
// when denied; approvedCtx is ctx plus the bound egress identity
// for an approved detected form (D6), ctx unchanged otherwise —
// the caller MUST execute hooks/journal/tool with approvedCtx.
// reason is a
// human-readable explanation the agent feeds back to the model (it
// never contains secrets: arguments are summarised through
// RequestSummary, never quoted raw). Denial paths, in order:
//
//  1. the shell denylist — checked BEFORE any rule or prompt, so a
//     denylisted command is denied without ever asking the user and
//     no "always allow" rule can rescue it. An approval can never
//     authorise a denylisted command;
//  2. an unclassified tool name (F-A21-1) — denied outright, before
//     any rule is consulted and without prompting: the system
//     cannot classify the tool, so the user cannot meaningfully
//     approve it;
//  3. a persisted rule for this chat (deny rules are never prompted,
//     allow rules never prompt either); a rule from another chat
//     never applies here (F-A16-3 — per-chat isolation at the
//     permission layer, matching the history/model/budget layers);
//     a legacy global rule, written before rules were per-chat,
//     still applies to every chat, combining deny-wins with the
//     chat's own rule (F-25). In an UNATTENDED (scheduled)
//     turn (F-C3) an allow rule is IGNORED — nobody is present,
//     so a standing "always allow" must never auto-run a
//     destructive or network tool at 3am; a deny rule still
//     denies, promptly, as before;
//  4. safe tools (allowed outright);
//  5. in an unattended turn, every remaining gated tool is denied
//     PROMPTLY, without prompting and without waiting the
//     approval window: nobody is there to answer, so waiting
//     90s per call would burn the scheduled tick on an answer
//     that never comes;
//  6. the prompter + the user's answer (or the timeout / turn
//     cancellation, which deny) — interactive turns only.
//
// A nil gate allows everything: "no gate installed" is a
// hand-built configuration, not a denial.
//
// Check also records the outcome with the decision recorder
// (M-G5), except a plain safe-tool pass, which is not an approval
// decision; a nil gate records nothing.
func (g *Gate) Check(ctx context.Context, tool, args string) (bool, string, context.Context) {
	approved, reason, _, approvedCtx := g.CheckDetailed(ctx, tool, args)
	return approved, reason, approvedCtx
}

// CheckDetailed is Check plus the typed decision source (the same
// value recorded in DecisionRecord.Source, without any audit
// source prefix): "prompt"/"prompt-never" is an owner decline,
// "prompt-failed" means the prompter itself failed so nobody was
// asked (e.g. non-TTY CLI stdin), "no-approver" means no approver
// is configured. Callers that must react differently to an owner
// decline than to a prompt that never reached the owner use this
// typed signal, never the reason text.
func (g *Gate) CheckDetailed(ctx context.Context, tool, args string) (bool, string, string, context.Context) {
	if g == nil {
		return true, "", "", ctx
	}
	approved, reason, source, identity := g.check(ctx, tool, args)
	if source != "" {
		chatID, _, _ := ApprovalContextFrom(ctx)
		g.recordDecision(DecisionRecord{
			Tool: NormalizeToolName(tool), ChatID: chatID,
			Approved: approved, Source: source,
		})
	}
	if approved && identity != nil {
		return true, "", source, withEgressIdentity(ctx, *identity)
	}
	return approved, reason, source, ctx
}

// check is Check's decision body. The third result names how the
// decision was reached (DecisionRecord.Source); "" means no
// approval decision happened (safe tool). The fourth is the bound
// egress identity, non-nil only for an approved detected form.
func (g *Gate) check(ctx context.Context, tool, args string) (bool, string, string, *EgressIdentity) {
	tool = NormalizeToolName(tool)
	// Tool-less turn (M-J3 fix1 P1): deny EVERY tool first, before
	// rules/safe class — the prompt carries untrusted content and
	// no tool call in it can be the owner's instruction.
	if ToolLessFrom(ctx) {
		return false, fmt.Sprintf("denied: tool-less watcher turn — tool %q cannot run; this turn may only reply with text from the provided results", tool), "tool-less", nil
	}
	// The denylist is checked FIRST — before any persisted rule,
	// so an "always allow" rule for shell_exec can never rescue a
	// denylisted command. In default mode that is every denylist
	// hit; in full mode (P0-5) only catastrophic exceptions are
	// refused here and lifted hits fall through to the fresh-
	// approval prompt (callNeedsFreshApproval). The tool layer
	// enforces the same denylist underneath, so this is the first
	// of two independent checks. The name is folded above
	// (F-A22-6): the comparison below is on the normalised name,
	// so SHELL_EXEC is denylisted exactly like shell_exec.
	if tool == "shell_exec" && isDenylistedCommandMode(args, g.accessMode) {
		return false, "denied: command is blocked by the shell denylist and cannot be approved", "denylist", nil
	}
	// code_exec (P2-8d) gets the same absolute treatment: a
	// snippet the denylist blocks is refused here, never
	// offered as an approval question, and an "always allow"
	// rule for code_exec can never rescue it. The tool layer
	// re-checks underneath.
	if tool == "code_exec" && isDenylistedCodeMode(args, g.accessMode) {
		return false, "denied: code is blocked by the shell denylist and cannot be approved", "denylist", nil
	}
	// Launch denylist parity (egress slice 5, D7d): the canonical
	// launch segment goes through the same denylist token-wise,
	// absolute pre-prompt — bash/ssh/nc/rm-rf/chmod-777 via launch
	// are refused exactly as via shell. The launch tool re-checks
	// at its exec seam (nil-gate parity).
	if tool == "launch" && launchDenylisted(args, g.accessMode) {
		return false, "denied: launch target is blocked by the shell denylist and cannot be approved", "denylist", nil
	}
	// D2 absolute-refusal set (egress slice 3): a metadata or
	// loopback destination in destination position is refused
	// before any rule, prompt, child policy or --yes path, typed
	// denied with a category-only reason (the destination literal
	// is never echoed). No approval can authorise it, exactly
	// like the denylist above.
	if cat, absolute := egressAbsoluteFor(tool, args); absolute {
		return false, fmt.Sprintf("denied: destination is in the absolute-refusal set (%s destination) and cannot be approved", cat), "egress-absolute", nil
	}
	// Fail-closed for unclassified names (F-A21-1): a tool the
	// gate cannot classify — in none of the maps and not an MCP
	// tool — is denied outright, BEFORE any persisted rule is
	// consulted, and is never prompted for. The user cannot
	// meaningfully approve a tool the system cannot even classify,
	// and a stale "always allow" rule for such a name must never
	// rescue it. Register rejects these names too, so reaching
	// the gate means Register was bypassed or the model
	// hallucinated the name; the denial tells the model the tool
	// does not exist in a classified form.
	if _, ok := ClassifyKnown(tool); !ok {
		return false, fmt.Sprintf("denied: tool %q is not in the permission-gate classification; add it to the classification maps in internal/permissions/gate.go before it can run", tool), "unclassified", nil
	}
	// S6a child policy: a child gate's role allowlist ∩ (ClassSafe +
	// in-scope file_write/file_edit + scope-bounded shell_exec). It sits
	// after the absolute denylist and before any rule or prompt — a
	// child never prompts and never honours an allow rule.
	if p := g.childPolicyFor(); p != nil {
		return g.childDecide(p, tool, args)
	}
	// The chat comes from the turn's context (set by the daemon's
	// turn handler from the Telegram update). The rule lookup is
	// per-chat: another chat's "always allow" must never approve
	// a call here (F-A16-3). A turn with no chat in its context
	// (a local CLI run: chat 0, and its gate carries no rules
	// anyway) falls back to the global rules only.
	//
	// Unattended turns (F-C3): a scheduled turn runs with nobody
	// present, so a persisted "always allow" rule must never
	// auto-allow a gated tool in it — the rule is ignored below
	// and the call is denied promptly instead (step 5). A
	// persisted DENY rule still denies, promptly, as before:
	// ignoring it too would only ever prompt, and an unattended
	// turn never prompts.
	unattended := UnattendedFrom(ctx)
	chatID, senderID, _ := ApprovalContextFrom(ctx)
	if g.rules != nil {
		if action, ok := g.rules.LookupForChat(chatID, tool); ok {
			if action == ActionAllow {
				if !unattended && !g.callNeedsFreshApproval(tool, args) {
					return true, "", "rule", nil
				}
				// Session-sensitive calls (browser session,
				// shared-origin location) fall through to the
				// prompt even with an allow rule (see
				// browserSessionAction); unattended turns are
				// denied promptly below as before.
				// Unattended: fall through — the
				// allow rule is ignored and the
				// call is denied promptly below.
			} else {
				return false, fmt.Sprintf("denied by permission rule for tool %q", tool), "rule", nil
			}
		}
	}
	// r561: full access does not block ordinary browser work.
	// The owner already chose full access; a fresh prompt (or a
	// 90s timeout, census560b) for navigate/snapshot/scroll/
	// extract/auto on every call made real tasks stall. Mutating
	// session actions still prompt (ordinaryBrowser561). This
	// sits after the rules lookup so a deny rule still denies,
	// and never applies to unattended turns (denied promptly
	// below). Tool-less, child-policy, denylist, egress-absolute
	// and unclassified legs above are untouched.
	if !unattended && g.accessMode.Full() && ordinaryBrowser561(tool, args) {
		return true, "", "full-access-browser", nil
	}
	// r647: a live task-scoped grant (owner already approved a
	// mutating call on this origin in THIS task, full access;
	// perm861 binds the key to the task identity) covers repeat
	// click/type/chained-navigate on that origin, so a
	// multi-step task is one card per origin, not per step.
	// After the rules lookup (deny still denies) and never in
	// unattended turns; see gate_browsergrant647.go.
	taskID, _ := taskid.FromContext(ctx)
	if !unattended && g.accessMode.Full() {
		if origin, mutating := browserMutatingOrigin647(tool, args); mutating &&
			g.browserGrant647Covers(chatID, taskID, origin) {
			return true, "", "browser-grant647", nil
		}
	}
	if g.classify(tool) == ClassSafe {
		return true, "", "", nil
	}
	if unattended {
		// Prompt-or-deny only, never auto-allow, never wait:
		// nobody is present to answer, so do not send a
		// prompt card and do not burn the 90s approval
		// window on a call nobody will approve. The denial
		// is recorded as a denial (not success) by the
		// caller, and a scheduled turn whose every tool call
		// is denied this way counts toward the job's
		// failure/backoff accounting (F-C8).
		return false, fmt.Sprintf("denied: unattended scheduled turn — tool %q needs approval, but no one is present to approve it and persisted \"always allow\" rules never apply to scheduled turns", tool), "unattended", nil
	}
	if g.prompter == nil {
		return false, fmt.Sprintf("denied: tool %q needs approval but no approver is configured", tool), "no-approver", nil
	}
	// D6 identity resolution: a detected egress form resolves
	// its identity before the card is built, so the approver
	// sees the destination first and approval binds exactly
	// that identity into approvedCtx. An unresolvable identity
	// denies with no card — it cannot be meaningfully approved.
	var identity *EgressIdentity
	if forms, detected := egressFormsFor(tool, args); detected {
		id, err := g.resolveIdentity(tool, args, forms)
		if err != nil {
			var refusal *IdentityRefusal
			if errors.As(err, &refusal) {
				return false, "denied: " + refusal.Msg, refusal.Source, nil
			}
			return false, fmt.Sprintf("denied: could not resolve egress identity for tool %q: %v", tool, err), "identity-unresolved", nil
		}
		identity = &id
	}
	req := ApprovalRequest{
		ID:        newRequestID(),
		ChatID:    chatID,
		SenderID:  senderID,
		Tool:      tool,
		Arguments: args,
		Identity:  identity,
	}
	// finish applies a delivered outcome and binds the identity
	// on approval (prompt, timer-race and cancel-race paths all
	// funnel here, so a tap that wins the settle race binds the
	// same identity the card showed).
	finish := func(res pendingResult) (bool, string, string, *EgressIdentity) {
		approved, reason, source := g.applyResult(tool, args, req.ChatID, res)
		// r647: an explicit owner answer on a mutating browser
		// call installs (approve) or revokes (decline) the
		// same-origin grant the card announced. Full access
		// only; chatless turns never grant (F-25).
		if g.accessMode.Full() {
			if origin, mutating := browserMutatingOrigin647(tool, args); mutating {
				g.browserGrant647Record(req.ChatID, taskID, origin, approved)
			}
		}
		if approved {
			return true, "", source, identity
		}
		return approved, reason, source, nil
	}
	// S6a: a subagent_spawn that names a role carries the resolved
	// role card (tools, scopes, budget, model, shell/sandbox flags).
	if NormalizeToolName(tool) == "subagent_spawn" {
		if card, _ := g.spawnCard(args); card != "" {
			req.Card = card
		}
	}
	g.mu.Lock()
	if g.pending == nil {
		g.pending = map[string]*pendingRequest{}
	}
	timeout := g.timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	pr := &pendingRequest{req: req, ch: make(chan pendingResult, 1), expiresAt: time.Now().Add(timeout)}
	g.pending[req.ID] = pr
	store := g.cardStore
	g.mu.Unlock()
	if store != nil {
		// Persist the card (redacted summary only, never the raw
		// arguments) so it survives a restart (M-F9). A store
		// failure is logged, not fatal: persistence is an
		// availability feature, the gate itself still holds.
		summary := persistedSummary(tool, args, req.Identity)
		if req.Card != "" {
			summary = req.Card
		}
		card := PendingCard{Kind: "approval", ID: req.ID, ChatID: req.ChatID, SenderID: req.SenderID,
			Tool: tool, Summary: summary, CreatedAt: time.Now(), ExpiresAt: pr.expiresAt}
		if err := store.Put(card); err != nil {
			g.logf("approval request %s: persist pending card failed: %v", req.ID, err)
		}
	}

	if err := g.prompter(ctx, req); err != nil {
		g.removePending(req.ID)
		// Log the failure (F-A5-P2-22): a failed card send is
		// otherwise silent and indistinguishable from "the user
		// never answered". The request ID names the prompt that
		// never reached the user.
		g.logf("approval request %s: prompter failed for tool %q (chat %d): %v", req.ID, tool, req.ChatID, err)
		return false, fmt.Sprintf("denied: could not ask for approval: %v", err), "prompt-failed", nil
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	g.mu.Lock()
	pr.timer = timer
	g.mu.Unlock()
	select {
	case res := <-pr.ch:
		return finish(res)
	case <-timer.C:
		// Timer vs Resolve, decided by construction
		// (F-A6-P2-8): settle claims the request under the
		// gate mutex, so exactly one of this branch and
		// Resolve wins. If this branch wins, Resolve already
		// returned (or will return) false and the expiry hook
		// fires exactly once. If Resolve won, its outcome is
		// recorded and honoured here instead of expiring the
		// request. (A loss with no recorded outcome means
		// the cancellation branch won instead — the turn is
		// over either way, so the denial below is correct.)
		if g.settle(pr, nil) {
			g.forgetCard(req.ID)
			if hook := g.onExpireHook(); hook != nil {
				hook(req)
			}
			return false, "denied: approval timed out (no answer within the approval window)", "timeout", nil
		}
		if res, ok := g.resolvedOutcome(pr); ok {
			return finish(res)
		}
		return false, "denied: approval timed out (no answer within the approval window)", "timeout", nil
	case <-ctx.Done():
		// Same single-winner settlement as the timer branch:
		// a tap landing as the turn is cancelled wins over
		// the cancellation when Resolve already settled it.
		if g.settle(pr, nil) {
			g.forgetCard(req.ID)
			if hook := g.onExpireHook(); hook != nil {
				hook(req)
			}
			return false, "denied: approval cancelled (the turn ended before an answer arrived)", "cancelled", nil
		}
		if res, ok := g.resolvedOutcome(pr); ok {
			return finish(res)
		}
		return false, "denied: approval cancelled (the turn ended before an answer arrived)", "cancelled", nil
	}
}

// resolvedOutcome returns the outcome Resolve recorded on pr, if
// any. Resolve sets it under the gate mutex before delivering to
// the channel, so this read is ordered against it: a non-nil
// result means the user answered before the timer/cancel branch
// ran, even if the select picked the timer case first.
func (g *Gate) resolvedOutcome(pr *pendingRequest) (pendingResult, bool) {
	if g == nil || pr == nil {
		return pendingResult{}, false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if pr.resolved == nil {
		return pendingResult{}, false
	}
	return *pr.resolved, true
}

// applyResult applies a delivered approval outcome: it persists an
// "always allow" / "never allow" rule when one was requested (a
// denylisted command can never be persisted as allowed — see the
// re-check below) and reports whether the call may run. The rule
// is persisted for chatID only (F-A16-3): an "always allow" tapped
// in one chat must never approve the tool in another chat. A
// chatID of 0 (no chat in the turn's context) persists NOTHING
// (F-25): the answer approves this call only — minting a fresh
// legacy global rule from a chatless turn would apply it to every
// chat, the exact scope leak per-chat rules exist to prevent.
func (g *Gate) applyResult(tool, args string, chatID int64, res pendingResult) (bool, string, string) {
	// Fold first (F-A22-6): applyResult is also reached with the
	// tool name as Check received it, so the denylist re-check
	// below must compare on the normalised name — a SHELL_EXEC
	// approval must never persist an allow rule for a denylisted
	// command. Persisted rules are keyed by the folded name too.
	tool = NormalizeToolName(tool)
	if res.persist != nil && g.rules != nil {
		// Persisting "always allow" for a denylisted
		// command must be impossible: the check above
		// already refused the call, so this line is only
		// reachable for non-denylisted calls — but
		// re-check here anyway, so a future refactor
		// that reorders Check cannot create an approval
		// bypass through a persisted rule.
		if *res.persist == ActionAllow && ((tool == "shell_exec" && isDenylistedCommandMode(args, g.accessMode)) || (tool == "code_exec" && isDenylistedCodeMode(args, g.accessMode)) || (tool == "launch" && launchDenylisted(args, g.accessMode))) {
			return false, "denied: command is blocked by the shell denylist and cannot be approved", "denylist"
		}
		// An "always allow" tapped on a session-sensitive call
		// (browser session, shared-origin location) approves
		// this call only: persisting it would extend standing
		// approval to the logged-in browser / the owner's
		// coordinates (and mislead — such calls ignore allow
		// rules anyway).
		if *res.persist == ActionAllow && g.callNeedsFreshApproval(tool, args) {
			res.persist = nil
		} else if chatID == 0 {
			// F-25: a chatless turn's Always/Never is
			// approve-once — never a new global rule.
			// Clearing persist also keeps the recorded
			// source honest (prompt, not prompt-always).
			res.persist = nil
		} else {
			_ = g.rules.SetForChat(chatID, tool, *res.persist)
		}
	}
	source := "prompt"
	if res.persist != nil {
		if *res.persist == ActionAllow {
			source = "prompt-always"
		} else {
			source = "prompt-never"
		}
	}
	if res.approved {
		return true, "", source
	}
	return false, fmt.Sprintf("denied: the user declined the %s tool call %q", g.classify(tool), tool), source
}

// Pending returns the pending request with id, for the callback
// handler to validate the approver (requester-or-owner) before
// resolving. ok is false when no such request is waiting (unknown
// or already answered/expired).
func (g *Gate) Pending(id string) (ApprovalRequest, bool) {
	if g == nil {
		return ApprovalRequest{}, false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	pr, ok := g.pending[id]
	if !ok {
		return ApprovalRequest{}, false
	}
	return pr.req, true
}

// PendingCount reports how many approvals are currently waiting.
func (g *Gate) PendingCount() int {
	if g == nil {
		return 0
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.pending)
}

// settle is the single state transition for a pending request
// (F-A6-P2-8): Resolve, the timer branch and the cancellation
// branch all settle through here, under the gate mutex, so
// exactly one of them wins. It reports whether this call won:
// the winner owns the outcome (a recorded res, or the expiry
// for a nil res), and every loser must observe the winner's
// outcome instead of acting. Settling removes the request from
// pending, stops its timer (so a timer stopped in time never
// fires after an answer), and — for a Resolve — records the
// outcome before the caller delivers it on the channel.
func (g *Gate) settle(pr *pendingRequest, res *pendingResult) bool {
	if g == nil || pr == nil {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.settleLocked(pr, res)
}

// settleLocked is settle with the gate mutex already held.
func (g *Gate) settleLocked(pr *pendingRequest, res *pendingResult) bool {
	if pr.settled {
		return false
	}
	pr.settled = true
	if res != nil {
		pr.resolved = res
	}
	if pr.timer != nil {
		pr.timer.Stop()
	}
	delete(g.pending, pr.req.ID)
	return true
}

// Resolve answers the pending request with id. approved is the
// user's answer; persist, when non-nil, is a standing rule to store
// ("always allow" / "never allow"). It reports whether a request
// was waiting: false means the id is unknown, already answered, or
// expired, and the caller should tell the user the request is gone
// instead of acting on the tap. Resolve never blocks: if Check
// already left (timeout/cancel), the answer is dropped. Exactly
// one of Resolve and the timer/cancel branch wins the settle
// (F-A6-P2-8): a Resolve that returns true is guaranteed to be
// honoured by Check, and one that returns false lost to an expiry
// Check already reported (or is reporting) as a denial.
func (g *Gate) Resolve(id string, approved bool, persist *Action) bool {
	if g == nil {
		return false
	}
	// The lookup and the settle happen under one lock hold:
	// a prompter-failure removal landing between them must not
	// let Resolve report success for a request Check already
	// abandoned.
	g.mu.Lock()
	pr, ok := g.pending[id]
	if !ok {
		g.mu.Unlock()
		return false
	}
	if pr.req.Restored && !pr.expiresAt.IsZero() && time.Now().After(pr.expiresAt) {
		// Restored cards only: for a live card the Check timer is
		// the expiry authority (it owns the onExpire hook), and a
		// Resolve racing it must keep the single-winner settle.
		// Expired card (M-F9): refuse the tap, settle so the
		// waiting Check (if any) denies, and drop the record.
		won := g.settleLocked(pr, nil)
		req := pr.req
		g.mu.Unlock()
		if won {
			g.forgetCard(id)
			// M-G5 fix round 1 (P2-2): a tap arriving after
			// the restored card expired is a denied
			// decision; record it (the settle win keeps it
			// exactly-once vs the expiry timer).
			g.recordDecision(DecisionRecord{
				Tool: NormalizeToolName(req.Tool), ChatID: req.ChatID,
				Approved: false, Source: "restored-expired",
			})
		}
		return false
	}
	// Record the outcome under the mutex BEFORE delivering it:
	// a timer/cancel branch racing this Resolve re-checks the
	// recorded outcome (see resolvedOutcome) and honours the
	// user's answer instead of expiring the request (F-A5-P2-20).
	// settleLocked makes the win atomic: if the timer branch
	// already settled the request, this Resolve loses and
	// returns false instead of recording an approval Check
	// will deny.
	res := pendingResult{approved: approved, persist: persist}
	won := g.settleLocked(pr, &res)
	restored := pr.req.Restored
	req := pr.req
	g.mu.Unlock()
	if !won {
		return false
	}
	g.forgetCard(id)
	if store := g.PendingCardStore(); store != nil {
		store.Audit("pending_card_resolve", "approval "+id+" tool "+req.Tool)
	}
	// A restored browser card has no Arguments (never persisted),
	// so session vs extract is unprovable here: its "always
	// allow" must never persist, or a session snapshot/click
	// card would grant standing extract approval. A restored
	// extract card loses always-allow too (re-tap live); a
	// "never" tap still persists (fail-closed direction).
	restoredBrowserAllow := restored && persist != nil &&
		*persist == ActionAllow && NormalizeToolName(req.Tool) == "browser"
	if restored {
		// M-G5: a restored card's decision bypasses Check (the
		// waiting turn died with the old process), so record it
		// here — live cards are recorded by the Check wrapper
		// and must not be recorded twice.
		source := "restored"
		if persist != nil && !restoredBrowserAllow && req.ChatID != 0 {
			if *persist == ActionAllow {
				source = "restored-always"
			} else {
				source = "restored-never"
			}
		}
		g.recordDecision(DecisionRecord{
			Tool: NormalizeToolName(req.Tool), ChatID: req.ChatID,
			Approved: approved, Source: source,
		})
	}
	if restored && persist != nil && !restoredBrowserAllow && g.rules != nil && req.ChatID != 0 {
		// No Check is waiting to applyResult a restored card, so
		// an Always/Never tap persists its rule here. The rule is
		// per-tool/per-chat only; the denylist still guards every
		// future call in Check, so this cannot approve a
		// denylisted command. A chatID-0 card persists nothing
		// (F-25: never mint a new global rule).
		_ = g.rules.SetForChat(req.ChatID, req.Tool, *persist)
	}
	select {
	case pr.ch <- res:
	default:
	}
	return true
}

// removePending drops a pending request without answering it (the
// prompter failed, or Check left via timeout/cancel).
func (g *Gate) removePending(id string) {
	if g == nil {
		return
	}
	g.mu.Lock()
	delete(g.pending, id)
	g.mu.Unlock()
	g.forgetCard(id)
}

// isDenylistedCommand reports whether args (a JSON-object arguments
// string for shell_exec) carries a command the security denylist
// blocks. Unparseable arguments are not denylisted here: the agent
// rejects malformed arguments before the gate runs, and the tool
// layer enforces the denylist again on the real command, so a
// malformed call can never slip through by this path.
func isDenylistedCommandMode(args string, mode accessmode.Mode) bool {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal([]byte(args), &raw); err != nil {
		return false
	}
	var cmd string
	if v, ok := raw["command"]; ok {
		if err := json.Unmarshal(v, &cmd); err != nil {
			return false
		}
	}
	if strings.TrimSpace(cmd) == "" {
		return false
	}
	return security.IsBlockedCommandMode(cmd, mode)
}

// isDenylistedCode is isDenylistedCommand for code_exec: it
// reports whether args carries a code snippet the security
// denylist blocks. Same contract: unparseable arguments are
// not denylisted here; the tool layer enforces the denylist
// again on the real snippet.
func isDenylistedCodeMode(args string, mode accessmode.Mode) bool {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal([]byte(args), &raw); err != nil {
		return false
	}
	var code string
	if v, ok := raw["code"]; ok {
		if err := json.Unmarshal(v, &code); err != nil {
			return false
		}
	}
	if strings.TrimSpace(code) == "" {
		return false
	}
	return security.IsBlockedCommandMode(code, mode)
}
