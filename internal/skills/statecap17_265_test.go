package skills

// statecap17 r265: bounded reads in defaults.go. Plain os.ReadFile
// on the builtin manifest blocked forever on a FIFO and loaded an
// arbitrarily large file whole at every startup seeding; the .md
// legs Lstat-checked then loaded whole (race + huge regular file).
// Over-cap/non-regular must be refused (never truncated), mapping
// onto each leg's existing fail-closed/skip outcome; missing,
// valid and symlink semantics are pinned unchanged.

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func sc17NoHang(t *testing.T, what string, fn func() error) error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- fn() }()
	select {
	case err := <-done:
		return err
	case <-time.After(5 * time.Second):
		t.Fatalf("%s blocked >5s (FIFO read not refused)", what)
		return nil
	}
}

func TestStatecap17ManifestOverCapRefused(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, BuiltinManifestName),
		[]byte(strings.Repeat("x", (1<<20)+1)), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := SeedDefaults(dir)
	if err == nil || !strings.Contains(err.Error(), "byte cap") {
		t.Fatalf("over-cap manifest: err=%v, want byte-cap refusal", err)
	}
}

func TestStatecap17ManifestFIFORefused(t *testing.T) {
	dir := t.TempDir()
	if err := syscall.Mkfifo(filepath.Join(dir, BuiltinManifestName), 0o600); err != nil {
		t.Fatal(err)
	}
	err := sc17NoHang(t, "SeedDefaults manifest FIFO", func() error {
		_, err := SeedDefaults(dir)
		return err
	})
	if err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Fatalf("FIFO manifest: err=%v, want non-regular refusal", err)
	}
}

func TestStatecap17ManifestMissingAndSymlinkPinned(t *testing.T) {
	dir := t.TempDir()
	res, err := SeedDefaults(dir)
	if err != nil || res.Seeded == 0 {
		t.Fatalf("missing manifest must seed: res=%+v err=%v", res, err)
	}
	// Symlink-to-regular manifest stays followed (current behaviour).
	dir2 := t.TempDir()
	real := filepath.Join(dir2, "real-manifest.json")
	if err := os.WriteFile(real, []byte(`{"version":1,"skills":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, filepath.Join(dir2, BuiltinManifestName)); err != nil {
		t.Fatal(err)
	}
	if _, err := SeedDefaults(dir2); err != nil {
		t.Fatalf("symlinked manifest must load: %v", err)
	}
}

func TestStatecap17ExistingNamesOversizeAndFIFOSkipped(t *testing.T) {
	dir := t.TempDir()
	big := "# huge-skill\n\n" + strings.Repeat("x", (1<<20)+1)
	if err := os.WriteFile(filepath.Join(dir, "huge.md"), []byte(big), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(dir, "pipe.md"), 0o600); err != nil {
		t.Fatal(err)
	}
	var names map[string]string
	_ = sc17NoHang(t, "existingSkillNames FIFO", func() error {
		names = existingSkillNames(dir)
		return nil
	})
	if len(names) != 0 {
		t.Fatalf("oversize/FIFO skills must be skipped, got %v", names)
	}
}

func TestStatecap17SeededOversizeEditSkippedUntouched(t *testing.T) {
	dir := t.TempDir()
	if _, err := SeedDefaults(dir); err != nil {
		t.Fatal(err)
	}
	defaults, err := BuiltinDefaults()
	if err != nil || len(defaults) == 0 {
		t.Fatalf("defaults: %v", err)
	}
	path := filepath.Join(dir, defaults[0].FileName)
	big := strings.Repeat("y", (1<<20)+1)
	if err := os.WriteFile(path, []byte(big), 0o600); err != nil {
		t.Fatal(err)
	}
	res, err := SeedDefaults(dir)
	if err != nil {
		t.Fatalf("oversize user edit must skip, not error: %v", err)
	}
	if res.Skipped == 0 {
		t.Fatalf("oversize user edit must count skipped: %+v", res)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != big {
		t.Fatalf("oversize user edit must be untouched: err=%v len=%d", err, len(data))
	}
}
