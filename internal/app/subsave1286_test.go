package app

// subsave1286: subagent swept-set saver symlink-dir containment.
// A chat dir planted or post-open-swapped as a symlink must not
// make the temp+rename, the load, or the ledger append land
// outside the intended dir.

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSubagentSaveLedgerRefuseSymlinkedChatDir1286(t *testing.T) {
	base := t.TempDir()
	outside := filepath.Join(base, "outside")
	if err := os.MkdirAll(outside, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "chat")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	a := &App{}
	cs := &chatSession{dir: link, sweptOrder: []string{"t1"}}
	a.saveSweptSubagents(cs, 1286)
	a.appendSubagentLedger(cs, 1286, "t1", 42)
	for _, name := range []string{subagentSweptFile, subagentLedgerFile} {
		if _, err := os.Lstat(filepath.Join(outside, name)); !os.IsNotExist(err) {
			t.Fatalf("write escaped through symlinked chat dir: outside/%s exists (err=%v)", name, err)
		}
	}
}

func TestSubagentLoadRefusesSymlinkedChatDir1286(t *testing.T) {
	base := t.TempDir()
	outside := filepath.Join(base, "outside")
	if err := os.MkdirAll(outside, 0o700); err != nil {
		t.Fatal(err)
	}
	planted := []byte("{\"version\":1,\"task_ids\":[\"evil\"]}\n")
	if err := os.WriteFile(filepath.Join(outside, subagentSweptFile), planted, 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "chat")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	set, order, err := loadSweptSubagents(link)
	if err == nil {
		t.Fatalf("load followed symlinked chat dir: set=%v order=%v, want refusal error", set, order)
	}
	if len(set) != 0 || len(order) != 0 {
		t.Fatalf("load refusal must read empty: set=%v order=%v", set, order)
	}
}

func TestSubagentSaveReplacesTargetSymlink1286(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "chat")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	victim := filepath.Join(base, "victim.json")
	if err := os.WriteFile(victim, []byte("sentinel"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, filepath.Join(dir, subagentSweptFile)); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	if err := os.Symlink(victim, filepath.Join(dir, subagentLedgerFile)); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	a := &App{}
	cs := &chatSession{dir: dir, sweptOrder: []string{"t2"}}
	a.saveSweptSubagents(cs, 1286)
	a.appendSubagentLedger(cs, 1286, "t2", 7)
	got, err := os.ReadFile(victim)
	if err != nil || string(got) != "sentinel" {
		t.Fatalf("write followed target symlink: victim=%q err=%v", got, err)
	}
	info, err := os.Lstat(filepath.Join(dir, subagentSweptFile))
	if err != nil {
		t.Fatal(err)
	}
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 {
		t.Fatalf("swept file mode=%v, want regular 0600", info.Mode())
	}
	set, _, err := loadSweptSubagents(dir)
	if err != nil || !set["t2"] {
		t.Fatalf("load after save = %v (err %v), want t2", set, err)
	}
}

func TestSubagentSymlinkedAncestorPreserved1286(t *testing.T) {
	base := t.TempDir()
	real := filepath.Join(base, "real")
	chatDir := filepath.Join(real, "chats", "9")
	if err := os.MkdirAll(chatDir, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "data")
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	dir := filepath.Join(link, "chats", "9")
	a := &App{}
	cs := &chatSession{dir: dir, sweptOrder: []string{"t3"}}
	a.saveSweptSubagents(cs, 9)
	a.appendSubagentLedger(cs, 9, "t3", 5)
	set, _, err := loadSweptSubagents(dir)
	if err != nil || !set["t3"] {
		t.Fatalf("symlinked ancestor broke swept store: set=%v err=%v", set, err)
	}
	if _, err := os.Lstat(filepath.Join(chatDir, subagentLedgerFile)); err != nil {
		t.Fatalf("ledger not written through symlinked ancestor: %v", err)
	}
	// Absent dir stays fail-open: load = empty/nil, writes no-op.
	absent := filepath.Join(base, "nope")
	set, order, err := loadSweptSubagents(absent)
	if err != nil || len(set) != 0 || len(order) != 0 {
		t.Fatalf("absent dir load = %v %v err=%v, want empty nil", set, order, err)
	}
	a.saveSweptSubagents(&chatSession{dir: absent, sweptOrder: []string{"t4"}}, 9)
	a.appendSubagentLedger(&chatSession{dir: absent}, 9, "t4", 5)
	if _, err := os.Lstat(absent); !os.IsNotExist(err) {
		t.Fatalf("write created absent dir (err=%v), want no-op", err)
	}
}
