package sandbox

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
)

// secexec1256: fileExists (the seccomp-launcher presence check)
// was Stat && !IsDir, so a non-executable regular file, FIFO or
// device counted as a usable launcher. Two legs broke:
// findSeccompLauncher's next-to-exe leg returned such a file,
// shadowing a usable PATH launcher so the probe failed and
// setupSeccomp refused/degraded although the filter could run;
// and prepareBwrap bound+exec'd a stale non-executable staged
// launcher unconditionally, so the command exec failed instead
// of running unfiltered under DisableSeccomp/AllowWithoutSeccomp.
// The legit staged copy is always chmod 0o755 regular
// (installSeccompLauncher), so executable-regular only
// (pspath1255 class standard) loses nothing.
func TestSeccompLauncherExecRegular1256(t *testing.T) {
	dir := t.TempDir()
	execFake := filepath.Join(dir, "orion-seccomp-exec")
	if err := os.WriteFile(execFake, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	nonExec := filepath.Join(dir, "orion-seccomp-nonexec")
	if err := os.WriteFile(nonExec, []byte("not a binary"), 0o644); err != nil {
		t.Fatal(err)
	}
	subDir := filepath.Join(dir, "orion-seccomp-dir")
	if err := os.Mkdir(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	fifo := filepath.Join(dir, "orion-seccomp-fifo")
	if err := syscall.Mkfifo(fifo, 0o644); err != nil {
		t.Fatal(err)
	}

	if !fileExists(execFake) {
		t.Errorf("fileExists(executable regular) = false, want true")
	}
	for _, p := range []string{nonExec, subDir, fifo, filepath.Join(dir, "missing")} {
		if fileExists(p) {
			t.Errorf("fileExists(%s) = true, want false (not an executable regular file)", filepath.Base(p))
		}
	}

	// PATH leg pin: a relative PATH entry (cwd-planted launcher,
	// ErrDot shape) never resolves, even when executable.
	relDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(relDir, launcherName), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(relDir)
	t.Setenv(SeccompLauncherEnv, "")
	t.Setenv("PATH", ".")
	if got := (Config{}).findSeccompLauncher(); got != "" && !filepath.IsAbs(got) {
		t.Errorf("findSeccompLauncher relative PATH = %q, want \"\" or absolute", got)
	}

	// Wiring pin: prepareBwrap must not bind/exec a stale
	// non-executable staged launcher, and must still exec an
	// executable staged one.
	if _, err := findBwrap(); err != nil {
		t.Skipf("bwrap unavailable: %v", err)
	}
	root := t.TempDir()
	newRoot := filepath.Join(root, ".orion-root")
	if err := os.MkdirAll(newRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	staged := filepath.Join(newRoot, launcherName)
	if err := os.WriteFile(staged, []byte("stale"), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("/bin/sh", "-c", "true")
	if err := (Config{}).prepareBwrap(cmd, "true", root, newRoot); err != nil {
		t.Fatalf("prepareBwrap with stale non-exec staged launcher: %v", err)
	}
	if slices.Contains(cmd.Args, "/"+launcherName) {
		t.Errorf("prepareBwrap execs stale non-executable staged launcher: %v", cmd.Args)
	}
	if err := os.Chmod(staged, 0o755); err != nil {
		t.Fatal(err)
	}
	cmd = exec.Command("/bin/sh", "-c", "true")
	if err := (Config{}).prepareBwrap(cmd, "true", root, newRoot); err != nil {
		t.Fatalf("prepareBwrap with executable staged launcher: %v", err)
	}
	if !slices.Contains(cmd.Args, "/"+launcherName) {
		t.Errorf("prepareBwrap dropped executable staged launcher: %v", cmd.Args)
	}
}
