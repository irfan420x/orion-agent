package memory

// statecap16 r264: bounded reads for internal/memory state files.
// Plain os.ReadFile blocked forever on a FIFO at the state path
// and loaded an arbitrarily large file whole. Over-cap and
// non-regular files must be refused (never truncated), mapping
// onto each loader's existing unreadable/malformed leg; missing,
// valid and symlink-to-regular semantics are pinned unchanged.

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// sc16NoHang runs fn and fails if it does not return promptly
// (a FIFO read on the old code blocks forever).
func sc16NoHang(t *testing.T, what string, fn func() error) error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- fn() }()
	select {
	case err := <-done:
		return err
	case <-time.After(5 * time.Second):
		t.Fatalf("%s blocked >5s (FIFO read not refused)", what)
		return nil
	}
}

func sc16FIFO(t *testing.T, path string) {
	t.Helper()
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatalf("Mkfifo %q: %v", path, err)
	}
}

func sc16Write(t *testing.T, path string, size int) {
	t.Helper()
	if err := os.WriteFile(path, []byte(strings.Repeat("x", size)), 0o600); err != nil {
		t.Fatalf("WriteFile %q: %v", path, err)
	}
}

func TestStatecap16FileStoreOverCapRefused(t *testing.T) {
	dir := t.TempDir()
	sc16Write(t, filepath.Join(dir, memoryFileName), (16<<20)+1)
	_, err := NewFileStore(dir)
	if err == nil || !strings.Contains(err.Error(), "byte cap") {
		t.Fatalf("over-cap memory.json: err=%v, want byte-cap refusal", err)
	}
}

func TestStatecap16FileStoreFIFORefused(t *testing.T) {
	dir := t.TempDir()
	sc16FIFO(t, filepath.Join(dir, memoryFileName))
	err := sc16NoHang(t, "NewFileStore FIFO", func() error {
		_, err := NewFileStore(dir)
		return err
	})
	if err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Fatalf("FIFO memory.json: err=%v, want non-regular refusal", err)
	}
}

