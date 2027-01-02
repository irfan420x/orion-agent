// Package tools — code_exec (P2-8d): sandboxed code execution.
//
// A dedicated snippet tool, distinct from shell_exec's general
// shell: language + code in, exit code + stdout/stderr out. In
// default mode the snippet ALWAYS runs inside the sandbox
// (internal/sandbox) — no unsandboxed path at all. In full
// access (P0-7, r215) it runs unsandboxed as the main user,
// exactly the posture full shell_exec has (P0-4): the owner
// criterion is full = main user, critical actions still ask
// (this tool stays ClassDestructive, denylist stays mode-aware),
// and a sandbox-only code_exec beside an unsandboxed shell
// would be an inconsistency, not a control. Every full run is
// logged. Default/zero/bogus keep the forced posture below
// byte-identically. Note: effectiveSandboxConfig (6992b794) is
// not on this base; this tool's decision is named locally
// (codeExecSandboxConfig) to avoid a duplicate definition when
// that slice lands.
//
//   - The operator's sandbox config supplies only the root and
//     the seccomp settings. Enabled is forced true,
//     AllowNetwork forced false, and AllowUnsandboxedFallback
//     forced false, whatever config says: the shell_exec
//     sandbox being off (explicit off, KA warn-and-run, or
//     opted into network /
//     the fallback) does not thereby weaken code_exec.
//     The seccomp opt-ins (disable_seccomp /
//     allow_without_seccomp) are honoured as configured —
//     they govern syscall filtering inside an established
//     sandbox, never whether isolation exists.
//   - If the sandbox mechanism is unavailable or Prepare
//     fails, the call is refused (fail closed). Nothing runs.
//   - Isolation is exactly the sandbox's, stated plainly:
//     private mount/PID/IPC/UTS namespaces plus an empty
//     network namespace (loopback down — no network at all),
//     a filesystem view of read-only system trees, a copied
//     minimal /etc, allowlisted /dev nodes, a 256M tmpfs
//     /tmp, and the sandbox work dir read-write as /work
//     (HOME=/work, cwd=/work). The host home — including
//     ~/.orion/config.json and its secrets — is not in the
//     view and cannot be reached by path, symlink or
//     concatenation. The environment is scrubbed the same
//     way shell_exec scrubs it (scrubEnv), so credential
//     variables never reach the snippet either.
//
// The snippet itself is screened by the same denylist as
// shell_exec (security.IsBlockedCommand over the code text)
// before anything runs, and the gate refuses a denylisted
// snippet before it can be offered for approval. That screen
// is a first layer only — it sees shell-shaped patterns and
// protected paths in the code, not what interpreter code will
// do; the sandbox is the containment, exactly as with
// shell_exec.
//
// The code travels base64-encoded as an argv element of a
// fixed interpreter bootstrap, never interpolated into a
// shell string and never written to a file: no quoting in the
// snippet can alter the invocation, stdin stays free for the
// snippet's own input, and nothing persists in /work.
//
// Approval class: ClassDestructive (it execs an interpreter —
// the shell_exec class), so Telegram prompts, plan mode
// refuses it, and the child registry excludes it entirely.
// It is deferred (revealed via tool_search), not core.
//
// Not config-gated, deliberately: shell_exec — a strictly
// larger surface — is a core tool gated by approval +
// denylist + sandbox, and code_exec is confined harder than
// shell_exec on every axis (sandbox/network/fallback forced
// as above). A config opt-in would add a switch whose "off"
// state protects nothing shell_exec does not already expose;
// the approval gate and the forced sandbox are the controls.
package tools

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/irfan/orion/internal/accessmode"
	"github.com/irfan/orion/internal/launchargs"
	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/permissions"
	"github.com/irfan/orion/internal/sandbox"
	"github.com/irfan/orion/internal/security"
)

func init() {
	RegisterFactory("code_exec", func(deps ToolDeps) (Tool, error) {
		return &codeExecTool{sandboxCfg: deps.SandboxCfg, mode: deps.AccessMode}, nil
	})
}

const (
	defaultCodeExecTimeout = 10
	maxCodeExecTimeout     = 60
	maxCodeExecCodeBytes   = 64 * 1024
	maxCodeExecStdinBytes  = 64 * 1024
	// maxCodeExecOutput caps each of stdout and stderr; the
	// M-C7 result truncation downstream is a second net.
	maxCodeExecOutput = 32 * 1024
)

