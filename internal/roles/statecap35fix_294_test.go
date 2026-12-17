package roles

// statecap35fix r294 leg 2 (Vega FIX-NEEDED 3ba6f46c):
// LoadDir summed e.Info() (lstat link size) while LoadFile
// follows symlink-to-regular, so symlinks to ~1MiB role
// files bypassed the 16MiB aggregate byte cap. Bytes
// actually read must count. Innocent symlink-to-regular
// roles still load (preserved policy).

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStatecap35FixRolesSymlinkByteCapRefused(t *testing.T) {
	dataDir := t.TempDir()
	dir := RolesDirFor(dataDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	for i := 0; i < 17; i++ {
		name := fmt.Sprintf("role%02d", i)
		target := filepath.Join(outside, name+".md")
		header := "---\nname: " + name + "\ntools: [file_read]\n---\nprompt\n"
		if err := os.WriteFile(target, []byte(header), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Truncate(target, maxRoleFileBytes-100); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(dir, name+".md")); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := LoadDir(dataDir, testTools); err == nil {
		t.Fatal("17 symlinks to ~1MiB roles loaded past the 16MiB byte cap")
	} else if !strings.Contains(err.Error(), "cap") {
		t.Fatalf("symlink byte-cap refusal should name the cap, got: %v", err)
	}
}

func TestStatecap35FixRolesInnocentSymlinkPreserved(t *testing.T) {
	dataDir := t.TempDir()
	dir := RolesDirFor(dataDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "alpha.md")
	if err := os.WriteFile(target, []byte("---\nname: alpha\ntools: [file_read]\n---\nalpha prompt\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(dir, "alpha.md")); err != nil {
		t.Fatal(err)
	}
	all, err := LoadDir(dataDir, testTools)
	if err != nil || len(all) != 1 || all["alpha"].Prompt != "alpha prompt" {
		t.Fatalf("innocent symlink LoadDir = %+v, %v", all, err)
	}
}
