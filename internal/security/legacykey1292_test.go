package security

// legacykey1292: the legacy-key reads inside
// loadAuditKeyReadOnly must be fd-pinned to the log dir.
// Before the fix both legs were path-based
// (readAuditStateFileBounded on <dir>/audit.key), so a
// planted symlinked final log dir — or a dir swap after
// auditverify1291's Lstat check — resolved the legacy key
// outside the intended dir and a planted key there
// authenticated the chain. auditkey1289 guards only the
// sibling <dir>-keys dir. Missing-key semantics,
// symlinked ancestors and a symlinked legacy file
// (statecap15/29 pin) are preserved.

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// legacykey1292Plant builds base/real/audit.key (planted
// legacy key) and base/link -> base/real, returning the
// link dir path a verifier would be pointed at.
func legacykey1292Plant(t *testing.T, key []byte) (linkDir string) {
	t.Helper()
	base := t.TempDir()
	realDir := filepath.Join(base, "real")
	if err := os.MkdirAll(realDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(realDir, auditKeyFilename), key, 0o600); err != nil {
		t.Fatal(err)
	}
	linkDir = filepath.Join(base, "link")
	if err := os.Symlink(realDir, linkDir); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	return linkDir
}

func TestLegacyKeySymlinkedLogDirRefused1292(t *testing.T) {
	planted := bytes.Repeat([]byte("p"), auditKeyLen)
	linkDir := legacykey1292Plant(t, planted)
	got, err := loadAuditKeyReadOnly(linkDir)
	if err == nil {
		t.Fatalf("legacy key through symlinked log dir loaded (%d bytes), want refusal", len(got))
	}
	if bytes.Equal(got, planted) {
		t.Fatal("planted legacy key returned through symlinked log dir")
	}
}

func TestLegacyKeyProbeSymlinkedLogDirRefused1292(t *testing.T) {
	// Both-keys leg: a real new-location key exists for the
	// link path and the legacy probe through the symlinked
	// dir finds identical bytes — today that returns the
	// key; the probe must refuse instead of resolving
	// outside the intended dir.
	key := bytes.Repeat([]byte("k"), auditKeyLen)
	linkDir := legacykey1292Plant(t, key)
	if err := os.MkdirAll(auditKeyDir(linkDir), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(auditKeyPath(linkDir), key, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadAuditKeyReadOnly(linkDir); err == nil {
		t.Fatal("legacy probe through symlinked log dir = nil error, want refusal")
	}
}

func TestLegacyKeyRealDirStillLoads1292(t *testing.T) {
	dir := t.TempDir()
	key := bytes.Repeat([]byte("k"), auditKeyLen)
	if err := os.WriteFile(auditKeyLegacyPath(dir), key, 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := loadAuditKeyReadOnly(dir)
	if err != nil || !bytes.Equal(got, key) {
		t.Fatalf("legacy key in real dir: %v %v", got, err)
	}
}

func TestLegacyKeySymlinkedAncestorStillLoads1292(t *testing.T) {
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
	got, err := loadAuditKeyReadOnly(filepath.Join(linkAncestor, "data"))
	if err != nil || !bytes.Equal(got, key) {
		t.Fatalf("legacy key via symlinked ancestor: %v %v", got, err)
	}
}

func TestLegacyKeyMissingDirStillNil1292(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "absent")
	key, err := loadAuditKeyReadOnly(dir)
	if err != nil || key != nil {
		t.Fatalf("missing dir read-only key: %v %v, want nil nil", key, err)
	}
	// New key present but log dir absent: the legacy probe
	// stays a missing-file no-op, not an error.
	want := bytes.Repeat([]byte("k"), auditKeyLen)
	if err := os.MkdirAll(auditKeyDir(dir), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(auditKeyPath(dir), want, 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := loadAuditKeyReadOnly(dir)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("new key with absent log dir: %v %v", got, err)
	}
}

func TestLegacyKeyNonDirLogDirRefused1292(t *testing.T) {
	base := t.TempDir()
	file := filepath.Join(base, "filedata")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadAuditKeyReadOnly(file); err == nil {
		t.Fatal("legacy key with non-dir log dir = nil error, want refusal")
	}
}

func TestLegacyKeySymlinkedFileStillFollows1292(t *testing.T) {
	// statecap15/29 pin preserved (as auditkey1289 and
	// auditverify1291 kept): only the dir leg is pinned, a
	// symlinked legacy key file inside a real dir follows.
	dir := t.TempDir()
	key := bytes.Repeat([]byte("k"), auditKeyLen)
	real := filepath.Join(dir, "real.key")
	if err := os.WriteFile(real, key, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, auditKeyLegacyPath(dir)); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	got, err := loadAuditKeyReadOnly(dir)
	if err != nil || !bytes.Equal(got, key) {
		t.Fatalf("legacy key via symlinked file: %v %v", got, err)
	}
}
