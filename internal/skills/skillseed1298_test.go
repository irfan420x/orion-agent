package skills

// skillseed1298: SeedDefaults must refuse a symlinked skills dir
// instead of seeding builtin .md files + the manifest into the
// link target (saver-symlink-containment class, statssave1297
// residual). Symlinked ancestors and an absent dir keep working;
// a symlinked manifest file inside a real dir is replaced, not
// followed, on write.

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSkillseed1298SymlinkedSkillDirRefused(t *testing.T) {
	base := t.TempDir()
	target := filepath.Join(base, "target")
	if err := os.MkdirAll(target, 0o700); err != nil {
		t.Fatalf("mkdir target: %v", err)
	}
	skillDir := filepath.Join(base, "skills")
	if err := os.Symlink(target, skillDir); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	if _, err := SeedDefaults(skillDir); err == nil {
		t.Fatal("SeedDefaults through symlinked skills dir: err = nil, want refusal")
	}
	entries, err := os.ReadDir(target)
	if err != nil {
		t.Fatalf("readdir target: %v", err)
	}
	if len(entries) != 0 {
		names := make([]string, len(entries))
		for i, e := range entries {
			names[i] = e.Name()
		}
		t.Errorf("seeded files escaped into symlink target: %v", names)
	}
}

func TestSkillseed1298AncestorSymlinkAndAbsentDirSeed(t *testing.T) {
	base := t.TempDir()
	real := filepath.Join(base, "real")
	if err := os.MkdirAll(real, 0o700); err != nil {
		t.Fatalf("mkdir real: %v", err)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	// Absent skills dir under a symlinked ancestor: still seeds.
	skillDir := filepath.Join(link, "skills")
	res, err := SeedDefaults(skillDir)
	if err != nil {
		t.Fatalf("SeedDefaults under symlinked ancestor: %v", err)
	}
	defaults, err := BuiltinDefaults()
	if err != nil {
		t.Fatalf("BuiltinDefaults: %v", err)
	}
	if res.Seeded != len(defaults) {
		t.Errorf("Seeded = %d, want %d", res.Seeded, len(defaults))
	}
	if _, err := os.Lstat(filepath.Join(real, "skills", BuiltinManifestName)); err != nil {
		t.Errorf("manifest not seeded under real ancestor: %v", err)
	}
}

func TestSkillseed1298ManifestFileSymlinkReplacedNotFollowed(t *testing.T) {
	base := t.TempDir()
	skillDir := filepath.Join(base, "skills")
	if err := os.MkdirAll(skillDir, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	outside := filepath.Join(base, "outside-manifest.json")
	const outsideContent = "{\"version\":1,\"skills\":{}}\n"
	if err := os.WriteFile(outside, []byte(outsideContent), 0o600); err != nil {
		t.Fatalf("write outside: %v", err)
	}
	manifestPath := filepath.Join(skillDir, BuiltinManifestName)
	if err := os.Symlink(outside, manifestPath); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	if _, err := SeedDefaults(skillDir); err != nil {
		t.Fatalf("SeedDefaults: %v", err)
	}
	got, err := os.ReadFile(outside)
	if err != nil {
		t.Fatalf("read outside: %v", err)
	}
	if string(got) != outsideContent {
		t.Error("manifest write followed the file symlink into the outside file")
	}
	info, err := os.Lstat(manifestPath)
	if err != nil {
		t.Fatalf("lstat manifest: %v", err)
	}
	if !info.Mode().IsRegular() {
		t.Error("manifest path is not a regular file after seeding (link not replaced)")
	}
}
