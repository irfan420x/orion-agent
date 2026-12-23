// defclean1314: defence-in-depth Clean in the Join-built
// symlink-dir helpers (persclean1313 residual-next). Lstat on
// the raw spelling reports the target for "link/" and "link/.",
// skipping the refusal; Clean inside the helper makes the
// checked component the used component for any caller spelling.

package tools

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDefclean1314ProfileBaseSpellingRefused(t *testing.T) {
	target := t.TempDir()
	link := filepath.Join(t.TempDir(), "orion")
	if err := os.Symlink(target, link); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	for _, spelling := range []string{link + "/", link + "/.", link + "//"} {
		if err := ensureBrowserProfileBase1310(spelling); err == nil {
			t.Fatalf("ensureBrowserProfileBase1310(%q) nil, want refusal", spelling)
		}
	}
}

func TestDefclean1314ProfileBasePreserved(t *testing.T) {
	real := t.TempDir()
	absent := filepath.Join(real, "orion")
	if err := ensureBrowserProfileBase1310(absent + "/"); err != nil {
		t.Fatalf("ensure(absent/) = %v, want nil + created", err)
	}
	if info, err := os.Lstat(absent); err != nil || !info.IsDir() {
		t.Fatalf("absent base not created: %v", err)
	}
	ancestor := filepath.Join(t.TempDir(), "linkparent")
	if err := os.Symlink(real, ancestor); err != nil {
		t.Fatal(err)
	}
	if err := ensureBrowserProfileBase1310(filepath.Join(ancestor, "orion") + "/."); err != nil {
		t.Fatalf("ensure(ancestor-link/orion/.) = %v, want nil", err)
	}
}
