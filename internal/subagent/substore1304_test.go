package subagent

// substore1304: the persistence store dir (cfg.DataDir in
// production) was never Lstat'ed. A planted symlink at the store
// dir redirected owner-lock creation, state load (outside tasks
// and dead-letter ledger adopted), owner-lock scan/reclaim
// (unlinks in the target), and the CreateTemp+Rename state saver
// into the link target. The dir leg must refuse symlink/non-dir
// (persistence disabled, in-memory only — the existing failure
// mode), while an absent dir, a real dir, and a symlinked
// ancestor keep today's behaviour.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func seedOutsideState1304(t *testing.T, dir string) []byte {
	t.Helper()
	raw := []byte(`{"version":1,"saved_at":"2026-12-23T00:00:00Z",` +
		`"dead_letter_tokens":7,"dead_letter_tasks":1,"tasks":[` +
		`{"id":"outside1304","brief":"outside","status":"done",` +
		`"output":"outside output","tokens":3,"usage_settled":true,` +
		`"charged":true,"chat_id":1,` +
		`"started_at":"2026-12-23T00:00:00Z",` +
		`"finished_at":"2026-12-23T00:01:00Z","duration_ns":0,` +
		`"timeout_ns":0}]}` + "\n")
	if err := os.WriteFile(filepath.Join(dir, subagentStateFileName), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return raw
}

func ownerLocks1304(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ownerLockPrefix) {
			out = append(out, e.Name())
		}
	}
	return out
}

func TestSubstore1304SymlinkStoreDirRefused(t *testing.T) {
	base := t.TempDir()
	real := filepath.Join(base, "real")
	if err := os.Mkdir(real, 0o700); err != nil {
		t.Fatal(err)
	}
	seeded := seedOutsideState1304(t, real)
	link := filepath.Join(base, "data")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}

	mgr := NewManagerWithStore(4, link)
	defer mgr.Shutdown()
	if !mgr.persistDisabled {
		t.Fatal("persistDisabled = false for symlinked store dir, want true (in-memory only)")
	}
	if got := mgr.List(); len(got) != 0 {
		t.Fatalf("outside state adopted through symlinked store dir: List = %+v, want empty", got)
	}
	if locks := ownerLocks1304(t, real); len(locks) != 0 {
		t.Fatalf("owner lock created in symlink target: %v, want none", locks)
	}
	// Saver leg: a direct persist through the link must refuse
	// and leave the outside state byte-identical.
	landed, err := writePersistedState(link, persistedState{Version: persistedStateVersion})
	if err == nil || landed {
		t.Fatalf("writePersistedState through symlinked dir = landed %v, err %v; want refusal", landed, err)
	}
	data, rerr := os.ReadFile(filepath.Join(real, subagentStateFileName))
	if rerr != nil || string(data) != string(seeded) {
		t.Fatalf("outside state = %q, %v; want seeded bytes untouched", data, rerr)
	}
}

func TestSubstore1304AbsentStoreDirPreserved(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "newstore")
	mgr := NewManagerWithStore(4, dir)
	defer mgr.Shutdown()
	if mgr.persistDisabled {
		t.Fatal("persistDisabled = true for absent store dir, want created+persisted")
	}
	if locks := ownerLocks1304(t, dir); len(locks) != 1 {
		t.Fatalf("owner locks in created store dir = %v, want exactly 1", locks)
	}
}

func TestSubstore1304SymlinkedAncestorPreserved(t *testing.T) {
	base := t.TempDir()
	store := filepath.Join(base, "real", "store")
	if err := os.MkdirAll(store, 0o700); err != nil {
		t.Fatal(err)
	}
	ancestor := filepath.Join(base, "link")
	if err := os.Symlink(filepath.Join(base, "real"), ancestor); err != nil {
		t.Fatal(err)
	}
	mgr := NewManagerWithStore(4, filepath.Join(ancestor, "store"))
	defer mgr.Shutdown()
	if mgr.persistDisabled {
		t.Fatal("persistDisabled = true under symlinked ancestor, want preserved")
	}
	if locks := ownerLocks1304(t, store); len(locks) != 1 {
		t.Fatalf("owner locks in real store dir = %v, want exactly 1", locks)
	}
}
