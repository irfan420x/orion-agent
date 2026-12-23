package tools

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// browserpath1230: a browser binary installed only in
// ~/.local/bin must resolve under a daemon PATH without it
// (path1216 shape), and the browser child PATH must carry it.
func TestBrowserPath1230LocalBin(t *testing.T) {
	home := t.TempDir()
	bin := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	fake := filepath.Join(bin, "fake-chrome1230")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("PATH", "/usr/bin:/bin")

	got, err := resolveBrowserBinary("fake-chrome1230")
	if err != nil {
		t.Fatalf("resolveBrowserBinary: %v", err)
	}
	if got != fake {
		t.Fatalf("resolved %q, want %q", got, fake)
	}
	found := false
	for _, kv := range browserChildEnv() {
		if v, ok := strings.CutPrefix(kv, "PATH="); ok {
			for _, dir := range filepath.SplitList(v) {
				if dir == bin {
					found = true
				}
			}
		}
	}
	if !found {
		t.Fatalf("browserChildEnv PATH lacks %q", bin)
	}
}
