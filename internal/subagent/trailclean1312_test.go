package subagent

// trailclean1312: Vega residual on substore1304 — the store-dir
// refusal Lstat'ed the raw spelling, and Lstat("link/") /
// Lstat("link/.") report the target directory, so a symlinked
// cfg.DataDir spelled with a trailing slash or dot component
// (config stores data_dir verbatim; only non-empty + absolute is
// validated) skipped the refusal and persistence escaped into
// the link target. The helper must Clean before Lstat, while a
// real dir spelled the same way keeps working.

import (
	"os"
	"path/filepath"
	"testing"
)

func TestTrailclean1312SymlinkStoreDirTrailingSpellingsRefused(t *testing.T) {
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
	for _, spelling := range []string{link + "/", link + "/.", link + "/./"} {
		mgr := NewManagerWithStore(4, spelling)
		if !mgr.persistDisabled {
			mgr.Shutdown()
			t.Fatalf("persistDisabled = false for store dir %q, want true (in-memory only)", spelling)
		}
		if got := mgr.List(); len(got) != 0 {
			mgr.Shutdown()
			t.Fatalf("outside state adopted through store dir %q: List = %+v, want empty", spelling, got)
		}
		mgr.Shutdown()
		if locks := ownerLocks1304(t, real); len(locks) != 0 {
			t.Fatalf("owner lock created in symlink target via %q: %v, want none", spelling, locks)
		}
		landed, err := writePersistedState(spelling, persistedState{Version: persistedStateVersion})
		if err == nil || landed {
			t.Fatalf("writePersistedState(%q) = landed %v, err %v; want refusal", spelling, landed, err)
		}
	}
	data, err := os.ReadFile(filepath.Join(real, subagentStateFileName))
	if err != nil || string(data) != string(seeded) {
		t.Fatalf("outside state = %q, %v; want seeded bytes untouched", data, err)
	}
}

func TestTrailclean1312RealStoreDirTrailingSlashPreserved(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "store")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	mgr := NewManagerWithStore(4, dir+"/")
	defer mgr.Shutdown()
	if mgr.persistDisabled {
		t.Fatal("persistDisabled = true for real store dir with trailing slash, want preserved")
	}
	if locks := ownerLocks1304(t, dir); len(locks) != 1 {
		t.Fatalf("owner locks in real store dir = %v, want exactly 1", locks)
	}
}
