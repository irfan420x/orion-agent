package session

// statecap25 r274: scanLocked/recordsLocked/statTranscript
// re-open the transcript by plain os.Open — a FIFO plant/swap
// blocks Records/List forever, a symlink swap breaks the
// identity Open() established (statecap23 O_NOFOLLOW+regular).
// Refuse non-regular/symlink into existing error legs (List
// skips the entry, as for any unreadable transcript).

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

const statecap25ID = "20261217-184500-deadbeef"

func statecap25SwapFIFO(t *testing.T, path string) {
	t.Helper()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestStatecap25ListFIFOSkipped(t *testing.T) {
	root := t.TempDir()
	dir := SessionsDir(root)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(dir, statecap25ID+".jsonl"), 0o600); err != nil {
		t.Fatal(err)
	}
	type res struct {
		infos []Info
		err   error
	}
	ch := make(chan res, 1)
	go func() { infos, err := List(root); ch <- res{infos, err} }()
	select {
	case r := <-ch:
		if r.err != nil || len(r.infos) != 0 {
			t.Fatalf("List FIFO: infos=%v err=%v, want skipped", r.infos, r.err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("List blocked on FIFO transcript")
	}
}

func TestStatecap25ListSymlinkSkippedRegularListed(t *testing.T) {
	root := t.TempDir()
	tr, err := Open(root, statecap25ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := tr.Close(); err != nil {
		t.Fatal(err)
	}
	// Regular transcript lists (sanity, semantics preserved).
	infos, err := List(root)
	if err != nil || len(infos) != 1 || infos[0].ID != statecap25ID {
		t.Fatalf("List regular: %+v err=%v", infos, err)
	}
	// Symlink to a regular file outside the sessions dir: the
	// identity Open() refuses must not list either.
	path := filepath.Join(SessionsDir(root), statecap25ID+".jsonl")
	target := filepath.Join(root, "elsewhere.jsonl")
	if err := os.Rename(path, target); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	infos, err = List(root)
	if err != nil || len(infos) != 0 {
		t.Fatalf("List symlink: %+v err=%v, want skipped", infos, err)
	}
}

func TestStatecap25RecordsAndScanFIFORefused(t *testing.T) {
	// Separate transcripts: Records and scanLocked serialize on
	// tr.mu, so one handle cannot prove both seams (and a
	// deferred Close would deadlock behind a blocked Records).
	trRec, err := Open(t.TempDir(), statecap25ID)
	if err != nil {
		t.Fatal(err)
	}
	trScan, err := Open(t.TempDir(), statecap25ID)
	if err != nil {
		t.Fatal(err)
	}
	statecap25SwapFIFO(t, trRec.path)
	statecap25SwapFIFO(t, trScan.path)
	done := make(chan error, 2)
	go func() { _, err := trRec.Records(); done <- err }()
	go func() {
		trScan.mu.Lock()
		defer trScan.mu.Unlock()
		done <- trScan.scanLocked()
	}()
	for i := 0; i < 2; i++ {
		select {
		case err := <-done:
			if err == nil {
				t.Fatal("FIFO transcript read without error")
			}
		case <-time.After(5 * time.Second):
			t.Fatal("Records/scanLocked blocked on FIFO transcript")
		}
	}
}

func TestStatecap25RecordsSymlinkRefused(t *testing.T) {
	root := t.TempDir()
	tr, err := Open(root, statecap25ID)
	if err != nil {
		t.Fatal(err)
	}
	defer tr.Close()
	target := filepath.Join(root, "elsewhere.jsonl")
	if err := os.WriteFile(target, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(tr.path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, tr.path); err != nil {
		t.Fatal(err)
	}
	if _, err := tr.Records(); err == nil {
		t.Fatal("symlink-swapped transcript read through, want refusal")
	}
}
