package memory

import (
	"os"
	"path/filepath"
	"testing"
)

// statecap28 r277: created memories dir still enforced 0700
// via the NOFOLLOW fd chmod.
func TestTypedStoreCreatedDirMode28(t *testing.T) {
	dir := t.TempDir()
	if _, err := NewTypedStore(dir); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(filepath.Join(dir, memoriesDirName))
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o700 {
		t.Fatalf("memories dir perm = %o, want 700", fi.Mode().Perm())
	}
}
