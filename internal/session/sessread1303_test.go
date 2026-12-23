package session

// sessread1303: the session READ leg of the saver symlink-dir
// class (residual named by sessdir1302, which wired Open and
// WriteCurrent only). A planted symlink at <root>/sessions must
// not redirect ReadCurrent/List outside the chat/data dir: an
// outside current.json would choose the resumed session id, and
// List would enumerate/scan outside transcripts (ResolvePrefix
// inherits via List). Absent-dir nil semantics, symlinked
// ancestors above sessions/, and the statecap15 current.json
// file-symlink read are preserved.

import (
	"os"
	"path/filepath"
	"testing"
)

const sessread1303ID = "20261223-174500-abcd1234"

func TestSessread1303SymlinkedSessionsDirReadRefused(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, currentFileName),
		[]byte(`{"session_id":"`+sessread1303ID+`"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, sessread1303ID+".jsonl"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, SessionsDir(root)); err != nil {
		t.Fatal(err)
	}
	if id, err := ReadCurrent(root); err == nil || id != "" {
		t.Fatalf("ReadCurrent through symlinked sessions dir: id=%q err=%v, want refusal", id, err)
	}
	if infos, err := List(root); err == nil || len(infos) != 0 {
		t.Fatalf("List through symlinked sessions dir: infos=%+v err=%v, want refusal", infos, err)
	}
	if id, err := ResolvePrefix(root, sessread1303ID); err == nil || id != "" {
		t.Fatalf("ResolvePrefix through symlinked sessions dir: id=%q err=%v, want refusal", id, err)
	}
}

func TestSessread1303AbsentAndNormalPreserved(t *testing.T) {
	root := t.TempDir()
	if id, err := ReadCurrent(root); err != nil || id != "" {
		t.Fatalf("absent ReadCurrent: id=%q err=%v, want empty/nil", id, err)
	}
	if infos, err := List(root); err != nil || infos != nil {
		t.Fatalf("absent List: infos=%+v err=%v, want nil/nil", infos, err)
	}
	tr, err := Open(root, sessread1303ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := tr.Close(); err != nil {
		t.Fatal(err)
	}
	if err := WriteCurrent(root, sessread1303ID); err != nil {
		t.Fatal(err)
	}
	if id, err := ReadCurrent(root); err != nil || id != sessread1303ID {
		t.Fatalf("normal ReadCurrent: id=%q err=%v", id, err)
	}
	infos, err := List(root)
	if err != nil || len(infos) != 1 || infos[0].ID != sessread1303ID {
		t.Fatalf("normal List: infos=%+v err=%v", infos, err)
	}
}

func TestSessread1303AncestorSymlinkPreserved(t *testing.T) {
	real := t.TempDir()
	if err := WriteCurrent(real, sessread1303ID); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(real, alias); err != nil {
		t.Fatal(err)
	}
	if id, err := ReadCurrent(alias); err != nil || id != sessread1303ID {
		t.Fatalf("ancestor-symlink ReadCurrent: id=%q err=%v", id, err)
	}
	if _, err := List(alias); err != nil {
		t.Fatalf("ancestor-symlink List: err=%v", err)
	}
}
