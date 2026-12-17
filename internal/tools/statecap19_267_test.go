package tools

// statecap19 r267: bounded reads at browser DevToolsActivePort
// poll, ground installEmbeddedHelper compare, TTS WAV normalize.
// FIFO/over-cap refuse into each site's existing leg; valid and
// identical-file semantics pinned.

import (
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func sc19NoHang(t *testing.T, what string, fn func()) {
	t.Helper()
	done := make(chan struct{}, 1)
	go func() { fn(); done <- struct{}{} }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatalf("%s blocked >5s", what)
	}
}

func TestStatecap19BrowserPortFIFODeadline(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "fake-chromium")
	body := "#!/bin/sh\n" +
		"for a in \"$@\"; do case \"$a\" in --user-data-dir=*) d=${a#--user-data-dir=};; esac; done\n" +
		"mkfifo \"$d/DevToolsActivePort\"\n" +
		"sleep 10\n"
	if err := os.WriteFile(script, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	old := browserLaunchTimeout
	browserLaunchTimeout = 800 * time.Millisecond
	t.Cleanup(func() { browserLaunchTimeout = old })
	var err error
	sc19NoHang(t, "launchBrowser FIFO port file", func() {
		_, err = launchBrowser(context.Background(), script, dir, false)
	})
	if err == nil {
		t.Fatal("FIFO DevToolsActivePort must fail at deadline, not launch")
	}
}

func TestStatecap19GroundHelperFIFOReplaced(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, ".orion")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(dir, "helper.py"), 0o600); err != nil {
		t.Fatal(err)
	}
	var path string
	var err error
	sc19NoHang(t, "installEmbeddedHelper FIFO", func() {
		path, err = installEmbeddedHelper(
			func() (string, error) { return home, nil },
			"helper.py", "# helper source\n")
	})
	if err != nil {
		t.Fatalf("FIFO helper must be replaced by install: %v", err)
	}
	raw, rerr := os.ReadFile(path)
	if rerr != nil || string(raw) != "# helper source\n" {
		t.Fatalf("installed helper = %q, %v", raw, rerr)
	}
}

func TestStatecap19GroundHelperOversizeAndIdenticalPinned(t *testing.T) {
	home := t.TempDir()
	homeFn := func() (string, error) { return home, nil }
	path, err := installEmbeddedHelper(homeFn, "helper.py", "# v1\n")
	if err != nil {
		t.Fatal(err)
	}
	// Identical: untouched (same inode mtime content).
	before, _ := os.Stat(path)
	path2, err := installEmbeddedHelper(homeFn, "helper.py", "# v1\n")
	if err != nil || path2 != path {
		t.Fatalf("identical reinstall: %q %v", path2, err)
	}
	after, _ := os.Stat(path)
	if !after.ModTime().Equal(before.ModTime()) {
		t.Fatal("identical helper must be left untouched")
	}
	// Oversize existing file: replaced, not loaded whole.
	if err := os.WriteFile(path,
		[]byte(strings.Repeat("x", 1<<20)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := installEmbeddedHelper(homeFn, "helper.py", "# v1\n"); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(path)
	if string(raw) != "# v1\n" {
		t.Fatalf("oversize helper not replaced: %q", raw[:min(len(raw), 20)])
	}
}

func TestStatecap19TTSFIFORefused(t *testing.T) {
	path := filepath.Join(t.TempDir(), "out.wav")
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	var err error
	sc19NoHang(t, "normalizeWAVLoudness FIFO", func() {
		err = normalizeWAVLoudness(path)
	})
	if err == nil {
		t.Fatal("FIFO WAV must error (best-effort leg), not normalize")
	}
}

func TestStatecap19TTSOverCapRefused(t *testing.T) {
	path := filepath.Join(t.TempDir(), "big.wav")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write(testWAV()); err != nil {
		t.Fatal(err)
	}
	// Sparse-extend past the existing output cap; header stays a
	// valid quiet WAV, so pre-fix this loads whole and returns nil.
	if err := f.Truncate(maxTTSOutputBytes + 1); err != nil {
		t.Fatal(err)
	}
	f.Close()
	if err := normalizeWAVLoudness(path); err == nil {
		t.Fatal("over-cap WAV must be refused, not loaded whole")
	}
}

func TestStatecap19TTSValidQuietPinned(t *testing.T) {
	path := filepath.Join(t.TempDir(), "quiet.wav")
	wav := testWAV()
	// Quiet PCM16 samples (amplitude 100) past the 44-byte header.
	for i := 44; i+2 <= len(wav); i += 2 {
		binary.LittleEndian.PutUint16(wav[i:i+2], uint16(int16(100)))
	}
	if err := os.WriteFile(path, wav, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := normalizeWAVLoudness(path); err != nil {
		t.Fatalf("valid quiet WAV must normalize: %v", err)
	}
	raw, _ := os.ReadFile(path)
	if len(raw) != len(wav) {
		t.Fatalf("size changed: %d != %d", len(raw), len(wav))
	}
	if got := int16(binary.LittleEndian.Uint16(raw[44:46])); got <= 100 {
		t.Fatalf("quiet WAV not gained: sample=%d", got)
	}
}
