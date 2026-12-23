package tools

// path1216 (round 1216, fresh-download FAIL on main d7de5322,
// 56649 tokens): user-installed tools live in ~/.local/bin
// (yt-dlp 2026.12.12 on the laptop), but a daemon started
// outside a login shell inherits a PATH without ~/.local/bin,
// and shell_exec passed that PATH verbatim through
// scrubEnvMode — bare `yt-dlp` exited 127 ("not found") four
// identical times. An interactive shell adds ~/.local/bin via
// profile; the daemon never does, so the tool must.
//
// ensureLocalBinPath1216 returns env with $HOME/.local/bin on
// PATH: prepended when absent (profile convention, user tools
// win), left in place when already present, duplicates of it
// removed, every other entry byte-identical and in order, and
// exactly one PATH entry in the result. An absent/empty PATH
// gets ~/.local/bin plus the standard system dirs (setting
// PATH to ~/.local/bin alone would break ls/cat/...). A
// missing or relative home leaves env unchanged — no guessed
// home, no cwd-relative PATH entry. It only ever adds the one
// directory; it cannot resurrect a scrubbed secret (the scrub
// runs first, this runs on its output).
//
// Sandbox note: sandbox Prepare overwrites PATH with its fixed
// in-sandbox value and HOME=/work (host ~/.local is not bound
// into the sandbox), so this leg serves the unsandboxed /
// full-access shell — the deployed posture (sandbox OFF).

import (
	"os"
	"path/filepath"
	"strings"
)

// shellEnv1216 is shell_exec's child environment: the scrubbed
// daemon env with ~/.local/bin guaranteed on PATH. Home comes
// from the scrubbed env's HOME, falling back to the daemon
// user's home when HOME was absent/scrubbed.
func shellEnv1216(env []string) []string {
	home := ""
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "HOME="); ok {
			home = v
			break
		}
	}
	if home == "" {
		if h, err := os.UserHomeDir(); err == nil {
			home = h
		}
	}
	return ensureLocalBinPath1216(env, home)
}

// LocalBinEnv is shellEnv1216 for child processes outside this
// package (mcppath1228: MCP server children) whose env is
// already scrubbed: ~/.local/bin guaranteed on PATH, so a
// user-installed server command (the uvx shape) resolves and
// its own children find user tools under a daemon PATH that
// lacks ~/.local/bin. Callers overlaying explicit operator
// entries apply this to the scrubbed base first, so an
// explicit PATH still wins.
func LocalBinEnv(env []string) []string { return shellEnv1216(env) }

// helperEnv1234 is the ground/screenshot helper child env
// (groundpath1234): the scrubbed daemon env (DBUS kept by
// name, r254) with discovered session vars filled (r549) and
// ~/.local/bin guaranteed on PATH (path1216). runHelperProcess
// and defaultExecCmd passed the daemon PATH verbatim, so a
// user-installed python3/backend only in ~/.local/bin was
// "not found" although shell_exec finds the same bare name.
// Scrub runs first — this cannot resurrect a secret.
func helperEnv1234() []string {
	return shellEnv1216(childEnv549(scrubEnvKeeping("DBUS_SESSION_BUS_ADDRESS")))
}

// helperLookPath1234 resolves name against helperEnv1234's
// PATH, not the daemon PATH exec.LookPath would use. It backs
// the ground (python3 probe) and screenshot (backend probe)
// lookPath seams so probe and exec agree. Slash names keep
// exec.LookPath semantics via lookPathInEnv1227.
func helperLookPath1234(name string) (string, error) {
	return lookPathInEnv1227(name, helperEnv1234())
}

func ensureLocalBinPath1216(env []string, home string) []string {
	if home == "" || !filepath.IsAbs(home) {
		return env
	}
	local := filepath.Join(home, ".local", "bin")
	out := make([]string, 0, len(env)+1)
	pathAt := -1
	pathVal := ""
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "PATH="); ok {
			if pathAt < 0 {
				pathAt = len(out)
				pathVal = v
				out = append(out, kv) // placeholder, rewritten below
			}
			// Later PATH entries drop: exactly one survives.
			continue
		}
		out = append(out, kv)
	}
	parts := []string{}
	seenLocal := false
	for _, p := range filepath.SplitList(pathVal) {
		if p == local {
			if seenLocal {
				continue
			}
			seenLocal = true
		}
		parts = append(parts, p)
	}
	switch {
	case len(parts) == 0:
		parts = []string{local, "/usr/local/bin", "/usr/bin", "/bin"}
	case !seenLocal:
		parts = append([]string{local}, parts...)
	}
	entry := "PATH=" + strings.Join(parts, string(filepath.ListSeparator))
	if pathAt < 0 {
		out = append(out, entry)
	} else {
		out[pathAt] = entry
	}
	return out
}
