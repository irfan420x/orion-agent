package memory

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// statecap36 r285: typed-memory aggregate caps. Per-file cap
// (1MiB) left List/Footprint/scanExisting count/total unbounded.
// Over cap refuses into the existing error legs; Headers (200
// newest) is untouched.
func plantTypedMemories(t *testing.T, dataDir string, n int) {
	t.Helper()
	dir := filepath.Join(dataDir, "memories")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < n; i++ {
		body := fmt.Sprintf("---\nname: mem-%04d\ndescription: probe %d\ntype: user\n---\nBody %d.\n", i, i, i)
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("mem-%04d.md", i)), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestStatecap36TypedListFootprintOverCountRefused(t *testing.T) {
	dataDir := t.TempDir()
	plantTypedMemories(t, dataDir, 4097)
	s := mustTypedStore(t, dataDir)
	if _, err := s.List(); err == nil || !strings.Contains(err.Error(), "4096") {
		t.Errorf("List over count err = %v, want refusal naming 4096", err)
	}
	if _, err := s.Footprint(); err == nil {
		t.Error("Footprint over count: want refusal, got nil")
	}
	// Headers keeps its own 200-newest semantics.
	headers, err := s.Headers()
	if err != nil || len(headers) != MaxMemoryFiles {
		t.Errorf("Headers = (%d, %v), want (%d, nil)", len(headers), err, MaxMemoryFiles)
	}
}

func TestStatecap36TypedInnocentListPreserved(t *testing.T) {
	dataDir := t.TempDir()
	plantTypedMemories(t, dataDir, 3)
	s := mustTypedStore(t, dataDir)
	list, err := s.List()
	if err != nil || len(list) != 3 {
		t.Fatalf("List innocent = (%d, %v), want (3, nil)", len(list), err)
	}
	fp, err := s.Footprint()
	if err != nil || fp.Count != 3 {
		t.Fatalf("Footprint innocent = (%+v, %v), want count 3", fp, err)
	}
}
