package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// findGo returns a go toolchain binary: GOROOT's first (the same
// one the tests were built with), then PATH, then the per-user
// install this VM is known to use. It skips the test when none is
// found instead of failing a checkout that simply has no toolchain.
func findGo(t *testing.T) string {
	t.Helper()
	if goBin := filepath.Join(runtime.GOROOT(), "bin", "go"); fileExists(goBin) {
		return goBin
	}
	if goBin, err := exec.LookPath("go"); err == nil {
		return goBin
	}
	if home, err := os.UserHomeDir(); err == nil {
		if goBin := filepath.Join(home, "go1.27.4", "bin", "go"); fileExists(goBin) {
			return goBin
		}
	}
	t.Skip("no go toolchain found (GOROOT, PATH, ~/go1.27.4/bin/go)")
	return ""
}

func fileExists(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && !fi.IsDir()
}

// repoRoot walks up from this file until it finds go.mod.
func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	root := filepath.Dir(file)
	for {
		if _, err := os.Stat(filepath.Join(root, "go.mod")); err == nil {
			return root
		}
		parent := filepath.Dir(root)
		if parent == root {
			t.Fatalf("could not find repo root (go.mod) above %s", file)
		}
		root = parent
	}
}

// TestLauncherBuildsFromSource proves the orion-seccomp launcher
// builds from source with the exact flags `make build` uses
// (CGO_ENABLED=0, -trimpath) and that the built binary works: no
// arguments is a usage error, and /bin/true runs under the
// installed filter. A fresh `make build` must produce a working
// launcher, because code_exec/MCP confinement is always on and
// an opted-in shell_exec sandbox fails closed without it.
func TestLauncherBuildsFromSource(t *testing.T) {
	goBin := findGo(t)
	root := repoRoot(t)
	dir := t.TempDir()
	out := filepath.Join(dir, "orion-seccomp")
	cmd := exec.Command(goBin, "build", "-trimpath", "-o", out, "./internal/sandbox/cmd/launcher")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	if err := cmd.Run(); err != nil {
		t.Fatalf("build orion-seccomp: %v\n%s", err, buf.String())
	}
	if fi, err := os.Stat(out); err != nil || fi.IsDir() || fi.Mode().Perm()&0o111 == 0 {
		t.Fatalf("built launcher %s is not an executable file: %v", out, err)
	}

	noArgs := exec.Command(out)
	if err := noArgs.Run(); err == nil {
		t.Fatal("launcher with no arguments: want a usage error, got exit 0")
	} else if exitErr, ok := err.(*exec.ExitError); !ok || exitErr.ExitCode() != 2 {
		t.Fatalf("launcher with no arguments: want exit code 2, got %v", err)
	}

	trueCmd := exec.Command(out, "/bin/true")
	trueCmd.Env = []string{"PATH=/usr/bin:/bin"}
	if out, err := trueCmd.CombinedOutput(); err != nil {
		t.Fatalf("launcher /bin/true: want exit 0 (filter installs), got %v: %s", err, strings.TrimSpace(string(out)))
	}
}

// TestLauncherVersionCommand pins the secver831 contract: the
// exact single argument `version` prints one
// `orion-seccomp <version.String()>` line and exits 0, so
// install.sh can bind the helper's ldflags provenance the same
// way it binds orion/oriond (instdsan829 residual: the helper
// was built with the same LDFLAGS but had no version command,
// so a stale/mismatched helper installed green). The build
// bakes fixed ldflags values and the expected line is a literal,
// so the test proves the -X values land and the format matches
// the install sanity parser (prog, version, commit/built
// tokens). `version` with extra arguments keeps exec semantics:
// it is a command name, not the version query — the sandbox
// wrapper and probe always pass a real command path
// (/bin/sh, /bin/true), so the exact single-arg handler cannot
// collide with them.
func TestLauncherVersionCommand(t *testing.T) {
	goBin := findGo(t)
	root := repoRoot(t)
	dir := t.TempDir()
	out := filepath.Join(dir, "orion-seccomp")
	ldflags := "-X github.com/irfan/orion/internal/version.Version=9.9.9-test" +
		" -X github.com/irfan/orion/internal/version.Commit=deadbee" +
		" -X github.com/irfan/orion/internal/version.BuildDate=2026-01-02T03:04:05Z"
	// -buildvcs=false: a checkout build stamps vcs.modified and
	// version.String() then inserts "dirty" — genuine, and the
	// install parser accepts it (dirty case in
	// install_ldprov813_test.go), but it would make the exact
	// expected line depend on tree state.
	cmd := exec.Command(goBin, "build", "-trimpath", "-buildvcs=false", "-ldflags", ldflags, "-o", out, "./internal/sandbox/cmd/launcher")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	if err := cmd.Run(); err != nil {
		t.Fatalf("build orion-seccomp: %v\n%s", err, buf.String())
	}

	verCmd := exec.Command(out, "version")
	verCmd.Env = []string{"PATH=/usr/bin:/bin"}
	got, err := verCmd.Output()
	if err != nil {
		t.Fatalf("launcher version: want exit 0, got %v", err)
	}
	want := "orion-seccomp 9.9.9-test commit deadbee built 2026-01-02T03:04:05Z\n"
	if string(got) != want {
		t.Fatalf("launcher version = %q, want %q", got, want)
	}

	// Extra arguments: still a command to exec, not the version
	// query. With an empty PATH there is no `version` binary, so
	// the exec path must fail 127 and print no version line.
	extraCmd := exec.Command(out, "version", "extra")
	extraCmd.Env = []string{"PATH=" + dir}
	extraOut, err := extraCmd.CombinedOutput()
	if err == nil {
		t.Fatalf("launcher version extra: want exec failure, got exit 0: %s", extraOut)
	} else if exitErr, ok := err.(*exec.ExitError); !ok || exitErr.ExitCode() != 127 {
		t.Fatalf("launcher version extra: want exit code 127, got %v: %s", err, extraOut)
	}
	if strings.Contains(string(extraOut), "9.9.9-test") {
		t.Fatalf("launcher version extra printed the version line: %s", extraOut)
	}
}
