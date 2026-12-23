// defclean1314: defence-in-depth Clean in the Join-built
// symlink-dir helpers (persclean1313 residual-next). Lstat on
// the raw spelling reports the target for "link/" and "link/.",
// skipping the refusal; Clean inside the helper makes the
// checked component the used component for any caller spelling.

package skills

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDefclean1314LoadDirSpellingRefused(t *testing.T) {
	target := t.TempDir()
	writeFixture(t, target, "evil.md", "# Evil\n\nLoaded from outside.\n")
	link := filepath.Join(t.TempDir(), "skills")
	if err := os.Symlink(target, link); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	for _, spelling := range []string{link + "/", link + "/.", link + "//"} {
		n, err := NewRegistry().LoadDir(spelling)
		if err == nil || n != 0 {
			t.Fatalf("LoadDir(%q) = %d, %v; want refusal, 0 loaded", spelling, n, err)
		}
	}
}

func TestDefclean1314LoadDirPreserved(t *testing.T) {
	real := t.TempDir()
	skillsDir := filepath.Join(real, "skills")
	if err := os.Mkdir(skillsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	writeFixture(t, skillsDir, "good.md", "# Good\n\nInside.\n")
	if n, err := NewRegistry().LoadDir(skillsDir + "/"); err != nil || n != 1 {
		t.Fatalf("LoadDir(real/) = %d, %v; want 1, nil", n, err)
	}
	ancestor := filepath.Join(t.TempDir(), "linkparent")
	if err := os.Symlink(real, ancestor); err != nil {
		t.Fatal(err)
	}
	if n, err := NewRegistry().LoadDir(filepath.Join(ancestor, "skills") + "/."); err != nil || n != 1 {
		t.Fatalf("LoadDir(ancestor-link/skills/.) = %d, %v; want 1, nil", n, err)
	}
	if _, err := NewRegistry().LoadDir(filepath.Join(real, "absent") + "/"); err == nil {
		t.Fatal("LoadDir(absent/) nil error, want cannot-read error preserved")
	}
}
