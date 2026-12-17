package review

// statecap29 r278: created review/proposals dirs were chmodded
// by path (os.Chmod follows symlink): a swap between MkdirAll
// and Chmod tightened a victim dir. NOFOLLOW fd-bound dir chmod.

import (
	"os"
	"path/filepath"
	"testing"
)

func TestStatecap29ReviewChmodDirNoFollowRefusesSymlink(t *testing.T) {
	base := t.TempDir()
	victim := filepath.Join(base, "victim")
	if err := os.Mkdir(victim, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(victim, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "review")
	if err := os.Symlink(victim, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if err := chmodDirNoFollow(link, 0o700); err == nil {
		t.Fatal("symlinked dir chmodded through, want refusal")
	}
	if info, err := os.Stat(victim); err != nil || info.Mode().Perm() != 0o755 {
		t.Fatalf("victim dir chmodded: mode=%v err=%v, want 0755 untouched", info.Mode().Perm(), err)
	}
}

func TestStatecap29ReviewInnocentCreatePreserved(t *testing.T) {
	data := t.TempDir()
	if _, err := NewStore(data); err != nil {
		t.Fatalf("innocent create: %v", err)
	}
	for _, d := range []string{filepath.Join(data, "review"), filepath.Join(data, "review", "proposals")} {
		if info, err := os.Stat(d); err != nil || info.Mode().Perm() != 0o700 {
			t.Fatalf("created dir %s mode=%v err=%v, want 0700", d, info.Mode().Perm(), err)
		}
	}
}
