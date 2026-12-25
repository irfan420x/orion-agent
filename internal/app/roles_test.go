package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/config"
	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/roles"
	"github.com/irfan/orion/internal/subagent"
)

// roleTestConfig returns a config whose data dir is a fresh temp dir.
func roleTestConfig(t *testing.T) *config.Config {
	t.Helper()
	cfg := testSubagentConfig(10)
	cfg.DataDir = t.TempDir()
	return cfg
}

func roleReqHasSystemMarker(req model.ChatRequest, marker string) bool {
	for _, m := range req.Messages {
		if m.Role == "system" && strings.Contains(m.Content, marker) {
			return true
		}
	}
	return false
}

// TestRoleExecutorScopesToolsPrompt: a role spawn's child sees ONLY
// the role's tool allowlist (+ planning tools), carries the role
// prompt section, and gets max_steps from the role.
func TestRoleExecutorScopesToolsPrompt(t *testing.T) {
	cfg := roleTestConfig(t)
	var reqs []model.ChatRequest
	prov := &scriptedProvider{name: "child", chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		cp := req
		reqs = append(reqs, cp)
		if call == 1 {
			return &model.ChatResponse{
				Message:      model.Message{Role: "assistant", ToolCalls: []model.ToolCall{{ID: "c1", Name: "calculator", Arguments: `{"expression":"1+1"}`}}},
				FinishReason: "tool_calls",
			}, nil
		}
		return &model.ChatResponse{Message: model.Message{Role: "assistant", Content: "role-done"}, FinishReason: "stop"}, nil
	}}
	a := &App{Config: cfg, Provider: prov}
	role := &subagent.RoleSpec{Role: "research", Prompt: "ROLE-PROMPT-MARKER", Tools: []string{"file_read", "calculator"}, WriteScopes: []string{t.TempDir()}, BudgetTokens: 100000, MaxSteps: 2}
	out, _, err := a.newRoleExecutor()(context.Background(), "do research", role)
	if err != nil {
		t.Fatalf("role executor: %v", err)
	}
	if out != "role-done" {
		t.Fatalf("out = %q, want role-done", out)
	}
	if len(reqs) != 2 {
		t.Fatalf("provider calls = %d, want 2 (role max_steps=2 propagated)", len(reqs))
	}
	names := toolNamesInRequest(reqs[0])
	if !names["file_read"] || !names["calculator"] {
		t.Errorf("role tools missing from child request: %v", names)
	}
	for _, banned := range []string{"shell_exec", "file_write", "file_edit", "web_fetch", "web_search", "subagent_spawn", "browser", "code_exec"} {
		if names[banned] {
			t.Errorf("child request exposes %q, which the role allowlist does not name", banned)
		}
	}
	// planning tools are deferred tools in the child registry: the
	// child reaches them through tool_search (the reveal catalogue is
	// built from its registry, so it can only offer role tools).
	if !names["tool_search"] {
		t.Errorf("child request has no tool_search to reveal its deferred planning tools: %v", names)
	}
	if !roleReqHasSystemMarker(reqs[0], "ROLE-PROMPT-MARKER") {
		t.Errorf("role prompt section missing from the child system prompt")
	}
}

