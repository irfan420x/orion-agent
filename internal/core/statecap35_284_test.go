package core

// statecap35 r284: per-file 64MiB cap left the tool-journal
// directory aggregate unbounded — load read and indexed
// every <updateID>.jsonl at startup, before prune.
// Aggregate count+bytes caps; excess files are skipped
// (advisory fail-open, newest update ids kept).

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestStatecap35JournalOverCountSkipsOldest(t *testing.T) {
	dir := t.TempDir()
	for id := int64(1); id <= 8193; id++ {
		line := fmt.Sprintf(`{"update_id":%d,"occurrence":0,"tool":"echo","arguments":"{}","result":"r%d","recorded_at":"2026-12-17T00:00:00Z"}`+"\n", id, id)
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("%d.jsonl", id)), []byte(line), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	j, err := NewToolJournal(dir)
	if err != nil {
		t.Fatal(err)
	}
	newest := int64(8193)
	if got, _, ok := j.Lookup(newest, "echo", "{}", 0); !ok || got != fmt.Sprintf("r%d", newest) {
		t.Fatalf("newest Lookup = %q, %v; want r%d, true", got, ok, newest)
	}
	if _, _, ok := j.Lookup(1, "echo", "{}", 0); ok {
		t.Fatal("oldest journal file loaded past the aggregate cap")
	}
}

func TestStatecap35JournalInnocentPreserved(t *testing.T) {
	dir := t.TempDir()
	j, err := NewToolJournal(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := j.Record(42, "echo", `{"text":"hi"}`, "echo:hi", 0, false); err != nil {
		t.Fatal(err)
	}
	j2, err := NewToolJournal(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got, _, ok := j2.Lookup(42, "echo", `{"text":"hi"}`, 0); !ok || got != "echo:hi" {
		t.Fatalf("innocent Lookup after restart = %q, %v", got, ok)
	}
}
