package tools

// statecap33 r282: the default launch readFile seam was plain
// os.ReadFile — a FIFO *.desktop in a user applications dir
// blocked findDesktopEntries/defaultHandler forever, and a huge
// or /dev/zero-symlinked .desktop loaded unbounded. The seam now
// uses readRegularFileBounded (non-blocking, regular-only, cap),
// preserving symlink-to-regular semantics.

import (
	"bytes"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func readWithTimeout(t *testing.T, lt *launchTool, path string) ([]byte, error) {
	t.Helper()
	type res struct {
		data []byte
		err  error
	}
	ch := make(chan res, 1)
	go func() {
		data, err := lt.readFile(path)
		ch <- res{data, err}
	}()
	select {
	case r := <-ch:
		return r.data, r.err
	case <-time.After(3 * time.Second):
		t.Fatalf("readFile(%q) blocked >3s", path)
		return nil, nil
	}
}

func TestStatecap33DesktopFIFORefusedPromptly(t *testing.T) {
	dir := t.TempDir()
	fifo := filepath.Join(dir, "evil.desktop")
	if err := syscall.Mkfifo(fifo, 0o644); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	lt := newLaunchTool()
	if _, err := readWithTimeout(t, lt, fifo); err == nil {
		t.Fatal("FIFO .desktop read succeeded, want refusal")
	}
}

func TestStatecap33DesktopOverCapRefused(t *testing.T) {
	dir := t.TempDir()
	big := filepath.Join(dir, "big.desktop")
	if err := os.WriteFile(big, bytes.Repeat([]byte("x"), (1<<20)+1), 0o644); err != nil {
		t.Fatal(err)
	}
	lt := newLaunchTool()
	if _, err := readWithTimeout(t, lt, big); err == nil {
		t.Fatal("over-cap .desktop read succeeded, want refusal")
	}
}

func TestStatecap33DesktopSymlinkInnocentByteIdentical(t *testing.T) {
	dir := t.TempDir()
	content := []byte("[Desktop Entry]\nType=Application\nName=Innocent\nExec=/bin/true\n")
	real := filepath.Join(dir, "real.desktop")
	if err := os.WriteFile(real, content, 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.desktop")
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("symlink: %v", err)
	}
	lt := newLaunchTool()
	for _, p := range []string{real, link} {
		got, err := readWithTimeout(t, lt, p)
		if err != nil {
			t.Fatalf("readFile(%q): %v", p, err)
		}
		if !bytes.Equal(got, content) {
			t.Fatalf("readFile(%q) = %q, want byte-identical %q", p, got, content)
		}
	}
}

func TestStatecap33FindDesktopEntriesSkipsFIFOPlant(t *testing.T) {
	dataHome := t.TempDir()
	apps := filepath.Join(dataHome, "applications")
	if err := os.MkdirAll(apps, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(apps, "aaa-evil.desktop"), 0o644); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	good := "[Desktop Entry]\nType=Application\nName=Sc33Good\nExec=/bin/true\n"
	if err := os.WriteFile(filepath.Join(apps, "sc33good.desktop"), []byte(good), 0o644); err != nil {
		t.Fatal(err)
	}
	lt := newLaunchTool()
	lt.getenv = func(k string) string {
		switch k {
		case "XDG_DATA_HOME":
			return dataHome
		case "XDG_DATA_DIRS":
			return filepath.Join(dataHome, "none")
		}
		return ""
	}
	done := make(chan []launchDesktopEntry, 1)
	go func() { done <- lt.findDesktopEntries("sc33good") }()
	select {
	case entries := <-done:
		if len(entries) != 1 || entries[0].Name != "Sc33Good" {
			t.Fatalf("entries = %+v, want the one real entry", entries)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("findDesktopEntries blocked >5s on FIFO plant")
	}
}
