package tools

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// hookffpath1231: launchFirefoxReal must resolve a firefox
// installed only in ~/.local/bin under a daemon PATH without it
// (path1216/browserpath1230 shape), not report "no firefox or
// firefox-esr binary in PATH" while shell_exec finds it.
func TestFirefoxPath1231LocalBin(t *testing.T) {
	home := t.TempDir()
	bin := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	fake := filepath.Join(bin, "firefox")
	script := "#!/bin/sh\nprintf '%s' \"$*\" > \"$HOME/ff1231-marker\"\n"
	if err := os.WriteFile(fake, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("PATH", "/usr/bin:/bin")

	if err := launchFirefoxReal(context.Background(), 9222); err != nil {
		t.Fatalf("launchFirefoxReal: %v", err)
	}
	marker := filepath.Join(home, "ff1231-marker")
	deadline := time.Now().Add(5 * time.Second)
	for {
		data, err := os.ReadFile(marker)
		if err == nil {
			if got := string(data); got != "--remote-debugging-port 9222" {
				t.Fatalf("fake firefox argv = %q, want debugging port only", got)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("fake firefox in ~/.local/bin never ran: %v", err)
		}
		time.Sleep(50 * time.Millisecond)
	}
}
