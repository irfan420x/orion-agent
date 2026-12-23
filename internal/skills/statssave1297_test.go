package skills

// statssave1297: the stats saver dir (the data dir itself, path
// <dataDir>/skill-stats.json) must not be followed when it is a
// planted symlink — load, lock creation and the temp+rename
// persist all resolved into the link target. Same containment
// class as auditsave1290/msgsesssave1296.

import (
	"os"
	"path/filepath"
	"testing"
)

func TestStatssave1297SymlinkedDirOpenRefused(t *testing.T) {
	base := t.TempDir()
	victim := filepath.Join(base, "victim")
	if err := os.Mkdir(victim, 0o700); err != nil {
		t.Fatal(err)
	}
	valid := `{"version":1,"skills":{"demo":{"name":"demo","listed":2,"invoked":1,"invoke_turns":1}}}`
	if err := os.WriteFile(filepath.Join(victim, "skill-stats.json"), []byte(valid), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "data")
	if err := os.Symlink(victim, link); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenStatsStore(filepath.Join(link, "skill-stats.json")); err == nil {
		t.Fatal("OpenStatsStore through symlinked stats dir succeeded, want refusal")
	}
	if _, err := os.Lstat(filepath.Join(victim, "skill-stats.json.lock")); !os.IsNotExist(err) {
		t.Fatalf("lock file landed in symlink target (err=%v)", err)
	}
}

func TestStatssave1297SwappedDirPersistRefused(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "data")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	s, err := OpenStatsStore(filepath.Join(dir, "skill-stats.json"))
	if err != nil {
		t.Fatalf("OpenStatsStore: %v", err)
	}
	victim := filepath.Join(base, "victim")
	if err := os.Mkdir(victim, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(dir, filepath.Join(base, "data-real")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, dir); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordListed([]string{"adder"}); err == nil {
		t.Fatal("RecordListed through swapped symlinked stats dir succeeded, want refusal")
	}
	entries, err := os.ReadDir(victim)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Fatalf("persist landed in symlink target: %v", names)
	}
	// Snapshot merge must not load through the swapped dir either.
	if got := s.Snapshot(); len(got) != 1 {
		t.Fatalf("Snapshot after refused persist = %v, want only in-memory entry", got)
	}
}

func TestStatssave1297AncestorSymlinkAndAbsentDirStillWork(t *testing.T) {
	base := t.TempDir()
	realParent := filepath.Join(base, "real")
	if err := os.Mkdir(realParent, 0o700); err != nil {
		t.Fatal(err)
	}
	linkParent := filepath.Join(base, "link")
	if err := os.Symlink(realParent, linkParent); err != nil {
		t.Fatal(err)
	}
	// Ancestor is a symlink, final data dir absent (first run):
	// both must keep working.
	path := filepath.Join(linkParent, "data", "skill-stats.json")
	s, err := OpenStatsStore(path)
	if err != nil {
		t.Fatalf("OpenStatsStore absent dir under symlinked ancestor: %v", err)
	}
	if err := s.RecordListed([]string{"adder"}); err != nil {
		t.Fatalf("RecordListed: %v", err)
	}
	info, err := os.Stat(filepath.Join(realParent, "data", "skill-stats.json"))
	if err != nil {
		t.Fatalf("stats file not created in real dir: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("stats file mode = %o, want 600", info.Mode().Perm())
	}
	if got, ok := s.Snapshot()["adder"]; !ok || got.Listed != 1 {
		t.Fatalf("snapshot adder = %+v ok=%v, want listed=1", got, ok)
	}
}
