//go:build !windows

package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/irfan/orion/internal/config"
	"github.com/irfan/orion/internal/sandbox"
)

// cmdSandbox is the `orion sandbox on|off|status` toggle (owner
// option KA). The default is resolved at config load — ON when
// bwrap is available, warn-and-run OFF when it is missing — and
// on/off record an explicit sandbox.enabled in the config file,
// which wins over that default on every later load (an owner's
// explicit off is never flipped by the default). No argument
// means status. The toggle edits the config file only; a running
// daemon keeps its loaded state until restarted, and the output
// says so.
func cmdSandbox(args []string) error {
	if len(args) > 0 && isHelpArg(args[0]) {
		fmt.Print(`Usage: orion sandbox on|off|status

Show or set the shell_exec sandbox. Default (no explicit choice
in config): ON when bwrap is available, OFF with a loud warning
when bwrap is missing. on/off save an explicit sandbox.enabled
to ~/.orion/config.json, which wins over the default; restart
oriond to apply. ORION_SANDBOX=on|off overrides both.
`)
		return nil
	}
	if len(args) > 1 {
		return fmt.Errorf("sandbox: takes at most one argument (on|off|status), got %q", strings.Join(args, " "))
	}
	action := "status"
	if len(args) == 1 {
		action = args[0]
	}
	switch action {
	case "on", "off", "status":
	default:
		return fmt.Errorf("sandbox: unknown subcommand %q (try: orion sandbox on|off|status)", action)
	}

	path, err := config.DefaultPath()
	if err != nil {
		return err
	}
	cfg, err := config.Load(path)
	if err != nil {
		return err
	}

	if action == "status" {
		printSandboxStatus(cfg)
		return nil
	}

	on := action == "on"
	cfg.SetSandboxEnabled(on)
	if err := cfg.Save(path); err != nil {
		return fmt.Errorf("sandbox %s: %w", action, err)
	}
	fmt.Printf("sandbox: %s (explicit sandbox.enabled=%v saved to %s; restart oriond to apply)\n", action, on, path)
	if v := strings.TrimSpace(os.Getenv("ORION_SANDBOX")); v != "" {
		fmt.Fprintf(os.Stderr, "orion: WARNING: ORION_SANDBOX=%s is set in the environment and overrides the saved sandbox.enabled until it is unset\n", v)
	}
	if on {
		// Explicit on is kept even when no backend works here —
		// the operator may be fixing the host — but say plainly
		// that shell_exec will refuse until one does
		// (fail-closed, never silently unsandboxed).
		if !sandbox.Available() {
			fmt.Fprintf(os.Stderr, "orion: WARNING: sandbox is on but no sandbox backend works on this host (%v); shell_exec will refuse commands until the host allows user namespaces or bwrap works, then restart oriond to re-probe\n", sandbox.AvailabilityError())
		}
	} else if w := cfg.SandboxWarningLine(); w != "" {
		fmt.Fprintf(os.Stderr, "orion: %s\n", w)
	}
	return nil
}

// printSandboxStatus prints the sandbox state block shared by
// `orion sandbox status`: the enabled flag, where it came from,
// the root, bwrap presence (the KA default gate), the functional
// mechanism probe, and the one-line warning while off. The
// sandbox_enabled/sandbox_root/sandbox_probe keys match
// `orion config show` so scripts can grep either.
func printSandboxStatus(cfg *config.Config) {
	fmt.Printf("sandbox_enabled: %v\n", cfg.Sandbox.Enabled)
	fmt.Printf("sandbox_source:  %s\n", cfg.SandboxSource())
	fmt.Printf("sandbox_root:    %s\n", cfg.Sandbox.Root)
	if sandbox.BwrapAvailable() {
		fmt.Printf("bwrap:           available\n")
	} else {
		fmt.Printf("bwrap:           unavailable: %v (install bubblewrap for the default-on sandbox)\n", sandbox.BwrapAvailabilityError())
	}
	if sandbox.Available() {
		fmt.Printf("sandbox_probe:   available (ordering %s)\n", sandbox.Ordering())
	} else {
		fmt.Printf("sandbox_probe:   unavailable: %v (cached for the process lifetime — restart oriond to re-probe)\n", sandbox.AvailabilityError())
	}
	if w := cfg.SandboxWarningLine(); w != "" {
		fmt.Printf("sandbox_warning: %s\n", w)
	}
}
