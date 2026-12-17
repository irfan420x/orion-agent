package skills

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// statecap36 r285: LoadDir aggregate caps. Per-file cap (1MiB)
// left count/total unbounded: 5000 planted skills all parsed and
// held on main. Over cap the whole dir is refused (0, error) so
// Reload keeps the old registry instead of silently dropping.
func TestStatecap36LoadDirOverCountRefusedWhole(t *testing.T) {
	dir := t.TempDir()
	for i := 0; i < 1025; i++ {
		writeFixture(t, dir, fmt.Sprintf("s%04d.md", i),
			fmt.Sprintf("# Skill%04d\n\nProbe.\n", i))
	}
	r := NewRegistry()
	loaded, err := r.LoadDir(dir)
	if err == nil || loaded != 0 {
		t.Fatalf("LoadDir over count = (%d, %v), want (0, refusal)", loaded, err)
	}
	if !strings.Contains(err.Error(), "1024") {
		t.Errorf("error = %v, want it to name the 1024 cap", err)
	}
	if got := len(r.List()); got != 0 {
		t.Errorf("registry holds %d skills after refusal, want 0", got)
	}
}

func TestStatecap36LoadDirOverTotalBytesRefusedWhole(t *testing.T) {
	dir := t.TempDir()
	body := strings.Repeat("x", 1<<20-64) // just under per-file cap
	for i := 0; i < 17; i++ {             // 17MiB total > 16MiB cap
		writeFixture(t, dir, fmt.Sprintf("big%02d.md", i),
			fmt.Sprintf("# Big%02d\n\nDesc.\n\n%s\n", i, body))
	}
	r := NewRegistry()
	loaded, err := r.LoadDir(dir)
	if err == nil || loaded != 0 {
		t.Fatalf("LoadDir over total = (%d, %v), want (0, refusal)", loaded, err)
	}
}

func TestStatecap36ReloadOverCapKeepsOldRegistry(t *testing.T) {
	dir := t.TempDir()
	writeFixture(t, dir, "a.md", "# Alpha\n\nFirst.\n")
	r := NewRegistry()
	if loaded, err := r.LoadDir(dir); err != nil || loaded != 1 {
		t.Fatalf("LoadDir innocent = (%d, %v), want (1, nil)", loaded, err)
	}
	for i := 0; i < 1025; i++ {
		p := filepath.Join(dir, fmt.Sprintf("s%04d.md", i))
		if err := os.WriteFile(p, []byte(fmt.Sprintf("# Skill%04d\n\nProbe.\n", i)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	loaded, err := r.Reload(dir)
	if err == nil || loaded != 0 {
		t.Fatalf("Reload over cap = (%d, %v), want (0, refusal)", loaded, err)
	}
	if _, ok := r.Get("Alpha"); !ok {
		t.Error("old registry lost Alpha after refused reload")
	}
	if got := len(r.List()); got != 1 {
		t.Errorf("registry holds %d skills, want the original 1", got)
	}
}
