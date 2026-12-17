package app

// statecap18 r266: bounded transcript read in readTranscriptTurns.
// Plain os.ReadFile blocked forever on a FIFO at sessions/<id>.jsonl
// and loaded an arbitrarily large transcript whole. Over-cap and
// non-regular must be refused (never truncated), mapping onto the
// existing error leg (log, watermark kept, file untouched); missing,
// valid and symlink-to-regular semantics pinned unchanged.

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func sc18TranscriptPath(root, id string) string {
	return filepath.Join(root, "sessions", id+".jsonl")
}

func sc18Setup(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "sessions"), 0o700); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestStatecap18TranscriptOverCapRefused(t *testing.T) {
	root := sc18Setup(t)
	if err := os.WriteFile(sc18TranscriptPath(root, "big"),
		[]byte(strings.Repeat("x", (64<<20)+1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readTranscriptTurns(root, "big"); err == nil ||
		!strings.Contains(err.Error(), "byte cap") {
		t.Fatalf("over-cap transcript: err=%v, want byte-cap refusal", err)
	}
}

func TestStatecap18TranscriptFIFORefused(t *testing.T) {
	root := sc18Setup(t)
	if err := syscall.Mkfifo(sc18TranscriptPath(root, "pipe"), 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := readTranscriptTurns(root, "pipe"); done <- err }()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "not a regular file") {
			t.Fatalf("FIFO transcript: err=%v, want non-regular refusal", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("readTranscriptTurns blocked >5s on FIFO transcript")
	}
}

func TestStatecap18TranscriptMissingValidSymlinkPinned(t *testing.T) {
	root := sc18Setup(t)
	if _, err := readTranscriptTurns(root, "nope"); !os.IsNotExist(err) {
		t.Fatalf("missing transcript: err=%v, want IsNotExist", err)
	}
	line := `{"seq":1,"kind":"message","message":{"role":"user","content":"hi"}}` + "\n"
	real := filepath.Join(root, "real.jsonl")
	if err := os.WriteFile(real, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, sc18TranscriptPath(root, "linked")); err != nil {
		t.Fatal(err)
	}
	turns, err := readTranscriptTurns(root, "linked")
	if err != nil || len(turns) != 1 || turns[0].Content != "hi" {
		t.Fatalf("symlinked valid transcript must load: turns=%v err=%v", turns, err)
	}
}
