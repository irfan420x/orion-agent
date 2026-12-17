package tools

// r322 lane A browser-launchexit322: launchBrowser must fail fast
// when Chromium exits before opening DevToolsActivePort, instead
// of polling the full browserLaunchTimeout. Innocent launch
// (port file appears, process alive) pinned unchanged.

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func launchexit322Script(t *testing.T, body string) (string, string) {
	t.Helper()
	dir := t.TempDir()
	script := filepath.Join(dir, "fake-chromium")
	if err := os.WriteFile(script, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	return script, dir
}

func TestBrowserLaunchExit322FailsFast(t *testing.T) {
	script, dir := launchexit322Script(t,
		"#!/bin/sh\necho 'libnss3.so: cannot open shared object' >&2\nexit 3\n")
	old := browserLaunchTimeout
	browserLaunchTimeout = 10 * time.Second
	t.Cleanup(func() { browserLaunchTimeout = old })

	start := time.Now()
	_, err := launchBrowser(context.Background(), script, dir, false)
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("instant-exit browser must fail launch")
	}
	if elapsed > 3*time.Second {
		t.Fatalf("launch took %s after instant exit; want fail-fast, not full %s poll",
			elapsed, browserLaunchTimeout)
	}
	for _, want := range []string{"exited", "exit status 3", "libnss3.so"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error %q missing %q", err, want)
		}
	}
}

func TestBrowserLaunchExit322InnocentLaunchPinned(t *testing.T) {
	script, dir := launchexit322Script(t, "#!/bin/sh\n"+
		"for a in \"$@\"; do case \"$a\" in --user-data-dir=*) d=${a#--user-data-dir=};; esac; done\n"+
		"printf '9229\\n/devtools/browser/x\\n' > \"$d/DevToolsActivePort\"\n"+
		"sleep 10\n")
	proc, err := launchBrowser(context.Background(), script, dir, false)
	if err != nil {
		t.Fatalf("innocent launch: %v", err)
	}
	if proc.port != 9229 {
		t.Fatalf("port = %d, want 9229", proc.port)
	}
	done := make(chan struct{}, 1)
	go func() { _ = proc.close(); done <- struct{}{} }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("close() blocked >5s (double-Wait?)")
	}
	// Idempotent close stays a no-op.
	if err := proc.close(); err != nil {
		t.Fatalf("second close: %v", err)
	}
}
