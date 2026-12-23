package app

// handsave1285: handoff saver symlink-dir containment. A chat dir
// planted or post-open-swapped as a symlink must not make the
// temp+rename (or the load) land outside the intended dir.

import (
	"os"
	"path/filepath"
	"testing"
)

func TestHandoffSaveRefusesSymlinkedChatDir1285(t *testing.T) {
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
	cs := &chatSession{dir: link}
	a.saveHandoffs(cs, 1285, []handoffRecord{{TaskID: "t1", Status: "done", Summary: "s"}})
	if _, err := os.Lstat(filepath.Join(outside, handoffFile)); !os.IsNotExist(err) {
		t.Fatalf("save escaped through symlinked chat dir: outside/%s exists (err=%v)", handoffFile, err)
	}
}

func TestHandoffLoadRefusesSymlinkedChatDir1285(t *testing.T) {
	base := t.TempDir()
	outside := filepath.Join(base, "outside")
	if err := os.MkdirAll(outside, 0o700); err != nil {
		t.Fatal(err)
	}
	planted := []byte("{\"version\":1,\"handoffs\":[{\"task_id\":\"evil\",\"status\":\"done\",\"summary\":\"x\"}]}\n")
	if err := os.WriteFile(filepath.Join(outside, handoffFile), planted, 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "chat")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	if recs := loadHandoffs(link); len(recs) != 0 {
		t.Fatalf("load followed symlinked chat dir: got %d records, want none", len(recs))
	}
}

func TestHandoffSaveReplacesTargetSymlink1285(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "chat")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	victim := filepath.Join(base, "victim.json")
	if err := os.WriteFile(victim, []byte("sentinel"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, filepath.Join(dir, handoffFile)); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	a := &App{}
	cs := &chatSession{dir: dir}
	a.saveHandoffs(cs, 1285, []handoffRecord{{TaskID: "t2", Status: "done", Summary: "s"}})
	got, err := os.ReadFile(victim)
	if err != nil || string(got) != "sentinel" {
		t.Fatalf("save followed target symlink: victim=%q err=%v", got, err)
	}
	info, err := os.Lstat(filepath.Join(dir, handoffFile))
	if err != nil {
		t.Fatal(err)
	}
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 {
		t.Fatalf("handoffs.json mode=%v, want regular 0600", info.Mode())
	}
	if recs := loadHandoffs(dir); len(recs) != 1 || recs[0].TaskID != "t2" {
		t.Fatalf("load after save = %+v, want t2", recs)
	}
}

func TestHandoffSymlinkedAncestorPreserved1285(t *testing.T) {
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
	cs := &chatSession{dir: dir}
	a.saveHandoffs(cs, 9, []handoffRecord{{TaskID: "t3", Status: "done", Summary: "s"}})
	if recs := loadHandoffs(dir); len(recs) != 1 || recs[0].TaskID != "t3" {
		t.Fatalf("symlinked ancestor broke handoff store: %+v", recs)
	}
	// Absent dir stays fail-open: load = none, save = no-op.
	absent := filepath.Join(base, "nope")
	if recs := loadHandoffs(absent); len(recs) != 0 {
		t.Fatalf("absent dir load = %+v, want none", recs)
	}
	a.saveHandoffs(&chatSession{dir: absent}, 9, []handoffRecord{{TaskID: "t4"}})
	if _, err := os.Lstat(absent); !os.IsNotExist(err) {
		t.Fatalf("save created absent dir (err=%v), want no-op", err)
	}
}
