package review

// reviewsave1283: NewStore's Stat+MkdirAll accepted a planted
// symlink at the app-constructed <dataDir>/review or
// .../review/proposals final component (Stat follows, MkdirAll
// no-ops, chmod only when created), so proposal temp+rename,
// review-log append, lock creation and mistake-ledger
// temp+rename all landed in the resolved target. Refuse
// symlinked/non-dir final dirs at open and on every write leg;
// symlinked ancestors stay allowed.

import (
	"os"
	"path/filepath"
	"testing"
)

func reviewSave1283Symlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
}

func reviewSave1283Victim(t *testing.T, base string) string {
	t.Helper()
	victim := filepath.Join(base, "victim")
	if err := os.Mkdir(victim, 0o755); err != nil {
		t.Fatal(err)
	}
	return victim
}

func reviewSave1283AssertVictimEmpty(t *testing.T, victim string) {
	t.Helper()
	entries, err := os.ReadDir(victim)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("victim dir written through symlink: %v", entries)
	}
}

func TestReviewSave1283NewStoreRefusesSymlinkedReviewDir(t *testing.T) {
	base := t.TempDir()
	data := filepath.Join(base, "data")
	if err := os.Mkdir(data, 0o700); err != nil {
		t.Fatal(err)
	}
	victim := reviewSave1283Victim(t, base)
	reviewSave1283Symlink(t, victim, filepath.Join(data, "review"))
	if _, err := NewStore(data); err == nil {
		t.Fatal("NewStore accepted symlinked review dir, want refusal")
	}
	reviewSave1283AssertVictimEmpty(t, victim)
}

func TestReviewSave1283NewStoreRefusesSymlinkedProposalsDir(t *testing.T) {
	base := t.TempDir()
	data := filepath.Join(base, "data")
	if err := os.MkdirAll(filepath.Join(data, "review"), 0o700); err != nil {
		t.Fatal(err)
	}
	victim := reviewSave1283Victim(t, base)
	reviewSave1283Symlink(t, victim, filepath.Join(data, "review", "proposals"))
	if _, err := NewStore(data); err == nil {
		t.Fatal("NewStore accepted symlinked proposals dir, want refusal")
	}
	reviewSave1283AssertVictimEmpty(t, victim)
}

func TestReviewSave1283WriteLegsRefuseSwappedDirs(t *testing.T) {
	base := t.TempDir()
	data := filepath.Join(base, "data")
	store, err := NewStore(data)
	if err != nil {
		t.Fatal(err)
	}
	ledger, err := NewLedger(store)
	if err != nil {
		t.Fatal(err)
	}
	victim := reviewSave1283Victim(t, base)

	// Swap proposals dir for a symlink after open.
	proposals := filepath.Join(data, "review", "proposals")
	if err := os.Rename(proposals, proposals+"-real"); err != nil {
		t.Fatal(err)
	}
	reviewSave1283Symlink(t, victim, proposals)
	store.mu.Lock()
	err = store.writeDataLocked("rev-1283", []byte("{}\n"))
	store.mu.Unlock()
	if err == nil {
		t.Fatal("writeDataLocked wrote through swapped proposals symlink, want refusal")
	}
	reviewSave1283AssertVictimEmpty(t, victim)
	if _, err := store.List(""); err == nil {
		t.Fatal("List read through swapped proposals symlink, want refusal")
	}
	if err := os.Remove(proposals); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(proposals+"-real", proposals); err != nil {
		t.Fatal(err)
	}

	// Swap the whole review dir for a symlink after open:
	// log append, flock and ledger write must all refuse.
	reviewDir := filepath.Join(data, "review")
	if err := os.Rename(reviewDir, reviewDir+"-real"); err != nil {
		t.Fatal(err)
	}
	reviewSave1283Symlink(t, victim, reviewDir)
	if err := store.AppendLog(LogEntry{Event: "run"}); err == nil {
		t.Fatal("AppendLog wrote through swapped review symlink, want refusal")
	}
	if _, err := store.LockDecision(); err == nil {
		t.Fatal("LockDecision created lock through swapped review symlink, want refusal")
	}
	ledger.mu.Lock()
	err = ledger.writeLedgerLocked()
	ledger.mu.Unlock()
	if err == nil {
		t.Fatal("writeLedgerLocked wrote through swapped review symlink, want refusal")
	}
	reviewSave1283AssertVictimEmpty(t, victim)
}

func TestReviewSave1283InnocentAndAncestorSymlinkPreserved(t *testing.T) {
	base := t.TempDir()
	real := filepath.Join(base, "real-data")
	if err := os.Mkdir(real, 0o700); err != nil {
		t.Fatal(err)
	}
	// Symlinked ancestor (dataDir itself) + plain final dirs: allowed.
	link := filepath.Join(base, "data-link")
	reviewSave1283Symlink(t, real, link)
	store, err := NewStore(link)
	if err != nil {
		t.Fatalf("ancestor-symlink NewStore: %v", err)
	}
	store.mu.Lock()
	err = store.writeDataLocked("rev-1283", []byte("{}\n"))
	store.mu.Unlock()
	if err != nil {
		t.Fatalf("innocent proposal write: %v", err)
	}
	if _, err := os.Stat(filepath.Join(real, "review", "proposals", "rev-1283.json")); err != nil {
		t.Fatalf("proposal not in real dir: %v", err)
	}
	if err := store.AppendLog(LogEntry{Event: "run"}); err != nil {
		t.Fatalf("innocent AppendLog: %v", err)
	}
	unlock, err := store.LockDecision()
	if err != nil {
		t.Fatalf("innocent LockDecision: %v", err)
	}
	unlock()
	ledger, err := NewLedger(store)
	if err != nil {
		t.Fatal(err)
	}
	ledger.mu.Lock()
	err = ledger.writeLedgerLocked()
	ledger.mu.Unlock()
	if err != nil {
		t.Fatalf("innocent ledger write: %v", err)
	}
	for _, d := range []string{filepath.Join(real, "review"), filepath.Join(real, "review", "proposals")} {
		if info, err := os.Stat(d); err != nil || info.Mode().Perm() != 0o700 {
			t.Fatalf("created dir %s mode=%v err=%v, want 0700", d, info.Mode().Perm(), err)
		}
	}
}