// codeExecLanguages maps the language enum to the interpreter
// invocation inside the sandbox. The bootstrap is fixed; the
// snippet arrives base64 in argv[1] (see package comment).
// Check availability in the execution environment. A version manager
// may expose node on the host while the isolated runtime cannot see it.
var codeExecLanguages = map[string]string{
	"python":     `python3 -c 'import base64,sys;exec(compile(base64.b64decode(sys.argv[1]),"<code_exec>","exec"))'`,
	"javascript": `node -e 'eval(Buffer.from(process.argv[1],"base64").toString("utf8"))'`,
}

type codeExecTool struct {
	sandboxCfg sandbox.Config
	mode       accessmode.Mode
	// spawn overrides the F-21 spawn task limiter (tests);
	// nil means the production limiter from sandboxCfg.
	spawn *spawnLimiter
}

func (t *codeExecTool) Name() string { return "code_exec" }

// RiskClass declares the tool destructive: it execs an
// interpreter running model-supplied code (sandboxed, but
// still code execution — the shell_exec class).
func (t *codeExecTool) RiskClass() permissions.Class { return permissions.ClassDestructive }

func (t *codeExecTool) Description() string {
	if t.mode.Full() {
		return "Run a code snippet (python or javascript) as the main user (full access: unsandboxed, host filesystem, network and own environment) and return its exit code, stdout and stderr. Use for calculations and data processing. Blocked snippets are refused."
	}
	return "Run a code snippet (python or javascript) inside the sandbox — no network, no host filesystem or secrets, only a scratch work dir — and return its exit code, stdout and stderr. Use for calculations and data processing. Blocked snippets are refused."
}

// codeExecSandboxConfig is code_exec's posture decision (P0-7,
// r215): full disables the sandbox by explicit owner decision
// (never via AllowUnsandboxedFallback, which stays forced
// false); every other mode forces the contained posture
// whatever config says, exactly as before.
func codeExecSandboxConfig(cfg sandbox.Config, mode accessmode.Mode) sandbox.Config {
	cfg.AllowUnsandboxedFallback = false
	if mode.Full() {
		cfg.Enabled = false
		return cfg
	}
	cfg.Enabled = true
	cfg.AllowNetwork = false
	return cfg
}

func (t *codeExecTool) Definition() model.ToolDefinition {
	return model.ToolDefinition{
		Name:        t.Name(),
		Description: t.Description(),
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"language": map[string]any{
					"type":        "string",
					"enum":        []string{"python", "javascript"},
					"description": "Snippet language: python (python3) or javascript (node).",
				},
				"code": map[string]any{
					"type":        "string",
					"description": "Code to run (max 64 KiB). Default mode: sandboxed, cwd /work. Full access: main user. Print results to stdout.",
				},
				"stdin": map[string]any{
					"type":        "string",
					"description": "Optional standard input for the snippet (max 64 KiB).",
				},
				"timeout_seconds": map[string]any{
					"type":        "integer",
					"description": "Timeout in seconds (default 10, max 60).",
					"minimum":     1,
					"maximum":     60,
				},
			},
			"required": []string{"language", "code"},
		},
	}
}

type codeExecArgs struct {
	Language       string `json:"language"`
	Code           string `json:"code"`
	Stdin          string `json:"stdin,omitempty"`
	TimeoutSeconds *int   `json:"timeout_seconds,omitempty"`
}

// Execute is the text-only view of execute; ExecuteResult adds
// the typed Failed signal (codeexec1218, path1216 residual): a
// nonzero snippet exit ran and returned its payload, but it is
// an in-band failure, not a success — counting it as success
// fed the repeat1182 identical-success guard a failure loop,
// exactly shell_exec's pre-1216 shape. Payload unchanged.
func (t *codeExecTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	text, _, err := t.execute(ctx, args)
	return text, err
}

func (t *codeExecTool) ExecuteResult(ctx context.Context, args json.RawMessage) (ToolResult, error) {
	text, failed, err := t.execute(ctx, args)
	if err != nil {
		return ToolResult{}, err
	}
	return ToolResult{Text: text, Failed: failed}, nil
}

