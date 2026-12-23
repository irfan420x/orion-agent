package security

// legacycreate1293: the legacy legs inside
// loadOrCreateAuditKey / migrateAuditKey must be
// fd-pinned to the log dir. Before the fix both legacy
// reads, both removes and the migrate dir-fsync were
// path-based, so a planted symlinked final log dir
// resolved <dir>/audit.key outside the intended dir:
// the legacy-only leg adopted a planted key, migrated
// it into <dir>-keys and deleted the outside file; the
// both-keys identical leg deleted the outside file.
// auditkey1289 guards only the sibling <dir>-keys dir;
// legacykey1292 guards only the read-only verifier leg.
// Missing-dir/file semantics, symlinked ancestors and a
// symlinked legacy file (statecap15/29 pin) preserved.

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// legacycreate1293Plant builds base/real/audit.key
// (planted legacy key) and base/link -> base/real,
// returning the link dir and the planted file path.
func legacycreate1293Plant(t *testing.T, key []byte) (linkDir, planted string) {
	t.Helper()
	base := t.TempDir()
	realDir := filepath.Join(base, "real")
	if err := os.MkdirAll(realDir, 0o700); err != nil {
		t.Fatal(err)
	}
	planted = filepath.Join(realDir, auditKeyFilename)
	if err := os.WriteFile(planted, key, 0o600); err != nil {
		t.Fatal(err)
	}
	linkDir = filepath.Join(base, "link")
	if err := os.Symlink(realDir, linkDir); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	return linkDir, planted
}

func TestLegacyCreateSymlinkedLogDirRefused1293(t *testing.T) {
	plantedKey := bytes.Repeat([]byte("p"), auditKeyLen)
	linkDir, planted := legacycreate1293Plant(t, plantedKey)
	got, err := loadOrCreateAuditKey(linkDir)
	if err == nil {
		t.Fatalf("legacy key through symlinked log dir loaded (%d bytes), want refusal", len(got))
	}
	if bytes.Equal(got, plantedKey) {
		t.Fatal("planted legacy key returned through symlinked log dir")
	}
	if _, err := os.Stat(planted); err != nil {
		t.Fatalf("outside legacy file removed: %v", err)
	}
	if _, err := os.Stat(auditKeyPath(linkDir)); !os.IsNotExist(err) {
		t.Fatalf("planted key migrated into key dir: stat err=%v", err)
	}
}

