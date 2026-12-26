package backup

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// F05: a user manifest.json at the data root must round-trip
// byte-exact; snapshot metadata lives outside the payload (data/).
func TestF05UserManifestRoundTrip(t *testing.T) {
	dataDir := t.TempDir()
	userManifest := []byte("{\"user\":true,\"note\":\"কাল\"}\n")
	if err := os.WriteFile(filepath.Join(dataDir, "manifest.json"), userManifest, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dataDir, "data"), 0o700); err != nil {
		t.Fatal(err)
	}
	nested := []byte("nested-data-file")
	if err := os.WriteFile(filepath.Join(dataDir, "data", "manifest.json"), nested, 0o600); err != nil {
		t.Fatal(err)
	}
	snap, err := Snapshot(dataDir, filepath.Join(t.TempDir(), "backups"))
	if err != nil {
		t.Fatal(err)
	}
	// Payload under data/, metadata separate at snapshot root.
	gotPayload, err := os.ReadFile(filepath.Join(snap, "data", "manifest.json"))
	if err != nil || !bytes.Equal(gotPayload, userManifest) {
		t.Fatalf("payload manifest = %q, %v; want user bytes", gotPayload, err)
	}
	manData, err := os.ReadFile(filepath.Join(snap, manifestFileName))
	if err != nil {
		t.Fatal(err)
	}
	var man manifest
	if err := json.Unmarshal(manData, &man); err != nil {
		t.Fatal(err)
	}
	if man.Version != 2 {
		t.Fatalf("manifest version = %d, want 2", man.Version)
	}
	restoreDir := t.TempDir()
	if err := Restore(snap, restoreDir); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(restoreDir, "manifest.json"))
	if err != nil || !bytes.Equal(got, userManifest) {
		t.Fatalf("restored manifest = %q, %v; want byte-exact user file", got, err)
	}
	gotNested, err := os.ReadFile(filepath.Join(restoreDir, "data", "manifest.json"))
	if err != nil || !bytes.Equal(gotNested, nested) {
		t.Fatalf("restored nested = %q, %v", gotNested, err)
	}
}

// F05: a valid legacy v1 snapshot (payload at root) still restores.
func TestF05LegacyV1Restore(t *testing.T) {
	snap := t.TempDir()
	content := []byte("legacy-config")
	if err := os.WriteFile(filepath.Join(snap, "config.json"), content, 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(content)
	man := manifest{Version: 1, CreatedAt: time.Now(), Files: []manifestFile{
		{Path: "config.json", Size: int64(len(content)), SHA256: hex.EncodeToString(sum[:]), Mode: 0o600},
	}}
	raw, _ := json.Marshal(man)
	if err := os.WriteFile(filepath.Join(snap, manifestFileName), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	restoreDir := t.TempDir()
	if err := Restore(snap, restoreDir); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(restoreDir, "config.json"))
	if err != nil || !bytes.Equal(got, content) {
		t.Fatalf("legacy restore = %q, %v", got, err)
	}
}

// F05: corrupt v2 payload is refused explicitly, nothing written.
func TestF05CorruptV2Refused(t *testing.T) {
	dataDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dataDir, "config.json"), []byte("good"), 0o600); err != nil {
		t.Fatal(err)
	}
	snap, err := Snapshot(dataDir, filepath.Join(t.TempDir(), "backups"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(snap, "data", "config.json"), []byte("evil"), 0o600); err != nil {
		t.Fatal(err)
	}
	restoreDir := t.TempDir()
	err = Restore(snap, restoreDir)
	if err == nil || !strings.Contains(err.Error(), "corrupt") {
		t.Fatalf("corrupt restore err = %v, want explicit corrupt refusal", err)
	}
	if _, err := os.Stat(filepath.Join(restoreDir, "config.json")); !os.IsNotExist(err) {
		t.Fatalf("corrupt restore wrote file, stat err = %v", err)
	}
}
