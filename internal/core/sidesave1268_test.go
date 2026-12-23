package core

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// sidesave1268: saveSideBreaker1193 did MkdirAll + CreateTemp +
// Rename on DataDir with no symlink check, so a planted symlink
// at the state dir redirected the persisted breaker file outside
// DataDir. The save must refuse a symlinked state dir into the
// existing fail-open leg (persistence is an optimisation, never
// a gate), while a symlinked target file stays safe by rename
// semantics (the link is replaced, never followed).
func TestSideBreakerSaveSymlinkDir1268(t *testing.T) {
	t.Run("symlink state dir writes nothing outside", func(t *testing.T) {
		outside := t.TempDir()
		link := filepath.Join(t.TempDir(), "data")
		if err := os.Symlink(outside, link); err != nil {
			t.Fatal(err)
		}
		p := emptyProvider1193("or-free", "or-free")
		a := agent1193(t, link, p)
		if _, err := a.runSideCall(context.Background(), SideTaskSelector, sideReq1187(), nil); err != nil {
			t.Fatalf("symlink dir: want fail-open response, got %v", err)
		}
		if p.calls() != 1 {
			t.Fatalf("provider calls = %d, want 1", p.calls())
		}
		if _, err := os.Lstat(filepath.Join(outside, "side-breaker.json")); !os.IsNotExist(err) {
			t.Fatalf("state escaped through symlink dir: Lstat err = %v, want not-exist", err)
		}
		entries, err := os.ReadDir(outside)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 0 {
			t.Fatalf("outside dir gained %d entries, want 0", len(entries))
		}
	})

	t.Run("symlink target file replaced, victim untouched", func(t *testing.T) {
		dir := t.TempDir()
		victim := filepath.Join(t.TempDir(), "victim.json")
		const sentinel = `{"sentinel":true}`
		if err := os.WriteFile(victim, []byte(sentinel), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(victim, filepath.Join(dir, "side-breaker.json")); err != nil {
			t.Fatal(err)
		}
		p := emptyProvider1193("or-free", "or-free")
		a := agent1193(t, dir, p)
		if _, err := a.runSideCall(context.Background(), SideTaskSelector, sideReq1187(), nil); err != nil {
			t.Fatalf("symlink target: want response, got %v", err)
		}
		got, err := os.ReadFile(victim)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != sentinel {
			t.Fatalf("victim overwritten through symlink: %q", got)
		}
		info, err := os.Lstat(filepath.Join(dir, "side-breaker.json"))
		if err != nil {
			t.Fatal(err)
		}
		if !info.Mode().IsRegular() {
			t.Fatalf("state file mode = %v, want regular (link replaced)", info.Mode())
		}
	})

	t.Run("real dir still persists 0600", func(t *testing.T) {
		dir := t.TempDir()
		p := emptyProvider1193("or-free", "or-free")
		a := agent1193(t, dir, p)
		if _, err := a.runSideCall(context.Background(), SideTaskSelector, sideReq1187(), nil); err != nil {
			t.Fatalf("real dir: want response, got %v", err)
		}
		info, err := os.Stat(filepath.Join(dir, "side-breaker.json"))
		if err != nil {
			t.Fatalf("state not persisted: %v", err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("state file perm = %o, want 600", info.Mode().Perm())
		}
	})
}
