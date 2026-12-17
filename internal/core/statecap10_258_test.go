package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// statecap10 r258: tooljournal load was plain unbounded
// os.ReadFile — a FIFO journal file hung NewToolJournal at
// startup despite the "bad file must not brick the daemon" doc,
// and a huge/symlinked file loaded whole with unbounded records.

func statecap10JournalLine(t *testing.T, id int64) []byte {
	t.Helper()
	rec := toolJournalRecord{UpdateID: id, Occurrence: 0, ToolName: "shell_exec", Arguments: `{}`, Result: "done", RecordedAt: time.Now()}
	line, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	return append(line, '\n')
}

func statecap10OpenJournal(t *testing.T, dir string) *ToolJournal {
	t.Helper()
	done := make(chan *ToolJournal, 1)
	go func() {
		j, err := NewToolJournal(dir)
		if err != nil {
			done <- nil
			return
		}
		done <- j
	}()
	select {
	case j := <-done:
		if j == nil {
			t.Fatal("NewToolJournal: want journal, got error")
		}
		return j
	case <-time.After(5 * time.Second):
		t.Fatal("NewToolJournal blocked >5s")
		return nil
	}
}

func TestStatecap10ToolJournalFIFORefusedNoBlock(t *testing.T) {
	dir := t.TempDir()
	if err := syscall.Mkfifo(filepath.Join(dir, "42.jsonl"), 0o600); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	j := statecap10OpenJournal(t, dir)
	if _, _, ok := j.Lookup(42, "shell_exec", `{}`, 0); ok {
		t.Fatal("FIFO journal: want lookup miss")
	}
}

func TestStatecap10ToolJournalSymlinkAndOversizeSkipped(t *testing.T) {
	target := filepath.Join(t.TempDir(), "elsewhere.jsonl")
	if err := os.WriteFile(target, statecap10JournalLine(t, 7), 0o600); err != nil {
		t.Fatal(err)
	}
	linkDir := t.TempDir()
	if err := os.Symlink(target, filepath.Join(linkDir, "7.jsonl")); err != nil {
		t.Fatal(err)
	}
	j := statecap10OpenJournal(t, linkDir)
	if _, _, ok := j.Lookup(7, "shell_exec", `{}`, 0); ok {
		t.Fatal("symlink journal imported replay record, want miss")
	}

	bigDir := t.TempDir()
	p := filepath.Join(bigDir, "9.jsonl")
	if err := os.WriteFile(p, statecap10JournalLine(t, 9), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(p, 65<<20); err != nil {
		t.Fatal(err)
	}
	j = statecap10OpenJournal(t, bigDir)
	if _, _, ok := j.Lookup(9, "shell_exec", `{}`, 0); ok {
		t.Fatal("oversize journal loaded, want skipped whole")
	}
}

func TestStatecap10ToolJournalInnocentExact(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "11.jsonl"), statecap10JournalLine(t, 11), 0o600); err != nil {
		t.Fatal(err)
	}
	j := statecap10OpenJournal(t, dir)
	result, failed, ok := j.Lookup(11, "shell_exec", `{}`, 0)
	if !ok || failed || result != "done" {
		t.Fatalf("Lookup: %q failed=%v ok=%v, want done/false/true", result, failed, ok)
	}
}
