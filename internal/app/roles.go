// S6a role plumbing for subagent children: role load (from
// <data_dir>/roles), the role-scoped child agent the RoleExecutor
// builds (allowlist-filtered registry, canonical write scopes,
// sandbox-only shell, per-child budget and max_steps, role prompt),
// and the role-aware spawn approval card.
//
// The rules are the S6a conditions approved by Atlas
// (muse-notes/hermes/2026-12-15-0400-hermes-s6a-scope-design.md):
// a child shell needs the sandbox active AND its writable work dir
// inside the effective write scopes; file_write/file_edit targets are
// canonicalised (symlink-safe) before the segment-aware scope check;
// a spawn scope may only narrow the role's scopes.
package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/irfan/orion/internal/core"
	"github.com/irfan/orion/internal/memory"
	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/permissions"
	"github.com/irfan/orion/internal/roles"
	"github.com/irfan/orion/internal/subagent"
	"github.com/irfan/orion/internal/tools"
)

// childFileRoots is the S6a FileRoots rule: the file tools' default
// roots (temp dir + working directory) UNION the role's effective
// write scopes, so a role that owns a directory outside the defaults
// can actually use file_write/file_edit there (the child gate still
// enforces the scope on every call).
func childFileRoots(scopes []string) []string {
	roots := append([]string{}, tools.DefaultFileRoots()...)
	roots = append(roots, scopes...)
	return roots
}

// rolePlanningTools are the planning tools a child keeps in addition
// to the role's own allowlist (they plan into the PARENT chat's store
// — the spawn card says planning=parent-chat).
var rolePlanningTools = []string{"task_create", "task_get", "task_list", "task_update", "todo_write", "tool_search"}

// roleBudgetExceededError is the child budget error: it names the
// budget and states the overshoot rule (the check fires after each
// provider response, so one response may overshoot).
type roleBudgetExceededError struct {
	Role   string
	Budget int
	Used   int
}

func (e *roleBudgetExceededError) Error() string {
	return fmt.Sprintf("budget_exhausted: role %q budget %d tokens reached (used %d after this response; the budget is checked after each provider response, so one response may overshoot)", e.Role, e.Budget, e.Used)
}

// roleAllowSet is the child's effective tool allowlist: the role's
// tools plus the planning tools. A role's own list is validated at
// load (unknown tool = loud error); this never widens it.
func roleAllowSet(roleTools []string) map[string]bool {
	set := map[string]bool{}
	for _, t := range roleTools {
		set[permissions.NormalizeToolName(strings.TrimSpace(t))] = true
	}
	for _, t := range rolePlanningTools {
		set[t] = true
	}
	return set
}

// roleChildAllowedTools returns the names a child registry may carry
// (the child-eligible tool set a role's tools: line is validated
// against).
func (a *App) roleChildAllowedTools() (map[string]bool, error) {
	if a == nil || a.Config == nil {
		return nil, errors.New("app: no config")
	}
	reg, err := newChildRegistry(a.Config, a.captureBudget, a.planningStore)
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, tl := range reg.List() {
		out[permissions.NormalizeToolName(tl.Name())] = true
	}
	return out, nil
}

// resolveRole loads one role by name (the RoleSupport.Resolve hook the
// spawn tool calls). A daemon without a data dir has no role store —
// a role spawn is then refused loudly, never run unrestricted.
func (a *App) resolveRole(name string) (roles.Role, error) {
	if a == nil || a.Config == nil || strings.TrimSpace(a.Config.DataDir) == "" {
		return roles.Role{}, errors.New("roles are not configured on this daemon (no data dir)")
	}
	allowed, err := a.roleChildAllowedTools()
	if err != nil {
		return roles.Role{}, err
	}
	return roles.LoadNamed(a.Config.DataDir, name, allowed)
}

// resolveRoleModel validates a role's model pin: it must resolve to a
// CONFIGURED provider (loud error otherwise). The provider itself is
// built at spawn time; a build failure is a loud spawn refusal too.
func (a *App) resolveRoleModel(pin string) error {
	if a == nil || a.Config == nil {
		return errors.New("no config")
	}
	if _, _, _, err := a.resolveProvider(pin); err != nil {
		return fmt.Errorf("model pin %q is not a configured provider/route: %w", pin, err)
	}
	return nil
}

// roleSandbox returns the effective sandbox config, whether it is
// active, its writable work dir (canonical) and the network flag.
func (a *App) roleSandbox() (active bool, workDir string, network bool, reason string) {
	if a == nil || a.Config == nil {
		return false, "", false, "no sandbox config"
	}
	sb := a.Config.Sandbox.Resolve(a.Config.DataDir)
	if !sb.Enabled {
		return false, "", sb.AllowNetwork, "sandbox is off"
	}
	canon, err := roles.Canonical(filepath.Join(sb.Root, "work"), "")
	if err != nil {
		return false, "", sb.AllowNetwork, "sandbox work dir cannot be resolved: " + err.Error()
	}
	return true, canon, sb.AllowNetwork, ""
}

