package security

import (
	"os"
	"path/filepath"
	"testing"
)

// auditverify1291: the read-only verifier must refuse a
// symlinked/non-dir final log dir. Before the fix every
// verify read (legacy key, head, log) was path-based and
// followed a planted symlinked log dir, so a forged
// log+head+legacy-key set outside the intended dir
// verified OK.

func TestVerifyRefusesSymlinkedLogDir1291(t *testing.T) {
	real := buildVerifyLog(t, 2) // <tmp>/data/audit.jsonl, key in data-keys
	realDir := filepath.Dir(real)
	base := filepath.Dir(realDir)
	linkDir := filepath.Join(base, "linkdata")
	if err := os.Symlink(realDir, linkDir); err != nil {
		t.Fatal(err)
	}
	// Sibling key dir for the link path, so the key leg also
	// resolves (planted set is complete).
	if err := os.Symlink(realDir+"-keys", linkDir+"-keys"); err != nil {
		t.Fatal(err)
	}
	rep, err := VerifyAuditLogReadOnly(filepath.Join(linkDir, "audit.jsonl"))
	if err == nil && rep.OK {
		t.Fatalf("verify through symlinked log dir = OK (%+v), want refusal", rep)
	}
	if err == nil {
		t.Fatalf("verify through symlinked log dir: rep=%+v err=nil, want error refusal", rep)
	}
}

func TestVerifyRefusesNonDirLogDir1291(t *testing.T) {
	base := t.TempDir()
	file := filepath.Join(base, "filedata")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyAuditLogReadOnly(filepath.Join(file, "audit.jsonl")); err == nil {
		t.Fatal("verify with non-dir log dir = nil error, want refusal")
	}
}

func TestVerifyRealLogDirStillOK1291(t *testing.T) {
	path := buildVerifyLog(t, 2)
	rep, err := VerifyAuditLogReadOnly(path)
	if err != nil {
		t.Fatal(err)
	}
	if !rep.OK || rep.EntriesChecked != 2 || !rep.HeadPresent {
		t.Fatalf("verify real dir = %+v, want OK 2 entries head present", rep)
	}
	entries, rep, err := ReadVerifiedAuditEntries(path)
	if err != nil || !rep.OK || len(entries) != 2 {
		t.Fatalf("ReadVerifiedAuditEntries = %d entries rep=%+v err=%v", len(entries), rep, err)
	}
}

func TestVerifySymlinkedAncestorStillOK1291(t *testing.T) {
	real := buildVerifyLog(t, 1)
	realDir := filepath.Dir(real)
	base := filepath.Dir(realDir)
	linkBase := filepath.Join(base, "linkbase")
	if err := os.Symlink(base, linkBase); err != nil {
		t.Fatal(err)
	}
	// Final log dir itself is real; only an ancestor is a
	// symlink. Key dir derives from the same ancestor path.
	path := filepath.Join(linkBase, "data", "audit.jsonl")
	rep, err := VerifyAuditLogReadOnly(path)
	if err != nil {
		t.Fatal(err)
	}
	if !rep.OK {
		t.Fatalf("verify via symlinked ancestor = %+v, want OK", rep)
	}
	_ = realDir
}

func TestVerifyMissingLogStillError1291(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data", "audit.jsonl")
	if _, err := VerifyAuditLogReadOnly(path); err == nil {
		t.Fatal("missing log must stay an error")
	}
	if _, err := os.Stat(filepath.Dir(path)); !os.IsNotExist(err) {
		t.Fatal("verify created the log directory")
	}
}
