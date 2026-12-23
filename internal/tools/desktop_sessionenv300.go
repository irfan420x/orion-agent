package tools

import (
	"os"
	"strings"
)

// Desktop session-env recovery for the computer-use fallback
// path (r300 lane B).
//
// Launch recovers missing graphical-session vars from the
// user's runtime dir (launchEnv/fillSessionEnv, launch.go):
// a CLI/daemon started outside the desktop session (SSH,
// systemd, nohup) otherwise hands children an env with no
// display and no session bus. But the verification fallback
// launch itself directs to — "check once with screenshot or
// ground (portal screenshot on Wayland)" — read the raw
// process env at its gates and passed a scrub-only env to its
// helpers, so on exactly the sessions launch had to recover,
// screenshot/ground refused "no graphical session available"
// and the portal/AT-SPI/KWin helpers would have run
// display-less and bus-less anyway. The env-set launch had no
// env-set verify.
//
// This file is the single bridge: the same scrub + socket-
// evidence fill launch uses, exposed as a getenv for the
// screenshot/ground gates and as the child env for their
// helpers. Semantics are launch's, unchanged: a present var
// is never overridden, nothing is invented without socket/
// file evidence, only the allowlisted session vars are
// recovered, and credentials never reach children (scrub
// first, fill second). XDG_CURRENT_DESKTOP is not recovered,
// so a recovered Wayland session with an unknown desktop
// stays Plasma-class fail-closed (KWin verification required)
// — recovery reaches the same verification, never weaker.

// desktopChildEnvWith is the environment screenshot/ground
// helper children run with: scrubbed daemon env (DBUS kept by
// name, r254) with missing session vars recovered per probe.
func desktopChildEnvWith(p launchSessionProbe) []string {
	env, _ := fillSessionEnv(scrubEnvKeeping("DBUS_SESSION_BUS_ADDRESS"), p)
	// groundpath1234: ~/.local/bin on the helper PATH
	// (path1216 shape) — input's ydotool/KWin children got the
	// daemon PATH verbatim, so user-installed tools were
	// "not found" although shell_exec finds the same bare
	// name. Scrub runs first; session vars are untouched.
	env = shellEnv1216(env)
	// r315 P1-10: helper children get the same a11y
	// normalization as launched apps (r307) — a daemon env
	// carrying NO_AT_BRIDGE=1 / QT_ACCESSIBILITY=0 /
	// GTK_A11Y=none must not blind the AT-SPI/KWin helpers
	// Orion verifies with. Constants only, idempotent,
	// scrub semantics unchanged.
	return normalizeLaunchA11yEnv(env)
}

// desktopChildEnv is desktopChildEnvWith over the real
// runtime-dir probe, resolved per call (a desktop can log in
// after the daemon starts; nothing is cached).
func desktopChildEnv() []string {
	return desktopChildEnvWith(realLaunchSessionProbe())
}

// desktopGetenvWith returns a getenv over the effective
// session env: the raw process value when present, else the
// recovered value ("" when neither). The fill runs lazily on
// first recovered lookup and once per returned func, so a
// gate reading several vars pays one runtime-dir scan.
func desktopGetenvWith(p launchSessionProbe) func(string) string {
	var recovered map[string]string
	return func(key string) string {
		if v := os.Getenv(key); v != "" {
			return v
		}
		if recovered == nil {
			recovered = map[string]string{}
			for _, kv := range desktopChildEnvWith(p) {
				if k, v, ok := strings.Cut(kv, "="); ok {
					recovered[k] = v
				}
			}
		}
		return recovered[key]
	}
}

// desktopGetenv is the default getenv seam for the screenshot
// and ground tools: raw env first, socket-evidence recovery
// second, resolved per call.
func desktopGetenv(key string) string {
	return desktopGetenvWith(realLaunchSessionProbe())(key)
}