func TestLegacyCreateBothKeysSymlinkedLogDirRefused1293(t *testing.T) {
	key := bytes.Repeat([]byte("k"), auditKeyLen)
	linkDir, planted := legacycreate1293Plant(t, key)
	if err := os.MkdirAll(auditKeyDir(linkDir), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(auditKeyPath(linkDir), key, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadOrCreateAuditKey(linkDir); err == nil {
		t.Fatal("both-keys probe through symlinked log dir = nil error, want refusal")
	}
	if _, err := os.Stat(planted); err != nil {
		t.Fatalf("outside legacy file deleted by both-keys leg: %v", err)
	}
}

func TestLegacyCreateMigrateSymlinkedLogDirRefused1293(t *testing.T) {
	key := bytes.Repeat([]byte("k"), auditKeyLen)
	linkDir, planted := legacycreate1293Plant(t, key)
	if err := migrateAuditKey(linkDir, key); err == nil {
		t.Fatal("migrate through symlinked log dir = nil error, want refusal")
	}
	if _, err := os.Stat(planted); err != nil {
		t.Fatalf("outside legacy file removed by migrate: %v", err)
	}
	if _, err := os.Stat(auditKeyPath(linkDir)); !os.IsNotExist(err) {
		t.Fatalf("key written by refused migrate: stat err=%v", err)
	}
}

func TestLegacyCreateRealDirMigrates1293(t *testing.T) {
	dir := t.TempDir()
	key := bytes.Repeat([]byte("k"), auditKeyLen)
	if err := os.WriteFile(auditKeyLegacyPath(dir), key, 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := loadOrCreateAuditKey(dir)
	if err != nil || !bytes.Equal(got, key) {
		t.Fatalf("legacy migrate in real dir: %v %v", got, err)
	}
	if _, err := os.Stat(auditKeyLegacyPath(dir)); !os.IsNotExist(err) {
		t.Fatalf("legacy file left after migrate: stat err=%v", err)
	}
	stored, err := os.ReadFile(auditKeyPath(dir))
	if err != nil || !bytes.Equal(stored, key) {
		t.Fatalf("migrated key stored: %v %v", stored, err)
	}
	again, err := loadOrCreateAuditKey(dir)
	if err != nil || !bytes.Equal(again, key) {
		t.Fatalf("reload after migrate: %v %v", again, err)
	}
}

func TestLegacyCreateBothKeysIdenticalRemoved1293(t *testing.T) {
	dir := t.TempDir()
	key := bytes.Repeat([]byte("k"), auditKeyLen)
	if err := os.MkdirAll(auditKeyDir(dir), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(auditKeyPath(dir), key, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(auditKeyLegacyPath(dir), key, 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := loadOrCreateAuditKey(dir)
	if err != nil || !bytes.Equal(got, key) {
		t.Fatalf("both-keys identical load: %v %v", got, err)
	}
	if _, err := os.Stat(auditKeyLegacyPath(dir)); !os.IsNotExist(err) {
		t.Fatalf("identical legacy leftover not removed: stat err=%v", err)
	}
}

func TestLegacyCreateMissingDirFreshCreate1293(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "absent")
	key, err := loadOrCreateAuditKey(dir)
	if err != nil || len(key) != auditKeyLen {
		t.Fatalf("fresh create with absent log dir: %v %v", key, err)
	}
	again, err := loadOrCreateAuditKey(dir)
	if err != nil || !bytes.Equal(again, key) {
		t.Fatalf("reload fresh key with absent log dir: %v %v", again, err)
	}
}

func TestLegacyCreateSymlinkedAncestorMigrates1293(t *testing.T) {
	base := t.TempDir()
	realDir := filepath.Join(base, "real", "data")
	if err := os.MkdirAll(realDir, 0o700); err != nil {
		t.Fatal(err)
	}
	key := bytes.Repeat([]byte("k"), auditKeyLen)
	if err := os.WriteFile(filepath.Join(realDir, auditKeyFilename), key, 0o600); err != nil {
		t.Fatal(err)
	}
	linkAncestor := filepath.Join(base, "link")
	if err := os.Symlink(filepath.Join(base, "real"), linkAncestor); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	dir := filepath.Join(linkAncestor, "data")
	got, err := loadOrCreateAuditKey(dir)
	if err != nil || !bytes.Equal(got, key) {
		t.Fatalf("legacy migrate via symlinked ancestor: %v %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(realDir, auditKeyFilename)); !os.IsNotExist(err) {
		t.Fatalf("legacy file left after ancestor migrate: stat err=%v", err)
	}
}

func TestLegacyCreateSymlinkedFileStillMigrates1293(t *testing.T) {
	// statecap15/29 pin preserved: only the dir leg is
	// pinned, a symlinked legacy key file inside a real
	// dir follows; the symlink itself is removed.
	dir := t.TempDir()
	key := bytes.Repeat([]byte("k"), auditKeyLen)
	real := filepath.Join(dir, "real.key")
	if err := os.WriteFile(real, key, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, auditKeyLegacyPath(dir)); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	got, err := loadOrCreateAuditKey(dir)
	if err != nil || !bytes.Equal(got, key) {
		t.Fatalf("legacy migrate via symlinked file: %v %v", got, err)
	}
	if _, err := os.Lstat(auditKeyLegacyPath(dir)); !os.IsNotExist(err) {
		t.Fatalf("legacy symlink left after migrate: lstat err=%v", err)
	}
	if _, err := os.Stat(real); err != nil {
		t.Fatalf("symlink target removed: %v", err)
	}
}

func TestLegacyCreateNonDirLogDirRefused1293(t *testing.T) {
	base := t.TempDir()
	file := filepath.Join(base, "filedata")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadOrCreateAuditKey(file); err == nil {
		t.Fatal("loadOrCreate with non-dir log dir = nil error, want refusal")
	}
	if _, err := os.Stat(auditKeyPath(file)); !os.IsNotExist(err) {
		t.Fatalf("key created for non-dir log dir: stat err=%v", err)
	}
}

func TestLegacyCreateSymlinkedLogDirNoLegacy1293(t *testing.T) {
	// statecap28 pin preserved standalone: a symlinked
	// final log dir with NO legacy key inside still
	// fresh-creates (and reloads) — refusal is only for
	// adopting/deleting a legacy key through the symlink.
	// auditsave1290 refuses the symlinked dir earlier in
	// NewAuditLog; this leg stays defence-in-depth.
	base := t.TempDir()
	realDir := filepath.Join(base, "real")
	if err := os.MkdirAll(realDir, 0o700); err != nil {
		t.Fatal(err)
	}
	linkDir := filepath.Join(base, "link")
	if err := os.Symlink(realDir, linkDir); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	key, err := loadOrCreateAuditKey(linkDir)
	if err != nil || len(key) != auditKeyLen {
		t.Fatalf("fresh create via symlinked log dir, no legacy: %v %v", key, err)
	}
	again, err := loadOrCreateAuditKey(linkDir)
	if err != nil || !bytes.Equal(again, key) {
		t.Fatalf("reload via symlinked log dir, no legacy: %v %v", again, err)
	}
}
