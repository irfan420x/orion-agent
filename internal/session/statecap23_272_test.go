package session

// statecap23 r272: transcript Open (O_RDWR|O_CREATE|O_APPEND +
// flock) must refuse a symlinked/FIFO transcript path — a symlink
// redirected flock AND every append outside the sessions dir; a
// FIFO hung scanLocked's os.Open forever.

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

const statecap23ID = "20261217-183200-deadbeef"

func TestStatecap23TranscriptSymlinkRefused(t *testing.T) {
	root := t.TempDir()
	dir := SessionsDir(root)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(root, "elsewhere")
	if err := os.WriteFile(target, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(dir, statecap23ID+".jsonl")); err != nil {
		t.Fatal(err)
	}
	tr, err := Open(root, statecap23ID)
	if err == nil {
		_ = tr.Close()
		t.Fatal("symlinked transcript opened through, want refusal")
	}
	if info, serr := os.Stat(target); serr != nil || info.Size() != 0 {
		t.Fatalf("target touched: size/err = %v/%v", info, serr)
	}
}

func TestStatecap23TranscriptFIFORefused(t *testing.T) {
	root := t.TempDir()
	dir := SessionsDir(root)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(dir, statecap23ID+".jsonl"), 0o600); err != nil {
		t.Fatal(err)
	}
	type res struct {
		tr  *Transcript
		err error
	}
	ch := make(chan res, 1)
	go func() {
		tr, err := Open(root, statecap23ID)
		ch <- res{tr, err}
	}()
	select {
	case r := <-ch:
		if r.err == nil {
			_ = r.tr.Close()
			t.Fatal("FIFO transcript opened, want refusal")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Open hung on FIFO transcript (scanLocked os.Open block)")
	}
}
