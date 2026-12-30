//go:build !windows

// Command orion-seccomp is the sandbox's seccomp helper. It installs
// the Orion seccomp filter on itself (see
// internal/sandbox/seccomp.go) and then execs its arguments: the
// filter persists across execve, so the command it execs runs under
// the filter.
//
// It is exec'd by the sandbox wrapper after the chroot, as:
//
//	orion-seccomp /bin/sh -c 'cd /work || exit 126; exec /bin/sh -c "$1"' _ "<command>"
//
// The exact single argument `version` is the one exception: it
// prints `orion-seccomp <version.String()>` and exits 0 without
// installing the filter, so install.sh can bind the helper's
// ldflags provenance the same way it binds orion/oriond
// (secver831 — built with the same LDFLAGS but previously
// unbound, a stale helper installed green). Callers always pass
// a real command path (/bin/sh, /bin/true), and `version` with
// extra arguments keeps exec semantics, so the handler cannot
// collide with a confined command.
//
// Build it statically (CGO_ENABLED=0) and install it next to the
// orion/oriond binaries; the sandbox discovers it there (see
// Config.findSeccompLauncher). If the filter cannot be installed —
// unsupported architecture, kernel without seccomp — it exits 126
// and the command does not run: a half-filtered sandbox is worse
// than a loud failure.
package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/irfan/orion/internal/sandbox"
	"github.com/irfan/orion/internal/version"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "orion-seccomp: usage: orion-seccomp <command> [args...]")
		os.Exit(2)
	}
	if len(os.Args) == 2 && os.Args[1] == "version" {
		fmt.Printf("orion-seccomp %s\n", version.String())
		return
	}
	if err := sandbox.InstallSeccompFilter(); err != nil {
		fmt.Fprintf(os.Stderr, "orion-seccomp: %v\n", err)
		os.Exit(126)
	}
	path, err := resolveCommand1259(os.Args[1])
	if err != nil {
		fmt.Fprintf(os.Stderr, "orion-seccomp: %v\n", err)
		os.Exit(127)
	}
	if err := syscall.Exec(path, os.Args[1:], os.Environ()); err != nil {
		fmt.Fprintf(os.Stderr, "orion-seccomp: exec %s: %v\n", path, err)
		os.Exit(127)
	}
}

// resolveCommand1259 resolves the command to exec under the
// filter. A slash name keeps exec.LookPath semantics: an
// explicit path is the caller's choice and nothing shadows it
// (the sandbox wrapper and probe pass /bin/sh, /bin/true). A
// bare name scans PATH in order and the first executable
// REGULAR file wins (launchfifo1259, fifoexec1257 shape):
// exec.LookPath's findExecutable rejects only directories, so
// an exec-bit FIFO/device/socket in an early PATH dir passed
// and shadowed the real command later in PATH, and the exec
// then failed although a usable binary existed. Stat follows
// symlinks, so a symlink to a regular binary still resolves.
// Empty and relative PATH entries are skipped — no implicit or
// explicit working-directory lookup (relpath1238 shape).
func resolveCommand1259(name string) (string, error) {
	if strings.ContainsRune(name, '/') {
		return exec.LookPath(name)
	}
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if !filepath.IsAbs(dir) {
			continue
		}
		candidate := filepath.Join(dir, name)
		if fi, err := os.Stat(candidate); err == nil && fi.Mode().IsRegular() && fi.Mode().Perm()&0o111 != 0 {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("exec: %q: %w", name, exec.ErrNotFound)
}
