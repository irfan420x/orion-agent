// Tool deferral: the agent sends only the core tools on every
// provider call; deferred tools are hidden until the model finds
// them with tool_search, which reveals them for the rest of the
// session (P2-6). A deferred tool the model cannot reach would
// be a regression — these tests pin the reachability.
package core

import (
	"context"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/skills"
	"github.com/irfan/orion/internal/tools"
)

func deferralTestAgent(t *testing.T) *Agent {
	t.Helper()
	reg, err := tools.DefaultRegistry()
	if err != nil {
		t.Fatalf("DefaultRegistry: %v", err)
	}
	skillTool, err := tools.NewSkillTool(skills.NewRegistry())
	if err != nil {
		t.Fatalf("NewSkillTool: %v", err)
	}
	if err := reg.Register(skillTool); err != nil {
		t.Fatalf("Register skill: %v", err)
	}
	searchTool, err := tools.NewToolSearchTool(reg)
	if err != nil {
		t.Fatalf("NewToolSearchTool: %v", err)
	}
	if err := reg.Register(searchTool); err != nil {
		t.Fatalf("Register tool_search: %v", err)
	}
	return newTestAgent(t, testConfig(5), &fakeProvider{}, reg, newFakeStore())
}

func defNameSet(defs []model.ToolDefinition) map[string]bool {
	out := map[string]bool{}
	for _, d := range defs {
		out[d.Name] = true
	}
	return out
}

func TestToolDefinitionsDefersByDefault(t *testing.T) {
	a := deferralTestAgent(t)
	got := defNameSet(a.toolDefinitions())
	// Core tools are offered on every call.
	for _, name := range []string{"web_search", "web_fetch", "file_read", "shell_exec", "skill", "tool_search", "calculator", "grep"} {
		if !got[name] {
			t.Fatalf("toolDefinitions() missing core tool %q", name)
		}
	}
	// Deferred tools are hidden until revealed.
	for _, name := range []string{"ask_user_question", "glob", "process_list", "input", "ground", "screenshot", "cron_schedule", "cron_list", "task_create", "todo_write", "enter_plan_mode"} {
		if got[name] {
			t.Fatalf("toolDefinitions() must not offer deferred tool %q before it is revealed", name)
		}
	}
	if len(got) != 12 {
		t.Fatalf("toolDefinitions() = %d tools, want 12 (core set)", len(got))
	}
}

func TestToolSearchRevealsDeferredTool(t *testing.T) {
	a := deferralTestAgent(t)
	ctx := context.Background()
	// The model searches for a deferred tool by keyword.
	res, denied := a.executeToolResult(ctx, model.ToolCall{Name: "tool_search", Arguments: `{"query":"cron_list"}`})
	if denied {
		t.Fatal("tool_search must not be gate-denied")
	}
	if !strings.HasPrefix(res.Text, "REVEALED: cron_list") {
		t.Fatalf("tool_search result must start with 'REVEALED: cron_list', got:\n%s", res.Text)
	}
	// The very next provider call offers the revealed tool.
	if got := defNameSet(a.toolDefinitions()); !got["cron_list"] {
		t.Fatal("toolDefinitions() must offer cron_list after tool_search revealed it")
	}
	// The reveal is per-session: only a session boundary
	// (ResetRevealedTools, /new) hides it again.
	a.ResetRevealedTools()
	if got := defNameSet(a.toolDefinitions()); got["cron_list"] {
		t.Fatal("toolDefinitions() must hide cron_list again after the session resets")
	}
}

func TestRevealedToolExecutes(t *testing.T) {
	a := deferralTestAgent(t)
	ctx := context.Background()
	a.executeToolResult(ctx, model.ToolCall{Name: "tool_search", Arguments: `{"query":"cron_list"}`})
	// A revealed deferred tool runs through the registry like any
	// other tool (cron_list is read-only: safe to execute here).
	res, denied := a.executeToolResult(ctx, model.ToolCall{Name: "cron_list", Arguments: `{}`})
	if denied {
		t.Fatal("cron_list must not be gate-denied")
	}
	if strings.Contains(res.Text, "unknown tool") {
		t.Fatalf("revealed cron_list must execute, got:\n%s", res.Text)
	}
}

