package security

// auditkey1289: the audit HMAC key dir (<log-dir>-keys) read
// legs never Lstat-checked the dir. statecap29 refused a
// planted symlinked key dir on create/migrate (empty
// victim), but a symlinked key dir already containing an
// audit.key was followed by loadOrCreateAuditKey and
// loadAuditKeyReadOnly, adopting a planted key from outside
// the intended dir (and chmodding that outside file 0600).
// A known planted key forges the HMAC chain/head. Refuse a
// symlinked/non-dir key dir on every leg, fail-closed;
// symlinked key file (statecap15/29) and symlinked
// ancestors/log dir (statecap28) stay preserved.

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func auditkey1289Plant(t *testing.T) (dir, victim string, planted []byte) {
	t.Helper()
	base := t.TempDir()
	dir = filepath.Join(base, "orion")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	victim = filepath.Join(base, "victim")
	if err := os.Mkdir(victim, 0o755); err != nil {
		t.Fatal(err)
	}
	planted = bytes.Repeat([]byte{0xA5}, auditKeyLen)
	victimKey := filepath.Join(victim, auditKeyFilename)
	if err := os.WriteFile(victimKey, planted, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(victimKey, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, auditKeyDir(dir)); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	return dir, victim, planted
}

func TestAuditkey1289SymlinkedKeyDirExistingKeyRefusedLoad(t *testing.T) {
	dir, victim, _ := auditkey1289Plant(t)
	if _, err := loadOrCreateAuditKey(dir); err == nil {
		t.Fatal("planted key adopted through symlinked key dir, want refusal")
	}
	if info, err := os.Stat(filepath.Join(victim, auditKeyFilename)); err != nil || info.Mode().Perm() != 0o644 {
		t.Fatalf("victim key chmodded: mode=%v err=%v, want 0644 untouched", info.Mode().Perm(), err)
	}
}

func TestAuditkey1289SymlinkedKeyDirExistingKeyRefusedReadOnly(t *testing.T) {
	dir, _, _ := auditkey1289Plant(t)
	if _, err := loadAuditKeyReadOnly(dir); err == nil {
		t.Fatal("planted key adopted through symlinked key dir (read-only), want refusal")
	}
}

func TestAuditkey1289NonDirKeyDirRefused(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "orion")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(auditKeyDir(dir), []byte("not a dir"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := loadOrCreateAuditKey(dir); err == nil {
		t.Fatal("non-dir key dir accepted, want refusal")
	}
	if _, err := loadAuditKeyReadOnly(dir); err == nil {
		t.Fatal("non-dir key dir accepted (read-only), want refusal")
	}
}

func TestAuditkey1289SymlinkedAncestorAbsentKeyDirStillCreates(t *testing.T) {
	base := t.TempDir()
	real := filepath.Join(base, "real")
	if err := os.Mkdir(real, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	dir := filepath.Join(link, "orion")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	key, err := loadOrCreateAuditKey(dir)
	if err != nil || len(key) != auditKeyLen {
		t.Fatalf("create under symlinked ancestor: len=%d err=%v", len(key), err)
	}
	again, err := loadOrCreateAuditKey(dir)
	if err != nil || !bytes.Equal(again, key) {
		t.Fatalf("reload under symlinked ancestor: %v", err)
	}
	ro, err := loadAuditKeyReadOnly(dir)
	if err != nil || !bytes.Equal(ro, key) {
		t.Fatalf("read-only under symlinked ancestor: %v", err)
	}
	if info, err := os.Stat(auditKeyDir(dir)); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("key dir mode=%v err=%v, want 0700", info.Mode().Perm(), err)
	}
}
