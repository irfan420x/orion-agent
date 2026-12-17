package security

// statecap29 r278: audit-key dir MkdirAll+os.Chmod(path) followed
// a symlinked *-keys dir (victim tightened 0700, key written
// through); key-file os.Chmod(path) raced the bounded read.
// NOFOLLOW fd-bound dir chmod refuses the plant; key-file chmod
// is fd-bound regular-only with symlink follow preserved
// (statecap15 pin).

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestStatecap29AuditKeySymlinkedKeyDirRefused(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "orion")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	victim := filepath.Join(base, "victim")
	if err := os.Mkdir(victim, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(victim, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, auditKeyDir(dir)); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if _, err := loadOrCreateAuditKey(dir); err == nil {
		t.Fatal("audit key created through symlinked key dir, want refusal")
	}
	if info, err := os.Stat(victim); err != nil || info.Mode().Perm() != 0o755 {
		t.Fatalf("victim dir chmodded: mode=%v err=%v, want 0755 untouched", info.Mode().Perm(), err)
	}
	if entries, _ := os.ReadDir(victim); len(entries) != 0 {
		t.Fatalf("key written into victim dir: %v", entries)
	}
}

func TestStatecap29AuditKeyMigrateSymlinkedKeyDirRefused(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "orion")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	victim := filepath.Join(base, "victim")
	if err := os.Mkdir(victim, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(victim, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, auditKeyDir(dir)); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if err := migrateAuditKey(dir, bytes.Repeat([]byte{7}, auditKeyLen)); err == nil {
		t.Fatal("audit key migrated through symlinked key dir, want refusal")
	}
	if info, err := os.Stat(victim); err != nil || info.Mode().Perm() != 0o755 {
		t.Fatalf("victim dir chmodded: mode=%v err=%v, want 0755 untouched", info.Mode().Perm(), err)
	}
}

func TestStatecap29AuditKeySymlinkedKeyFilePreserved(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "orion")
	if err := os.MkdirAll(auditKeyDir(dir), 0o700); err != nil {
		t.Fatal(err)
	}
	real := filepath.Join(base, "real.key")
	key := bytes.Repeat([]byte{9}, auditKeyLen)
	if err := os.WriteFile(real, key, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(real, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, auditKeyPath(dir)); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	got, err := loadOrCreateAuditKey(dir)
	if err != nil || !bytes.Equal(got, key) {
		t.Fatalf("symlinked key load: %v %v", got, err)
	}
	if info, err := os.Stat(real); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("symlinked key not tightened: mode=%v err=%v, want 0600", info.Mode().Perm(), err)
	}
}