// TestRoleExecutorWritesNeedScope: a file_write inside the role's
// write scope runs; one outside is denied by the child gate (the file
// must not exist) with the denial fed back to the model.
func TestRoleExecutorWritesNeedScope(t *testing.T) {
	cfg := roleTestConfig(t)
	scope := t.TempDir()
	outside := filepath.Join(t.TempDir(), "outside.txt")
	inside := filepath.Join(scope, "inside.txt")
	calls := []model.ToolCall{
		{ID: "c1", Name: "file_write", Arguments: `{"path":"` + outside + `","content":"nope"}`},
		{ID: "c2", Name: "file_write", Arguments: `{"path":"` + inside + `","content":"ok"}`},
	}
	var reqs []model.ChatRequest
	prov := &scriptedProvider{name: "child", chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		cp := req
		reqs = append(reqs, cp)
		if call <= len(calls) {
			return &model.ChatResponse{Message: model.Message{Role: "assistant", ToolCalls: []model.ToolCall{calls[call-1]}}, FinishReason: "tool_calls"}, nil
		}
		return &model.ChatResponse{Message: model.Message{Role: "assistant", Content: "done"}, FinishReason: "stop"}, nil
	}}
	a := &App{Config: cfg, Provider: prov}
	role := &subagent.RoleSpec{Role: "coding", Prompt: "p", Tools: []string{"file_read", "file_write"}, WriteScopes: []string{scope}, BudgetTokens: 100000, MaxSteps: 10}
	// union1347: multi-word task — "write" alone is greet1341
	// direct-lane shape and directsec1342 denies the restricted
	// file_write batch whole (one request, then reqs[1] panicked
	// and aborted the app package); this test means the normal
	// tool lane and the child gate.
	if _, _, err := a.newRoleExecutor()(context.Background(), "write the files", role); err != nil {
		t.Fatalf("role executor: %v", err)
	}
	if _, err := os.Stat(outside); !os.IsNotExist(err) {
		t.Errorf("out-of-scope file %q exists: the child gate let the write through", outside)
	}
	if len(reqs) < 2 {
		t.Fatalf("provider requests = %d, want at least 2 (denial fed back on request 2)", len(reqs))
	}
	raw, _ := json.Marshal(reqs[1])
	if !strings.Contains(string(raw), "permission denied") {
		t.Errorf("out-of-scope write was not denied by the child gate (request 2):\n%s", raw)
	}
	if b, err := os.ReadFile(inside); err != nil || string(b) != "ok" {
		t.Errorf("in-scope write did not land: %v %q", err, string(b))
	}
}

// TestRoleShellNeedsSandboxInsideScope is the S6a condition-3 matrix:
// sandbox off → denied; sandbox root outside the scopes → denied;
// sandbox active with its writable work dir inside a scope → allowed.
func TestRoleShellNeedsSandboxInsideScope(t *testing.T) {
	cfg := roleTestConfig(t)
	scope := t.TempDir()
	a := &App{Config: cfg}
	// 1. sandbox off (default)
	if ok, reason := a.roleShellAllowed([]string{scope}); ok || !strings.Contains(reason, "sandbox") {
		t.Errorf("sandbox off: roleShellAllowed = %v %q, want denied with a sandbox reason", ok, reason)
	}
	// 2. sandbox active, its root outside the role's scopes (the
	// default <data_dir> root is always outside a non-data scope)
	cfg.Sandbox.Enabled = true
	cfg.Sandbox.Root = t.TempDir()
	if ok, _ := a.roleShellAllowed([]string{scope}); ok {
		t.Errorf("sandbox root outside scope: roleShellAllowed = true, want denied (no implicit narrowing)")
	}
	// 3. sandbox root inside the scope → allowed
	root := filepath.Join(scope, "sb")
	cfg.Sandbox.Root = root
	if ok, reason := a.roleShellAllowed([]string{scope}); !ok {
		t.Errorf("sandbox root inside scope: roleShellAllowed = false (%q), want allowed", reason)
	}
}

