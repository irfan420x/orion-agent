package core

// personality1311: personality.md loader symlink containment.
// loadPersonality followed a planted symlink at personality.md
// itself and a symlinked dataDir final component, loading outside
// content into the system prompt. Both must refuse (default
// voice); symlinked ancestors, absent dir/file and a legit regular
// file keep existing semantics.

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPersonality1311SymlinkFileRefused(t *testing.T) {
	outside := t.TempDir()
	secret := filepath.Join(outside, "outside.md")
	if err := os.WriteFile(secret, []byte("outside voice"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.Symlink(secret, filepath.Join(dir, personalityFileName)); err != nil {
		t.Fatal(err)
	}
	if got := loadPersonality(dir); got != defaultPersonality {
		t.Fatalf("symlinked personality.md: got %q, want default", got)
	}
}

func TestPersonality1311SymlinkedDataDirRefused(t *testing.T) {
	real := t.TempDir()
	if err := os.WriteFile(filepath.Join(real, personalityFileName), []byte("linked voice"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "data")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if got := loadPersonality(link); got != defaultPersonality {
		t.Fatalf("symlinked dataDir: got %q, want default", got)
	}
}

func TestPersonality1311AncestorSymlinkAllowed(t *testing.T) {
	base := t.TempDir()
	data := filepath.Join(base, "real", "data")
	if err := os.MkdirAll(data, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(data, personalityFileName), []byte("ancestor voice"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(filepath.Join(base, "real"), link); err != nil {
		t.Fatal(err)
	}
	if got := loadPersonality(filepath.Join(link, "data")); got != "ancestor voice" {
		t.Fatalf("ancestor symlink: got %q, want %q", got, "ancestor voice")
	}
}

func TestPersonality1311AbsentAndRegularPreserved(t *testing.T) {
	if got := loadPersonality(filepath.Join(t.TempDir(), "does-not-exist")); got != defaultPersonality {
		t.Fatalf("absent dir: got %q, want default", got)
	}
	dir := t.TempDir()
	if got := loadPersonality(dir); got != defaultPersonality {
		t.Fatalf("absent file: got %q, want default", got)
	}
	if err := os.WriteFile(filepath.Join(dir, personalityFileName), []byte("regular voice"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := loadPersonality(dir); got != "regular voice" {
		t.Fatalf("regular file: got %q, want %q", got, "regular voice")
	}
	// Non-dir final component (a regular file as dir) -> default.
	if got := loadPersonality(filepath.Join(dir, personalityFileName)); got != defaultPersonality {
		t.Fatalf("non-dir dataDir: got %q, want default", got)
	}
}