func TestToolSearchRespectsSkillRestriction(t *testing.T) {
	a := deferralTestAgent(t)
	ctx := context.Background()
	// A skill that allows only web_search is active: tool_search
	// may not reveal a tool the skill forbids.
	a.setActiveSkill(skills.Skill{Name: "web-only", Tools: []string{"web_search"}})
	res, _ := a.executeToolResult(ctx, model.ToolCall{Name: "tool_search", Arguments: `{"query":"cron_list"}`})
	if got := defNameSet(a.toolDefinitions()); got["cron_list"] {
		t.Fatalf("toolDefinitions() must not offer cron_list under a skill that forbids it (result:\n%s)", res.Text)
	}
}

// --- M-C6 (P2-6): reveals persist for the session -------------------

func deferralTestAgentWithProvider(t *testing.T, p model.Provider) *Agent {
	t.Helper()
	reg, err := tools.DefaultRegistry()
	if err != nil {
		t.Fatalf("DefaultRegistry: %v", err)
	}
	skillTool, err := tools.NewSkillTool(skills.NewRegistry())
	if err != nil {
		t.Fatalf("NewSkillTool: %v", err)
	}
	if err := reg.Register(skillTool); err != nil {
		t.Fatalf("Register skill: %v", err)
	}
	searchTool, err := tools.NewToolSearchTool(reg)
	if err != nil {
		t.Fatalf("NewToolSearchTool: %v", err)
	}
	if err := reg.Register(searchTool); err != nil {
		t.Fatalf("Register tool_search: %v", err)
	}
	return newTestAgent(t, testConfig(5), p, reg, newFakeStore())
}

// A tool revealed in turn 1 is offered (and callable) in turn 2
// without a second tool_search: the reveal lives for the session
// (the Agent's lifetime), not for one turn.
func TestRevealPersistsAcrossTurns(t *testing.T) {
	var offered []map[string]bool
	prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		offered = append(offered, defNameSet(req.Tools))
		switch call {
		case 1: // turn 1, step 1: search for the deferred tool
			return toolCallResponse("c1", "tool_search", `{"query":"cron_list"}`), nil
		case 2: // turn 1, step 2: call it, then finish next step
			return toolCallResponse("c2", "cron_list", `{}`), nil
		case 3:
			return textResponse("turn one done"), nil
		case 4: // turn 2, step 1: call it directly — no search
			return toolCallResponse("c4", "cron_list", `{}`), nil
		default:
			return textResponse("turn two done"), nil
		}
	}}
	a := deferralTestAgentWithProvider(t, prov)
	ctx := context.Background()
	if _, err := a.Run(ctx, "list my cron jobs"); err != nil {
		t.Fatalf("turn 1: %v", err)
	}
	if _, err := a.Run(ctx, "list them again"); err != nil {
		t.Fatalf("turn 2: %v", err)
	}
	if len(offered) != 5 {
		t.Fatalf("provider calls = %d, want 5 (3 + 2)", len(offered))
	}
	if offered[0]["cron_list"] {
		t.Fatal("turn 1 step 1 must not offer cron_list before the search")
	}
	if !offered[1]["cron_list"] {
		t.Fatal("turn 1 step 2 must offer cron_list after the reveal")
	}
	// The P2-6 exit: turn 2's FIRST call already offers it.
	if !offered[3]["cron_list"] {
		t.Fatal("turn 2 step 1 must offer cron_list without a second tool_search (reveal must persist for the session)")
	}
}

// Reveal state is per-Agent: a second agent (another chat, a
// subagent child, a fresh session) starts clean and never sees the
// first agent's reveals.
func TestRevealDoesNotLeakAcrossAgents(t *testing.T) {
	a := deferralTestAgent(t)
	b := deferralTestAgent(t)
	ctx := context.Background()
	a.executeToolResult(ctx, model.ToolCall{Name: "tool_search", Arguments: `{"query":"cron_list"}`})
	if got := defNameSet(a.toolDefinitions()); !got["cron_list"] {
		t.Fatal("agent A must offer cron_list after its search")
	}
	if got := defNameSet(b.toolDefinitions()); got["cron_list"] {
		t.Fatal("agent B must not inherit agent A's reveal (cross-chat leak)")
	}
	if names := b.RevealedTools(); len(names) != 0 {
		t.Fatalf("fresh agent RevealedTools = %v, want empty", names)
	}
}