// TestRoleExecutorShellDeniedWhenSandboxOff: even a role naming
// shell_exec gets no shell when the sandbox is off — the call is
// denied by the child gate before the tool runs.
func TestRoleExecutorShellDeniedWhenSandboxOff(t *testing.T) {
	cfg := roleTestConfig(t)
	cfg.Sandbox.Enabled = false
	scope := t.TempDir()
	marker := filepath.Join(scope, "shell-marker")
	var reqs []model.ChatRequest
	prov := &scriptedProvider{name: "child", chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		cp := req
		reqs = append(reqs, cp)
		if call == 1 {
			return &model.ChatResponse{Message: model.Message{Role: "assistant", ToolCalls: []model.ToolCall{{ID: "c1", Name: "shell_exec", Arguments: `{"command":"touch ` + marker + `"}`}}}, FinishReason: "tool_calls"}, nil
		}
		return &model.ChatResponse{Message: model.Message{Role: "assistant", Content: "done"}, FinishReason: "stop"}, nil
	}}
	a := &App{Config: cfg, Provider: prov}
	role := &subagent.RoleSpec{Role: "engineer", Prompt: "p", Tools: []string{"shell_exec", "file_read"}, WriteScopes: []string{scope}, BudgetTokens: 100000, MaxSteps: 10}
	if _, _, err := a.newRoleExecutor()(context.Background(), "run shell", role); err != nil {
		t.Fatalf("role executor: %v", err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Errorf("shell marker exists: shell_exec RAN with the sandbox off")
	}
	if len(reqs) < 2 {
		t.Fatalf("provider requests = %d, want at least 2 (denial fed back on request 2)", len(reqs))
	}
	raw, _ := json.Marshal(reqs[1])
	if !strings.Contains(string(raw), "permission denied") {
		t.Errorf("shell_exec denial not fed back to the child model: %s", raw)
	}
}

// TestRoleExecutorBudgetExceededText: the child's token budget is
// enforced after each provider response, and the error text states
// budget_exhausted + the one-response overshoot rule.
func TestRoleExecutorBudgetExceededText(t *testing.T) {
	cfg := roleTestConfig(t)
	prov := &scriptedProvider{name: "child", chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		return &model.ChatResponse{
			Message:      model.Message{Role: "assistant", Content: "spending"},
			FinishReason: "stop",
			Usage:        model.Usage{PromptTokens: 150, CompletionTokens: 50, TotalTokens: 200},
		}, nil
	}}
	a := &App{Config: cfg, Provider: prov}
	role := &subagent.RoleSpec{Role: "research", Prompt: "p", Tools: []string{"file_read"}, WriteScopes: []string{t.TempDir()}, BudgetTokens: 50, MaxSteps: 5}
	_, _, err := a.newRoleExecutor()(context.Background(), "spend", role)
	if err == nil {
		t.Fatal("role executor error = nil, want a budget_exhausted error")
	}
	if !strings.Contains(err.Error(), "budget_exhausted") || !strings.Contains(err.Error(), "overshoot") {
		t.Errorf("budget error = %q, want it to name budget_exhausted and the one-response overshoot rule", err.Error())
	}
	if prov.calls != 1 {
		t.Errorf("provider calls = %d, want 1 (the budget stops the child after the crossing response)", prov.calls)
	}
}

