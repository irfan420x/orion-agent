package tools

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// statecap28 r277: fd-bound NOFOLLOW chmod helpers refuse
// symlink/FIFO plants promptly; regular file / plain dir keep
// exact mode semantics.
func TestChmodNoFollowHelpers28(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "victim")
	if err := os.WriteFile(target, []byte("v"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Explicit mode: umask (027 here) masks creation perms.
	if err := os.Chmod(target, 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if err := chmodRegularNoFollow(link, 0o600); err == nil {
		t.Fatal("chmodRegularNoFollow(symlink) = nil, want refusal")
	}
	if fi, _ := os.Stat(target); fi.Mode().Perm() != 0o644 {
		t.Fatalf("target perm = %o, want 644 intact", fi.Mode().Perm())
	}
	if err := chmodRegularNoFollow(target, 0o600); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(target); fi.Mode().Perm() != 0o600 {
		t.Fatalf("regular perm = %o, want 600", fi.Mode().Perm())
	}
	fifo := filepath.Join(dir, "fifo")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- chmodRegularNoFollow(fifo, 0o600) }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("chmodRegularNoFollow(FIFO) = nil, want refusal")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("chmodRegularNoFollow(FIFO) blocked")
	}
	sub := filepath.Join(dir, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	dlink := filepath.Join(dir, "dlink")
	if err := os.Symlink(sub, dlink); err != nil {
		t.Fatal(err)
	}
	if err := chmodPlainDirNoFollow(dlink, 0o700); err == nil {
		t.Fatal("chmodPlainDirNoFollow(symlink) = nil, want refusal")
	}
	if fi, _ := os.Stat(sub); fi.Mode().Perm() != 0o755 {
		t.Fatalf("dir target perm = %o, want 755 intact", fi.Mode().Perm())
	}
	if err := chmodPlainDirNoFollow(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(sub); fi.Mode().Perm() != 0o700 {
		t.Fatalf("plain dir perm = %o, want 700", fi.Mode().Perm())
	}
}