// roleShellAllowed is the S6a condition-3 rule: child shell_exec is
// allowed only when the sandbox is active AND its writable work dir is
// inside the effective write scopes. Nothing is narrowed implicitly —
// a narrower role simply gets no shell. Egress D9a: sandbox
// allow_network=true denies child shell naming the flag — a child
// has no approver, so host network must never be silent, and
// forced-off network would make the spawn card lie. Child shell
// is M1-only (empty netns); the child-contained marker minted on
// this allow path asserts exactly that posture.
func (a *App) roleShellAllowed(scopes []string) (bool, string) {
	active, workDir, network, reason := a.roleSandbox()
	if !active {
		return false, fmt.Sprintf("denied: child shell_exec needs the sandbox active (%s)", reason)
	}
	if network {
		return false, "denied: child shell_exec requires sandbox allow_network=false (allow_network=true would give the child host network with no approver)"
	}
	for _, sc := range scopes {
		if roles.InsideScope(workDir, sc) {
			return true, ""
		}
	}
	return false, fmt.Sprintf("denied: the sandbox writable dir %q is outside this child role's write scopes %v — shell_exec denied (no implicit narrowing)", workDir, scopes)
}

// roleWriteCheck checks a file_write / file_edit target: canonicalised
// (symlink-safe, relative to the child's cwd = the process cwd) and
// required to be inside one of the effective write scopes. A target
// that cannot be canonicalised fails closed.
func (a *App) roleWriteCheck(scopes []string) func(tool, args string) (bool, string) {
	return func(tool, args string) (bool, string) {
		var p struct {
			Path string `json:"path"`
		}
		if err := json.Unmarshal([]byte(args), &p); err != nil || strings.TrimSpace(p.Path) == "" {
			return false, fmt.Sprintf("denied: %s call has no path to check against this child role's write scopes", tool)
		}
		base, _ := os.Getwd()
		canon, err := roles.Canonical(p.Path, base)
		if err != nil {
			return false, fmt.Sprintf("denied: %s path %q cannot be resolved: %v", tool, p.Path, err)
		}
		for _, sc := range scopes {
			if roles.InsideScope(canon, sc) {
				return true, ""
			}
		}
		return false, fmt.Sprintf("denied: %s target %q is outside this child role's write scopes %v", tool, canon, scopes)
	}
}

// roleProviderFor returns the provider a role spawn runs on: the
// parent's provider, or the configured route the role pins. A pin
// that does not resolve is a loud error (never a silent fallback).
func (a *App) roleProviderFor(role *subagent.RoleSpec) (model.Provider, error) {
	if role != nil && strings.TrimSpace(role.Model) != "" {
		p, _, _, err := a.resolveProvider(strings.TrimSpace(role.Model))
		if err != nil {
			return nil, fmt.Errorf("role %q: model pin %q is not a configured provider/route: %w", role.Role, role.Model, err)
		}
		return p, nil
	}
	p := a.provider()
	if p == nil {
		return nil, errors.New("app: no provider configured")
	}
	return p, nil
}

// newRoleExecutor runs a task spawned with a RoleSpec in a FRESH child
// agent built like the plain child (own registry, ephemeral history,
// typed read-only view, hooks, audit) but narrowed by the role:
// registry filtered to the role allowlist (+ planning tools),
// child-gate policy (allowlist ∩ safe + in-scope writes + scope-bound
// shell), role prompt section, max_steps and the token budget.
func (a *App) newRoleExecutor() subagent.RoleExecutor {
	return func(ctx context.Context, brief string, role *subagent.RoleSpec) (string, subagent.Usage, error) {
		if role == nil {
			return "", subagent.Usage{}, errors.New("app: role executor called with a nil role spec")
		}
		if a == nil || a.Config == nil {
			return "", subagent.Usage{}, errors.New("app: role executor on an uninitialised App")
		}
		cfg := *a.Config
		if role.MaxSteps > 0 {
			cfg.MaxSteps = role.MaxSteps
		}
		allow := roleAllowSet(role.Tools)
		reg, err := newChildRegistryRooted(&cfg, a.captureBudget, a.planningStore, role.WriteScopes)
		if err != nil {
			return "", subagent.Usage{}, err
		}
		// Filter the child registry to the role allowlist: a tool the
		// role does not name is never listed to the child model
		// (belt) and the child gate denies it anyway (braces).
		for _, tl := range reg.List() {
			if !allow[permissions.NormalizeToolName(tl.Name())] {
				reg.Remove(tl.Name())
			}
		}
		prov, err := a.roleProviderFor(role)
		if err != nil {
			return "", subagent.Usage{}, err
		}
		mem := memory.NewEphemeralStore()
		child, err := core.NewAgent(&cfg, prov, reg, mem)
		if err != nil {
			return "", subagent.Usage{}, err
		}
		if a.fallbackChain != nil && strings.TrimSpace(role.Model) == "" {
			child.SetFallbackChain(a.fallbackChain)
		}
		child.SetRolePrompt(role.Prompt)
		childGate := permissions.NewChildGate()
		childGate.SetChildPolicy(&permissions.ChildPolicy{
			AllowTools: allow,
			WriteCheck: a.roleWriteCheck(role.WriteScopes),
			ShellCheck: func() (bool, string) { return a.roleShellAllowed(role.WriteScopes) },
		})
		if a.Audit != nil {
			childGate.SetDecisionRecorder(auditDecisionRecorder(a.Audit, a.Logger))
		}
		child.SetPermissionGate(childGate)
		if a.Logger != nil {
			child.SetLogger(a.Logger)
		}
		child.SetHooks(a.Hooks)
		if ts := a.childTypedSource(); ts != nil {
			child.SetTypedMemorySource(ts)
		}
		child.SetHybridRetrieval(a.Config.HybridRetrievalEnabled())
		if role.BudgetTokens > 0 {
			budget := role.BudgetTokens
			child.SetTurnUsageLimitCheck(func(u model.Usage) error {
				if u.TotalTokens > budget {
					return &roleBudgetExceededError{Role: role.Role, Budget: budget, Used: u.TotalTokens}
				}
				return nil
			})
		}
		var captured int
		child.SetEventHandler(func(ev core.ProgressEvent) {
			if ev.Kind == core.EventTurnFinished {
				captured = ev.Usage.TotalTokens
			}
		})
		out, runErr := child.Run(core.ClearTaskIdentity(ctx), brief)
		_ = child.Shutdown()
		return out, subagent.Usage{Tokens: captured}, runErr
	}
}

