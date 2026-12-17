package errlog

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func writeEntryLine(t *testing.T, path, msg string) {
	t.Helper()
	raw, err := json.Marshal(Entry{Time: time.Unix(1700000000, 0).UTC(), Level: "error", Component: "probe", Message: msg})
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write(append(raw, '\n')); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func readTailPrompt(t *testing.T, dir string, n int) []Entry {
	t.Helper()
	type res struct {
		entries []Entry
		err     error
	}
	ch := make(chan res, 1)
	go func() {
		entries, err := ReadTail(dir, n, Filter{})
		ch <- res{entries, err}
	}()
	select {
	case r := <-ch:
		if r.err != nil {
			t.Fatalf("ReadTail: %v", r.err)
		}
		return r.entries
	case <-time.After(5 * time.Second):
		t.Fatal("ReadTail blocked >5s (FIFO open?)")
		return nil
	}
}

// A FIFO planted at errors.log (or a rotated sibling) must not
// block `orion errors` / stats forever: the writer already
// refuses non-regular files (O_NOFOLLOW + regular check), the
// reader must match and skip it like a missing file.
func TestReadTailFIFOAndSymlinkSkipped256(t *testing.T) {
	dir := t.TempDir()
	if err := syscall.Mkfifo(Path(dir), 0o600); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	if got := readTailPrompt(t, dir, 10); len(got) != 0 {
		t.Fatalf("FIFO errors.log: got %v, want empty", got)
	}

	dir2 := t.TempDir()
	writeEntryLine(t, Path(dir2), "current-entry")
	if err := syscall.Mkfifo(Path(dir2)+".1", 0o600); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	got := readTailPrompt(t, dir2, 10)
	if len(got) != 1 || got[0].Message != "current-entry" {
		t.Fatalf("FIFO rotated sibling: got %+v, want only current-entry", got)
	}

	dir3 := t.TempDir()
	target := filepath.Join(dir3, "elsewhere.log")
	writeEntryLine(t, target, "symlinked-entry")
	if err := os.Symlink(target, Path(dir3)); err != nil {
		t.Skipf("symlink: %v", err)
	}
	if got := readTailPrompt(t, dir3, 10); len(got) != 0 {
		t.Fatalf("symlink errors.log: got %v, want empty (writer refuses symlinks too)", got)
	}
}

// A planted oversized log must not be scanned whole: rotation
// bounds a legit file to MaxBytes (5 MiB default), so the reader
// scans only a tail window and still returns the newest entries.
func TestReadTailOversizedScansTailWindowOnly256(t *testing.T) {
	dir := t.TempDir()
	writeEntryLine(t, Path(dir), "old-entry")
	f, err := os.OpenFile(Path(dir), os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	pad := strings.Repeat("x", 64<<10) + "\n"
	for i := 0; i < 272; i++ { // >16 MiB window of malformed lines
		if _, err := f.WriteString(pad); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	writeEntryLine(t, Path(dir), "new-entry")

	got := readTailPrompt(t, dir, 10)
	if len(got) != 1 || got[0].Message != "new-entry" {
		t.Fatalf("oversized log: got %+v, want only new-entry from tail window", got)
	}
}

// Innocent legs byte-identical: rotated order (oldest first),
// exact messages, missing file empty.
func TestReadTailInnocentRotatedOrder256(t *testing.T) {
	dir := t.TempDir()
	writeEntryLine(t, Path(dir)+".1", "rotated-entry")
	writeEntryLine(t, Path(dir), "current-entry")
	got := readTailPrompt(t, dir, 10)
	if len(got) != 2 || got[0].Message != "rotated-entry" || got[1].Message != "current-entry" {
		t.Fatalf("rotated order: got %+v", got)
	}
	if got := readTailPrompt(t, t.TempDir(), 10); len(got) != 0 {
		t.Fatalf("missing: got %v, want empty", got)
	}
}
