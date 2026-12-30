//go:build !windows

package main

// CLI approval gate wiring (audit F-03, F-26): `orion run`,
// `orion chat` and `orion tools exec` install the same
// permission gate the Telegram entrypoints run, with a terminal
// approver instead of approval cards. Destructive and network
// tools prompt the operator; safe tools run ungated, exactly as
// on Telegram.
//
// Modes (the approver is messaging.CLIApprover):
//   - terminal stdin: prompt on stderr, answer read from the
//     shared CLILines scanner (in chat, the REPL's own scanner —
//     one stdin reader, so prompt and REPL never steal lines);
//   - --yes: auto-approve every gated call, logged per call.
//     For scripts; the gate's denylist/unclassified/unattended
//     denials still apply before the approver is consulted;
//   - non-TTY stdin without --yes: fail closed — gated calls are
//     denied promptly with a reason naming --yes, safe calls
//     still run. A scripted run can therefore never silently
//     execute a destructive/network tool nobody approved.

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/irfan/orion/internal/app"
	"github.com/irfan/orion/internal/messaging"
	"github.com/irfan/orion/internal/permissions"
)

// cliGateStdin / cliGateIsTerminal are the stdin seams for the
// CLI gate, vars so tests inject a pipe and a terminal verdict
// instead of depending on the test harness's stdin.
var (
	cliGateStdin      io.Reader = os.Stdin
	cliGateIsTerminal           = func() bool { return stdinIsTerminal(os.Stdin) }
)

// stdinIsTerminal reports whether f is a character device (a
// terminal, in practice). Pipes and regular files are not. Note
// /dev/null is also a character device: it prompts, reads EOF,
// and denies — fail-closed either way, just via the prompt path.
func stdinIsTerminal(f *os.File) bool {
	if f == nil {
		return false
	}
	fi, err := f.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

// cliGateOptions selects the approver mode for one CLI command.
type cliGateOptions struct {
	yes      bool
	terminal bool
	stdin    io.Reader
	stderr   io.Writer
}

// wireCLIGate installs the CLI permission gate on a and binds the
// approver to it (the approver needs the gate to Resolve, the
// gate needs the approver's prompter — bind after construction).
// lines is the shared stdin scanner when the caller already owns
// one (chat's REPL); pass nil for run, where a scanner is created
// only in terminal mode so --yes and non-TTY runs never consume
// stdin they do not need.
func wireCLIGate(a *app.App, opts cliGateOptions, lines *messaging.CLILines) (*permissions.Gate, error) {
	return wireCLIGateWith(a.NewCLIPermissionGate, opts, lines)
}

// wireCLIGateWith is wireCLIGate over any CLI-gate builder:
// App.NewCLIPermissionGate for run/chat, Local.NewCLIPermissionGate
// for `tools exec` (F-26 — the provider-free Local has no App).
// The approver modes are identical on every surface.
func wireCLIGateWith(build func(permissions.Prompter) (*permissions.Gate, error), opts cliGateOptions, lines *messaging.CLILines) (*permissions.Gate, error) {
	var approver *messaging.CLIApprover
	switch {
	case opts.yes:
		approver = messaging.NewAutoApprover(opts.stderr)
	case opts.terminal:
		if lines == nil {
			lines = messaging.NewCLILines(opts.stdin)
		}
		approver = messaging.NewTerminalApprover(lines, opts.stderr)
	default:
		approver = messaging.NewFailClosedApprover(
			"stdin is not a terminal, so nobody can approve this call; re-run with --yes to auto-approve gated tools")
	}
	gate, err := build(approver.Prompter())
	if err != nil {
		return nil, err
	}
	approver.Bind(gate)
	return gate, nil
}

// cliGateNotice is the one-line startup notice for the gate mode,
// printed to stderr: --yes and non-TTY runs must never be silent
// about how gated tools will be decided. Terminal mode needs no
// notice — the prompt itself is the notice.
func cliGateNotice(opts cliGateOptions) string {
	switch {
	case opts.yes:
		return "orion: --yes: destructive/network tool calls will be auto-approved (denylist and the egress absolute-refusal set still apply; detected network/script forms are heuristic friction + disclosure, not containment)\n"
	case !opts.terminal:
		return "orion: stdin is not a terminal: destructive/network tool calls will be denied (use --yes to auto-approve)\n"
	}
	return ""
}

// parseRunArgs parses `orion run` leading flags (--config, --yes,
// --origin, -- terminator) and returns the prompt words. Only
// leading flags are parsed; the prompt is everything after them,
// so a prompt that itself starts with --yes goes after --.
// --origin is the CLI location consent: a place name or lat,lon
// the owner explicitly gives for nearby searches.
func parseRunArgs(args []string) (configPath string, yes bool, originText string, prompt []string, err error) {
	for len(args) > 0 {
		switch {
		case args[0] == "--":
			args = args[1:]
			goto done
		case args[0] == "--yes":
			yes = true
			args = args[1:]
		case args[0] == "--config":
			if len(args) < 2 {
				return "", false, "", nil, fmt.Errorf("run: --config needs a path, e.g. orion run --config /tmp/orion-test.json \"prompt\"")
			}
			configPath = args[1]
			args = args[2:]
		case strings.HasPrefix(args[0], "--config="):
			configPath = strings.TrimPrefix(args[0], "--config=")
			if configPath == "" {
				return "", false, "", nil, fmt.Errorf("run: --config needs a path, e.g. orion run --config=/tmp/orion-test.json \"prompt\"")
			}
			args = args[1:]
		case args[0] == "--origin":
			if len(args) < 2 {
				return "", false, "", nil, fmt.Errorf("run: --origin needs a place or lat,lon, e.g. orion run --origin \"Kaki Bukit Singapore\" \"nearby mosque?\"")
			}
			originText = args[1]
			args = args[2:]
		case strings.HasPrefix(args[0], "--origin="):
			originText = strings.TrimPrefix(args[0], "--origin=")
			if originText == "" {
				return "", false, "", nil, fmt.Errorf("run: --origin needs a place or lat,lon, e.g. orion run --origin=\"Kaki Bukit Singapore\" \"nearby mosque?\"")
			}
			args = args[1:]
		default:
			goto done
		}
	}
done:
	if len(args) == 0 {
		return "", false, "", nil, fmt.Errorf("run: provide a prompt, e.g. orion run \"what time is it?\"")
	}
	return configPath, yes, originText, args, nil
}

// parseChatArgs parses `orion chat` arguments: --yes and
// --origin <place|lat,lon> (the CLI location consent; /location
// inside the REPL does the same mid-session).
func parseChatArgs(args []string) (yes bool, originText string, err error) {
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "--yes" && !yes:
			yes = true
		case args[i] == "--origin" && originText == "":
			if i+1 >= len(args) {
				return false, "", fmt.Errorf("chat: --origin needs a place or lat,lon, e.g. orion chat --origin \"Kaki Bukit Singapore\"")
			}
			originText = args[i+1]
			i++
		case strings.HasPrefix(args[i], "--origin=") && originText == "":
			originText = strings.TrimPrefix(args[i], "--origin=")
			if originText == "" {
				return false, "", fmt.Errorf("chat: --origin needs a place or lat,lon, e.g. orion chat --origin=\"Kaki Bukit Singapore\"")
			}
		default:
			return false, "", fmt.Errorf("chat: takes no arguments except --yes and --origin (got %q)", strings.Join(args, " "))
		}
	}
	return yes, originText, nil
}
