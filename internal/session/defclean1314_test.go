// defclean1314: defence-in-depth Clean in the Join-built
// symlink-dir helpers (persclean1313 residual-next). Lstat on
// the raw spelling reports the target for "link/" and "link/.",
// skipping the refusal; Clean inside the helper makes the
// checked component the used component for any caller spelling.

package session

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDefclean1314SpellingRefused(t *testing.T) {
	target := t.TempDir()
	link := filepath.Join(t.TempDir(), "dir")
	if err := os.Symlink(target, link); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	for _, spelling := range []string{link + "/", link + "/.", link + "//"} {
		if err := refuseSymlinkSessionsDir(spelling); err == nil {
			t.Fatalf("refuseSymlinkSessionsDir(%q) nil, want symlink refusal", spelling)
		}
	}
}

func TestDefclean1314Preserved(t *testing.T) {
	real := t.TempDir()
	dir := filepath.Join(real, "dir")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := refuseSymlinkSessionsDir(dir + "/"); err != nil {
		t.Fatalf("refuseSymlinkSessionsDir(real/) = %v, want nil", err)
	}
	if err := refuseSymlinkSessionsDir(filepath.Join(real, "absent") + "/"); err != nil {
		t.Fatalf("refuseSymlinkSessionsDir(absent/) = %v, want nil (absent semantics)", err)
	}
	ancestor := filepath.Join(t.TempDir(), "linkparent")
	if err := os.Symlink(real, ancestor); err != nil {
		t.Fatal(err)
	}
	if err := refuseSymlinkSessionsDir(filepath.Join(ancestor, "dir") + "/."); err != nil {
		t.Fatalf("refuseSymlinkSessionsDir(ancestor-link/dir/.) = %v, want nil", err)
	}
}
