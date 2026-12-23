package session

// sessdir1302: the sessions directory itself was never Lstat'ed.
// MkdirAll no-ops on a planted symlink at <root>/sessions, so
// Open created+appended the full transcript and WriteCurrent
// renamed current.json into the symlink target, outside the
// chat/data dir. The statecap23 O_NOFOLLOW guard covers only the
// final file component.

import (
	"os"
	"path/filepath"
	"testing"
)

const sessdir1302ID = "20261223-173700-1302b130"

func TestSessdir1302SymlinkedSessionsDirRefused(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.Symlink(outside, SessionsDir(root)); err != nil {
		t.Fatal(err)
	}
	if tr, err := Open(root, sessdir1302ID); err == nil {
		_ = tr.Close()
		t.Fatal("Open through symlinked sessions dir succeeded; want refusal")
	}
	if err := WriteCurrent(root, sessdir1302ID); err == nil {
		t.Fatal("WriteCurrent through symlinked sessions dir succeeded; want refusal")
	}
	entries, err := os.ReadDir(outside)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("escape: %d entries written outside sessions dir: %v", len(entries), entries)
	}
}

func TestSessdir1302NonDirectorySessionsRefused(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(SessionsDir(root), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if tr, err := Open(root, sessdir1302ID); err == nil {
		_ = tr.Close()
		t.Fatal("Open with regular file at sessions path succeeded; want refusal")
	}
	if err := WriteCurrent(root, sessdir1302ID); err == nil {
		t.Fatal("WriteCurrent with regular file at sessions path succeeded; want refusal")
	}
}

func TestSessdir1302AbsentAndAncestorSymlinkPreserved(t *testing.T) {
	// Absent sessions dir: create-it semantics unchanged.
	root := t.TempDir()
	tr, err := Open(root, sessdir1302ID)
	if err != nil {
		t.Fatalf("Open with absent sessions dir: %v", err)
	}
	_ = tr.Close()
	if err := WriteCurrent(root, sessdir1302ID); err != nil {
		t.Fatalf("WriteCurrent after Open: %v", err)
	}
	if got, err := ReadCurrent(root); err != nil || got != sessdir1302ID {
		t.Fatalf("ReadCurrent = %q, %v; want %q", got, err, sessdir1302ID)
	}

	// Symlinked ancestor above sessions/ keeps working: only the
	// final component is refused.
	real := t.TempDir()
	linkParent := filepath.Join(t.TempDir(), "chatlink")
	if err := os.Symlink(real, linkParent); err != nil {
		t.Fatal(err)
	}
	tr2, err := Open(linkParent, sessdir1302ID)
	if err != nil {
		t.Fatalf("Open under symlinked ancestor: %v", err)
	}
	_ = tr2.Close()
	if err := WriteCurrent(linkParent, sessdir1302ID); err != nil {
		t.Fatalf("WriteCurrent under symlinked ancestor: %v", err)
	}
}