func TestStatecap16FileStoreMissingAndSymlinkPinned(t *testing.T) {
	dir := t.TempDir()
	if _, err := NewFileStore(dir); err != nil {
		t.Fatalf("missing memory.json must open empty: %v", err)
	}
	real := filepath.Join(dir, "real.json")
	if err := os.WriteFile(real, []byte(`{"version":1,"facts":[],"messages":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, filepath.Join(dir, memoryFileName)); err != nil {
		t.Fatal(err)
	}
	if _, err := NewFileStore(dir); err != nil {
		t.Fatalf("symlink-to-regular memory.json must load: %v", err)
	}
}

func TestStatecap16SessionReadOverCapAndFIFORefused(t *testing.T) {
	dir := t.TempDir()
	log, err := NewSessionLog(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := log.Read(); err != nil || got != "" {
		t.Fatalf("missing session log: got=%q err=%v, want empty/nil", got, err)
	}
	sc16Write(t, log.path, (1<<20)+1)
	if _, err := log.Read(); err == nil || !strings.Contains(err.Error(), "byte cap") {
		t.Fatalf("over-cap session log Read: err=%v, want byte-cap refusal", err)
	}
	if err := os.Remove(log.path); err != nil {
		t.Fatal(err)
	}
	sc16FIFO(t, log.path)
	err = sc16NoHang(t, "SessionLog.Read FIFO", func() error {
		_, err := log.Read()
		return err
	})
	if err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Fatalf("FIFO session log Read: err=%v, want non-regular refusal", err)
	}
}

func TestStatecap16SessionAppendOverCapRefusedUntouched(t *testing.T) {
	dir := t.TempDir()
	log, err := NewSessionLog(dir)
	if err != nil {
		t.Fatal(err)
	}
	sc16Write(t, log.path, (1<<20)+1)
	if err := log.Append("new entry"); err == nil || !strings.Contains(err.Error(), "byte cap") {
		t.Fatalf("Append over over-cap log: err=%v, want byte-cap refusal", err)
	}
	info, err := os.Stat(log.path)
	if err != nil || info.Size() != (1<<20)+1 {
		t.Fatalf("over-cap log must be untouched: size=%v err=%v", info, err)
	}
	// Trim-repair pin: oversize-but-under-cap existing content is
	// still trimmed to MaxSessionMemoryBytes on append.
	sc16Write(t, log.path, 128<<10)
	if err := log.Append("new entry"); err != nil {
		t.Fatalf("Append over 128KiB log must trim-repair: %v", err)
	}
	got, err := log.Read()
	if err != nil || len(got) > MaxSessionMemoryBytes || !strings.Contains(got, "new entry") {
		t.Fatalf("after trim-repair: len=%d err=%v", len(got), err)
	}
}

func TestStatecap16TypedLoadOverCapRefused(t *testing.T) {
	dir := t.TempDir()
	s := mustTypedStore(t, dir)
	if _, found, err := s.Load("nope"); err != nil || found {
		t.Fatalf("missing typed memory: found=%v err=%v, want false/nil", found, err)
	}
	sc16Write(t, filepath.Join(s.memoriesDir, "big.md"), (1<<20)+1)
	_, _, err := s.Load("big")
	if err == nil || !strings.Contains(err.Error(), "byte cap") {
		t.Fatalf("over-cap typed Load: err=%v, want byte-cap refusal", err)
	}
}

func TestStatecap16TypedListFIFORefused(t *testing.T) {
	dir := t.TempDir()
	s := mustTypedStore(t, dir)
	sc16FIFO(t, filepath.Join(s.memoriesDir, "pipe.md"))
	err := sc16NoHang(t, "TypedStore.List FIFO", func() error {
		_, err := s.List()
		return err
	})
	if err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Fatalf("FIFO typed List: err=%v, want non-regular refusal", err)
	}
}

func TestStatecap16TypedHeadersAndFootprintOverCapRefused(t *testing.T) {
	dir := t.TempDir()
	s := mustTypedStore(t, dir)
	sc16Write(t, filepath.Join(s.memoriesDir, "big.md"), (1<<20)+1)
	if _, err := s.Headers(); err == nil || !strings.Contains(err.Error(), "byte cap") {
		t.Fatalf("over-cap Headers: err=%v, want byte-cap refusal", err)
	}
	if _, err := s.Footprint(); err == nil || !strings.Contains(err.Error(), "byte cap") {
		t.Fatalf("over-cap Footprint: err=%v, want byte-cap refusal", err)
	}
}

func TestStatecap16TypedSymlinkPinned(t *testing.T) {
	dir := t.TempDir()
	s := mustTypedStore(t, dir)
	m := TypedMemory{Name: "Linked", Description: "d", Type: TypeUser, Body: "body text"}
	data, err := MarshalTypedMemory(m)
	if err != nil {
		t.Fatal(err)
	}
	real := filepath.Join(dir, "real.md")
	if err := os.WriteFile(real, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, filepath.Join(s.memoriesDir, "linked.md")); err != nil {
		t.Fatal(err)
	}
	got, found, err := s.Load("linked")
	if err != nil || !found || got.Name != "Linked" {
		t.Fatalf("symlink typed Load: got=%+v found=%v err=%v", got, found, err)
	}
}

func TestStatecap16BackfillSessionFIFOCountedMalformed(t *testing.T) {
	dir := t.TempDir()
	s := mustTypedStore(t, dir)
	pipe := filepath.Join(dir, "session-memory.md")
	sc16FIFO(t, pipe)
	var rep BackfillReport
	err := sc16NoHang(t, "Backfill FIFO session path", func() error {
		var err error
		rep, err = s.Backfill(BackfillOptions{SessionPaths: []string{pipe}})
		return err
	})
	if err != nil {
		t.Fatalf("Backfill must not fail on unreadable session log: %v", err)
	}
	if rep.Malformed < 1 {
		t.Fatalf("FIFO session log must count malformed: %+v", rep)
	}
}

func TestStatecap16BackfillIndexOverCapCountedMalformed(t *testing.T) {
	dir := t.TempDir()
	s := mustTypedStore(t, dir)
	sc16Write(t, filepath.Join(s.memoriesDir, "big.md"), (1<<20)+1)
	rep, err := s.Backfill(BackfillOptions{})
	if err != nil {
		t.Fatalf("Backfill over-cap existing file: %v", err)
	}
	if rep.Malformed < 1 {
		t.Fatalf("over-cap existing typed file must count malformed: %+v", rep)
	}
}