// ResetRevealedTools is the new-session boundary (/new, resume to a
// different session): after it, only core + catalog are offered.
func TestResetRevealedToolsStartsCleanSession(t *testing.T) {
	a := deferralTestAgent(t)
	ctx := context.Background()
	a.executeToolResult(ctx, model.ToolCall{Name: "tool_search", Arguments: `{"query":"cron_list"}`})
	// One search reveals up to 5 matches; cron_list must be among
	// them (exact-name match ranks first).
	names := a.RevealedTools()
	if len(names) == 0 || names[0] != "cron_list" {
		t.Fatalf("RevealedTools = %v, want cron_list first", names)
	}
	a.ResetRevealedTools()
	if names := a.RevealedTools(); len(names) != 0 {
		t.Fatalf("after reset RevealedTools = %v, want empty", names)
	}
	if got := defNameSet(a.toolDefinitions()); got["cron_list"] || len(got) != 12 {
		t.Fatalf("after reset toolDefinitions = %d tools (cron_list=%v), want the 12 core only", len(got), got["cron_list"])
	}
}

// Accumulation is bounded: at most maxRevealedTools (10) deferred
// definitions ride along; revealing beyond the cap evicts the
// least-recently-revealed tool, and re-revealing a tool refreshes
// its recency. An evicted tool is re-searchable, never lost.
func TestRevealCapEvictsLeastRecentlyRevealed(t *testing.T) {
	a := deferralTestAgent(t)
	names := []string{"t00", "t01", "t02", "t03", "t04", "t05", "t06", "t07", "t08", "t09"}
	a.revealTools(names)
	if got := a.RevealedTools(); len(got) != 10 {
		t.Fatalf("RevealedTools = %v, want 10 at cap", got)
	}
	// Refresh the oldest, then reveal one more: t01 (now the
	// least-recently-revealed) is evicted, t00 survives.
	a.revealTools([]string{"t00"})
	a.revealTools([]string{"t10"})
	got := map[string]bool{}
	for _, n := range a.RevealedTools() {
		got[n] = true
	}
	if len(got) != 10 {
		t.Fatalf("RevealedTools size = %d, want cap 10 (%v)", len(got), a.RevealedTools())
	}
	if got["t01"] {
		t.Fatal("t01 (least-recently-revealed) must be evicted at the cap")
	}
	if !got["t00"] || !got["t10"] {
		t.Fatalf("refreshed t00 and new t10 must survive, got %v", a.RevealedTools())
	}
	// A single search reveals at most 5 (maxToolSearchResults), so
	// one search can never evict its own matches: cap > 5.
	if maxRevealedTools <= 5 {
		t.Fatalf("maxRevealedTools = %d, must exceed one search's 5 reveals", maxRevealedTools)
	}
}

// RestoreRevealedTools carries reveals across an agent rebuild
// (provider switch within the same session/chat), preserving
// reveal order so eviction recency survives the rebuild.
func TestRestoreRevealedToolsCarriesAcrossRebuild(t *testing.T) {
	a := deferralTestAgent(t)
	a.revealTools([]string{"cron_list", "todo_write"})
	b := deferralTestAgent(t)
	b.RestoreRevealedTools(a.RevealedTools())
	if got := defNameSet(b.toolDefinitions()); !got["cron_list"] || !got["todo_write"] {
		t.Fatalf("rebuilt agent must offer carried reveals, got %v", b.RevealedTools())
	}
}

func TestToolSearchReRevealIsShort(t *testing.T) {
	a := deferralTestAgent(t)
	ctx := context.Background()
	a.executeToolResult(ctx, model.ToolCall{Name: "tool_search", Arguments: "{\"query\":\"cron_list\"}"})
	res, _ := a.executeToolResult(ctx, model.ToolCall{Name: "tool_search", Arguments: "{\"query\":\"cron_list\"}"})
	if !strings.Contains(res.Text, "Already revealed") {
		t.Fatalf("re-reveal must be short, got:\n%s", res.Text)
	}
	if len(res.Text) > 300 {
		t.Fatalf("re-reveal result too long: %d bytes", len(res.Text))
	}
}