func (t *codeExecTool) execute(ctx context.Context, args json.RawMessage) (string, bool, error) {
	var a codeExecArgs
	if err := json.Unmarshal(args, &a); err != nil {
		return "", false, &ToolError{Tool: t.Name(), Kind: "invalid_args", Err: fmt.Errorf("invalid JSON arguments: %w", err)}
	}
	bootstrap, ok := codeExecLanguages[strings.ToLower(strings.TrimSpace(a.Language))]
	if !ok {
		return "", false, &ToolError{Tool: t.Name(), Kind: "invalid_args", Err: fmt.Errorf("language must be \"python\" or \"javascript\"")}
	}
	if strings.TrimSpace(a.Code) == "" {
		return "", false, &ToolError{Tool: t.Name(), Kind: "invalid_args", Err: fmt.Errorf("code must not be empty")}
	}
	if len(a.Code) > maxCodeExecCodeBytes {
		return "", false, &ToolError{Tool: t.Name(), Kind: "invalid_args", Err: fmt.Errorf("code is %d bytes, over the %d limit", len(a.Code), maxCodeExecCodeBytes)}
	}
	if len(a.Stdin) > maxCodeExecStdinBytes {
		return "", false, &ToolError{Tool: t.Name(), Kind: "invalid_args", Err: fmt.Errorf("stdin is %d bytes, over the %d limit", len(a.Stdin), maxCodeExecStdinBytes)}
	}
	timeout := defaultCodeExecTimeout
	if a.TimeoutSeconds != nil {
		timeout = *a.TimeoutSeconds
	}
	if timeout < 1 || timeout > maxCodeExecTimeout {
		return "", false, &ToolError{Tool: t.Name(), Kind: "invalid_args", Err: fmt.Errorf("timeout_seconds must be between 1 and %d", maxCodeExecTimeout)}
	}

	// Denylist screen first — the same canonical check
	// shell_exec applies, over the snippet text. A refused
	// snippet never reaches the sandbox, let alone runs.
	if security.IsBlockedCommandMode(a.Code, t.mode) {
		return "", false, &ToolError{Tool: t.Name(), Kind: "denied", Err: fmt.Errorf("code blocked by security policy")}
	}
	if err := ctx.Err(); err != nil {
		return "", false, &ToolError{Tool: t.Name(), Kind: "timeout", Err: fmt.Errorf("context cancelled before execution: %w", err)}
	}

	// Sandbox posture (see package comment): forced contained
	// in default, unsandboxed main-user in full.
	cfg := codeExecSandboxConfig(t.sandboxCfg, t.mode)

	timeoutCtx, cancel := context.WithTimeout(ctx, timeoutSecondsToDuration(timeout))
	defer cancel()

	// F-21 resource leg: shared concurrency cap with shell_exec
	// (queue wait counts against the timeout).
	limiter := spawnLimiterFor(t.sandboxCfg, t.spawn)
	releaseSpawn, err := limiter.acquire(timeoutCtx)
	if err != nil {
		return "", false, &ToolError{Tool: t.Name(), Kind: "timeout", Err: fmt.Errorf("waiting for a spawn slot (max %d concurrent shell_exec/code_exec): %w", maxConcurrentSpawnLimited, err)}
	}
	defer releaseSpawn()

	// Both the command and the executable name come from the fixed
	// language table. Never use a host path or retry outside the runtime.
	interpreter, _, _ := strings.Cut(bootstrap, " ")
	check := "command -v " + interpreter + " >/dev/null 2>&1 || { echo 'Interpreter unavailable in execution environment: " + interpreter + ". Configure the runtime before retrying.' >&2; exit 127; }; "
	command := check + bootstrap + " '" + base64.StdEncoding.EncodeToString([]byte(a.Code)) + "'"
	cmd := exec.CommandContext(timeoutCtx, "/bin/sh", "-c", command)
	cmd.Env = shellEnv1216(scrubEnvMode(t.mode)) // codeexec1218: ~/.local/bin on PATH, as shell_exec (path1216)
	cmd.Stdin = strings.NewReader(a.Stdin)
	launchargs.Group(cmd)

	// Fail closed in default: no sandbox, no run. There is no
	// fallback branch — AllowUnsandboxedFallback is forced
	// false and never consulted. In full the sandbox is off by
	// explicit owner decision, not by fallback; log every run.
	if t.mode.Full() {
		log.Printf("orion: code_exec: full access mode; running snippet unsandboxed as main user — denylist and approval gate already ran")
	} else if !sandbox.Available() {
		msg := sandboxRefusalMessage(fmt.Errorf("sandbox unavailable: %w", sandbox.AvailabilityError()), true)
		log.Printf("orion: code_exec: %s", msg)
		return "", false, &ToolError{Tool: t.Name(), Kind: "denied", Err: errors.New(msg)}
	}
	if cfg.Enabled {
		if err := cfg.Prepare(cmd, command); err != nil {
			msg := sandboxRefusalMessage(fmt.Errorf("sandbox setup failed: %w", err), false)
			log.Printf("orion: code_exec: %s", msg)
			return "", false, &ToolError{Tool: t.Name(), Kind: "denied", Err: errors.New(msg)}
		}
	}

	// F-21 resource leg: prlimit wrap around the final
	// (sandbox-prepared) command, same helper as shell_exec.
	// Atlas 7ddd6e0b warn+continue covers code_exec too when
	// prlimit is absent (flagged in the r206 status note: this
	// is a named degraded residual against this tool's
	// fail-closed sandbox posture, not a silent deviation);
	// baseline at the ceiling refuses.
	spawnWarn, err := limiter.apply(cmd, t.Name())
	if err != nil {
		return "", false, &ToolError{Tool: t.Name(), Kind: "denied", Err: err}
	}

	cmd.Cancel = func() error {
		if cmd.Process != nil {
			return launchargs.Signal(-cmd.Process.Pid, syscall.SIGKILL)
		}
		return nil
	}
	cmd.WaitDelay = 2 * time.Second
	var stdoutBuf, stderrBuf bytes.Buffer
	stdout := &cappedWriter{buf: &stdoutBuf, limit: maxCodeExecOutput}
	stderr := &cappedWriter{buf: &stderrBuf, limit: maxCodeExecOutput}
	cmd.Stdout = stdout
	cmd.Stderr = stderr

	err = cmd.Run()

	// Error returns carry spawnWarn (P2 r207), same as shell_exec.
	if timeoutCtx.Err() == context.DeadlineExceeded {
		return "", false, &ToolError{Tool: t.Name(), Kind: "timeout", Err: withRunWarnings(fmt.Errorf("code timed out after %d seconds", timeout), spawnWarn)}
	}
	if ctx.Err() != nil {
		return "", false, &ToolError{Tool: t.Name(), Kind: "timeout", Err: withRunWarnings(fmt.Errorf("context cancelled during execution: %w", ctx.Err()), spawnWarn)}
	}
	exitCode := 0
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			exitCode = exitErr.ExitCode()
		} else {
			return "", false, &ToolError{Tool: t.Name(), Kind: "execution", Err: withRunWarnings(fmt.Errorf("failed to run code: %w", err), spawnWarn)}
		}
	}

	stdoutStr, stdoutExceeded, stdoutTotal := stdout.snapshot()
	stderrStr, stderrExceeded, stderrTotal := stderr.snapshot()

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("exit_code: %d\n", exitCode))
	sb.WriteString("stdout:\n")
	sb.WriteString(stdoutStr)
	if len(stdoutStr) > 0 && !strings.HasSuffix(stdoutStr, "\n") {
		sb.WriteString("\n")
	}
	if stdoutExceeded {
		sb.WriteString(fmt.Sprintf("[truncated] (stdout exceeded %d bytes; total stdout was %d bytes)\n", maxCodeExecOutput, stdoutTotal))
	}
	sb.WriteString("stderr:\n")
	sb.WriteString(stderrStr)
	if len(stderrStr) > 0 && !strings.HasSuffix(stderrStr, "\n") {
		sb.WriteString("\n")
	}
	if stderrExceeded {
		sb.WriteString(fmt.Sprintf("[truncated] (stderr exceeded %d bytes; total stderr was %d bytes)\n", maxCodeExecOutput, stderrTotal))
	}
	if spawnWarn != "" {
		sb.WriteString("[warning: " + spawnWarn + "]\n")
	}
	return strings.TrimRight(sb.String(), "\n"), exitCode != 0, nil
}