// TestSpawnCardResolvedRole: the approval card shows the resolved
// role shape (tools, canonical scopes, budget, model, shell flag,
// sandbox network, planning) and marks a destructive role fresh
// (never always-allow).
func TestSpawnCardResolvedRole(t *testing.T) {
	cfg := roleTestConfig(t)
	a := &App{Config: cfg}
	a.ensureRoles()
	scope := t.TempDir()
	// research: safe tools only → not fresh, shell denied (sandbox off)
	card, fresh := a.spawnCard(`{"role":"research","brief":"read the docs"}`)
	if fresh {
		t.Errorf("research card fresh = true, want false (no destructive tool)")
	}
	for _, want := range []string{"role=research", "tools=[", "scopes=[", "budget=30000", "model=(parent default)", "shell=denied(", "sandbox_network=off", "planning=parent-chat", "read the docs"} {
		if !strings.Contains(card, want) {
			t.Errorf("research card missing %q:\n%s", want, card)
		}
	}
	// engineer: destructive (shell_exec) → fresh=true; >30k budget must be explicit
	card, fresh = a.spawnCard(`{"role":"engineer","budget_tokens":60000,"brief":"run tests"}`)
	if !fresh {
		t.Errorf("engineer card fresh = false, want true (destructive tool in role)")
	}
	if !strings.Contains(card, "budget=60000") {
		t.Errorf("engineer card missing budget=60000:\n%s", card)
	}
	// a spawn scope that widens the role is shown as refused
	wide, fresh := a.spawnCard(`{"role":"research","scope":["` + scope + `"],"brief":"x"}`)
	if !fresh || !strings.Contains(wide, "widens") {
		t.Errorf("widening scope card = %q (fresh=%v), want a refusal naming the widening", wide, fresh)
	}
	// canonical scope from a role passes through
	dir := t.TempDir()
	rf := "---\nname: scoped\ntools: [file_read]\nwrite_scopes: [" + dir + "]\nbudget_tokens: 30000\nmax_steps: 5\n---\nbody\n"
	if err := os.WriteFile(filepath.Join(roles.RolesDirFor(cfg.DataDir), "scoped.md"), []byte(rf), 0o600); err != nil {
		t.Fatal(err)
	}
	card, fresh = a.spawnCard(`{"role":"scoped","brief":"write"}`)
	if fresh {
		t.Errorf("scoped (safe tools only) fresh = true, want false")
	}
	if !strings.Contains(card, "scopes=["+dir+"]") {
		t.Errorf("scoped card missing the canonical role scope %q:\n%s", dir, card)
	}
}

// TestChildFileRootsUnion: FileRoots = the file tools' defaults UNION
// the role's effective write scopes.
func TestChildFileRootsUnion(t *testing.T) {
	sc := t.TempDir()
	roots := childFileRoots([]string{sc})
	var sawScope, sawDefault bool
	for _, r := range roots {
		if r == sc {
			sawScope = true
		}
		if r == os.TempDir() {
			sawDefault = true
		}
	}
	if !sawScope || !sawDefault {
		t.Fatalf("childFileRoots = %v, want the default roots plus the scope %q", roots, sc)
	}
}

// TestRoleExecutorFileRootsAllowScopeOutsideDefaults: a role scope
// outside the file tools' default roots (temp dir + cwd) is still
// writable when the role declares it — the file tool's roots are
// widened by the union (the gate still enforces the scope).
func TestRoleExecutorFileRootsAllowScopeOutsideDefaults(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		t.Skip("no home dir")
	}
	scope, err := os.MkdirTemp(home, ".orion-role-scope-test-")
	if err != nil {
		t.Skipf("cannot create a temp dir under home: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(scope) })
	canonScope, err := roles.Canonical(scope, "")
	if err != nil {
		t.Fatalf("canonical scope: %v", err)
	}
	target := filepath.Join(canonScope, "out.txt")
	cfg := roleTestConfig(t)
	prov := &scriptedProvider{name: "child", chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if call == 1 {
			return &model.ChatResponse{Message: model.Message{Role: "assistant", ToolCalls: []model.ToolCall{{ID: "c1", Name: "file_write", Arguments: `{"path":"` + target + `","content":"ok"}`}}}, FinishReason: "tool_calls"}, nil
		}
		return &model.ChatResponse{Message: model.Message{Role: "assistant", Content: "done"}, FinishReason: "stop"}, nil
	}}
	a := &App{Config: cfg, Provider: prov}
	role := &subagent.RoleSpec{Role: "coding", Prompt: "p", Tools: []string{"file_write"}, WriteScopes: []string{canonScope}, BudgetTokens: 100000, MaxSteps: 5}
	// union1347: multi-word task, normal tool lane (see
	// TestRoleExecutorWritesNeedScope).
	if _, _, err := a.newRoleExecutor()(context.Background(), "write the file", role); err != nil {
		t.Fatalf("role executor: %v", err)
	}
	if b, err := os.ReadFile(target); err != nil || string(b) != "ok" {
		t.Fatalf("write into a home-based role scope did not land: %v %q", err, string(b))
	}
}
