package filelock

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestHostLockAndIdentity(t *testing.T) {
	path := filepath.Join(t.TempDir(), "বাংলা file.lock")
	open := func() *os.File {
		f, err := OpenFile(path, os.O_RDWR|os.O_CREATE|NoFollow, 0600)
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	a, b := open(), open()
	defer b.Close()
	defer a.Close()
	if err := LockHandle(a, false); err != nil {
		t.Fatal(err)
	}
	if err := LockHandle(b, false); !errors.Is(err, syscall.EWOULDBLOCK) {
		t.Fatalf("contention: %v", err)
	}
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	if err := LockHandle(b, false); err != nil {
		t.Fatal(err)
	}
	info, err := b.Stat()
	if err != nil {
		t.Fatal(err)
	}
	if n, err := LinkCount(b, info); err != nil || n != 1 {
		t.Fatalf("link count %d %v", n, err)
	}
	if _, _, err := FileID(path, info); err != nil {
		t.Fatal(err)
	}
}

func TestHostNoFollow(t *testing.T) {
	dir := t.TempDir()
	file, link := filepath.Join(dir, "target"), filepath.Join(dir, "link")
	if err := os.WriteFile(file, []byte("data"), 0600); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	f, err := OpenRootFile(root, "target", os.O_RDONLY|NoFollow, 0)
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
	if err := os.Symlink(file, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if f, err := OpenFile(link, os.O_RDONLY|NoFollow, 0); err == nil {
		f.Close()
		t.Fatal("opened symlink")
	}
	if f, err := OpenRootFile(root, "link", os.O_RDONLY|NoFollow, 0); err == nil {
		f.Close()
		t.Fatal("opened rooted symlink")
	}
}
