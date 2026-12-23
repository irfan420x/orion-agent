package skills

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// loaddir1299: LoadDir refused symlinked skill files but never
// Lstat'ed the directory itself, so a planted symlink at
// <dataDir>/skills loaded every regular .md file in the resolved
// target, defeating the per-file containment.

func TestLoaddir1299SymlinkedDirRefused(t *testing.T) {
	target := t.TempDir()
	writeFixture(t, target, "evil.md", "# Evil\n\nLoaded from outside the skills dir.\n")
	parent := t.TempDir()
	link := filepath.Join(parent, "skills")
	if err := os.Symlink(target, link); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	r := NewRegistry()
	n, err := r.LoadDir(link)
	if err == nil {
		t.Fatalf("LoadDir(symlinked dir) loaded %d skills with nil error, want refusal", n)
	}
	if n != 0 {
		t.Fatalf("LoadDir(symlinked dir) loaded %d, want 0", n)
	}
	if _, ok := r.Get("Evil"); ok {
		t.Fatal("skill from symlinked dir target was registered")
	}
	if !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("error %q does not name the symlink refusal", err)
	}
	// Reload inherits the refusal and keeps the old registry.
	if _, err := r.Reload(link); err == nil {
		t.Fatal("Reload(symlinked dir) returned nil error, want refusal")
	}
}

func TestLoaddir1299AncestorSymlinkPreserved(t *testing.T) {
	realParent := t.TempDir()
	skillsDir := filepath.Join(realParent, "skills")
	if err := os.Mkdir(skillsDir, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	writeFixture(t, skillsDir, "shell.md", shellSkill)
	linkParent := filepath.Join(t.TempDir(), "data")
	if err := os.Symlink(realParent, linkParent); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	r := NewRegistry()
	n, err := r.LoadDir(filepath.Join(linkParent, "skills"))
	if err != nil {
		t.Fatalf("LoadDir via symlinked ancestor: %v", err)
	}
	if n != 1 {
		t.Fatalf("loaded %d, want 1", n)
	}
}

func TestLoaddir1299AbsentAndNonDir(t *testing.T) {
	r := NewRegistry()
	missing := filepath.Join(t.TempDir(), "skills")
	if n, err := r.LoadDir(missing); err == nil || n != 0 {
		t.Fatalf("LoadDir(absent) = (%d, %v), want (0, error)", n, err)
	} else if !strings.Contains(err.Error(), "cannot read directory") {
		t.Fatalf("absent-dir error %q lost the cannot-read-directory wrap", err)
	}
	file := writeFixture(t, t.TempDir(), "skills", "not a dir\n")
	if n, err := r.LoadDir(file); err == nil || n != 0 {
		t.Fatalf("LoadDir(regular file) = (%d, %v), want (0, error)", n, err)
	}
}