// spawnCard is the S6a role-aware approval card for subagent_spawn
// (the permissions.SpawnCarder hook). It shows the RESOLVED role
// shape: tools, canonical scopes, budget, model, shell/sandbox flags,
// planning=parent-chat and a brief preview. fresh=true (never honour
// or persist an "always allow") whenever the role includes a
// destructive tool.
func (a *App) spawnCard(argsJSON string) (string, bool) {
	var args struct {
		Role           string   `json:"role"`
		Scope          []string `json:"scope"`
		BudgetTokens   *int     `json:"budget_tokens"`
		Brief          string   `json:"brief"`
		TimeoutSeconds *int     `json:"timeout_seconds"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return "", true
	}
	roleName := strings.TrimSpace(args.Role)
	if roleName == "" {
		return "", false
	}
	r, err := a.resolveRole(roleName)
	if err != nil {
		return fmt.Sprintf("subagent_spawn role=%q — invalid role (%v); the tool will refuse it", roleName, err), true
	}
	scopes := r.WriteScopes
	if len(args.Scope) > 0 {
		base, _ := os.Getwd()
		canon, cerr := roles.CanonicalScopes(args.Scope, base)
		if cerr != nil {
			return fmt.Sprintf("subagent_spawn role=%s scope invalid (%v); the tool will refuse it", r.Name, cerr), true
		}
		if cerr := roles.Subset(canon, r.WriteScopes); cerr != nil {
			return fmt.Sprintf("subagent_spawn role=%s scope=%v widens the role (refused: %v)", r.Name, canon, cerr), true
		}
		scopes = canon
	}
	budget := r.BudgetTokens
	if args.BudgetTokens != nil {
		budget = *args.BudgetTokens
	}
	fresh := roleHasDestructiveTool(r.Tools)
	shell, shellReason := a.roleShellAllowed(scopes)
	shellText := "allowed"
	if !shell {
		shellText = "denied(" + cleanCardText(shellReason) + ")"
	}
	_, _, network, _ := a.roleSandbox()
	netText := "off"
	if network {
		netText = "on"
	}
	modelText := r.Model
	if modelText == "" {
		modelText = "(parent default)"
	}
	brief := strings.TrimSpace(args.Brief)
	if len([]rune(brief)) > 120 {
		brief = string([]rune(brief)[:120]) + "…"
	}
	card := fmt.Sprintf("subagent_spawn role=%s tools=[%s] scopes=[%s] budget=%d model=%s shell=%s sandbox_network=%s planning=parent-chat brief=%q",
		r.Name, strings.Join(r.Tools, ","), strings.Join(scopes, ","), budget, modelText, shellText, netText, brief)
	return card, fresh
}

// roleHasDestructiveTool reports whether the role names any
// destructive tool (a role spawn that can do destructive work is
// approved fresh every time, never via an "always allow" rule).
func roleHasDestructiveTool(toolNames []string) bool {
	for _, t := range toolNames {
		if permissions.Classify(t) == permissions.ClassDestructive {
			return true
		}
	}
	return false
}

func cleanCardText(v string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, v))
}

// ensureRoles writes the built-in preset role files into
// <data_dir>/roles on first use (existing files are never
// overwritten). Best-effort at startup: a failure is logged and the
// spawn path still refuses unknown roles loudly.
func (a *App) ensureRoles() {
	if a == nil || a.Config == nil || strings.TrimSpace(a.Config.DataDir) == "" {
		return
	}
	if created, err := roles.EnsurePresets(a.Config.DataDir); err != nil {
		if a.Logger != nil {
			a.Logger.Printf("roles: %v", err)
		}
	} else if len(created) > 0 && a.Logger != nil {
		a.Logger.Printf("roles: wrote preset roles %v under %s", created, roles.RolesDirFor(a.Config.DataDir))
	}
}
