package filelock

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestWindowsRejectUnsafeOperations(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "original")
	if err := os.WriteFile(path, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{path + ":alternate", `\\.\NUL`, `\\server\share\file`} {
		if f, err := OpenFile(bad, os.O_WRONLY|os.O_CREATE|NoFollow, 0600); err == nil {
			f.Close()
			t.Fatal(bad)
		}
	}
	if f, err := OpenFile(path, os.O_WRONLY|os.O_TRUNC|NoFollow, 0600); err == nil {
		f.Close()
		t.Fatal("truncation accepted")
	}
	link := filepath.Join(dir, "second")
	if err := os.Link(path, link); err != nil {
		t.Fatal(err)
	}
	if f, err := OpenFile(link, os.O_RDWR|NoFollow, 0600); err == nil {
		f.Close()
		t.Fatal("writable hard link accepted")
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "keep" {
		t.Fatalf("changed existing file: %q %v", b, err)
	}
}

func TestWindowsLockLifecycle(t *testing.T) {
	data := filepath.Join(t.TempDir(), "session বাংলা")
	ctx := t.Context()
	lk, err := Acquire(ctx, data)
	if err != nil {
		t.Fatal(err)
	}
	defer lk.Release()
	if _, err := Acquire(ctx, data); !errors.Is(err, ErrHeldInProcess) {
		t.Fatalf("nested acquire: %v", err)
	}
	lk.Release()
	lk.Release()
	holder, err := OpenFile(data+".lock", os.O_RDWR|NoFollow, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Close()
	if err := LockHandle(holder, false); err != nil {
		t.Fatal(err)
	}
	if _, err := AcquireTimeout(ctx, data, 50*time.Millisecond); !errors.Is(err, ErrTimeout) {
		t.Fatalf("expected timeout, got %v", err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := Acquire(cancelled, data); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
	if err := holder.Close(); err != nil {
		t.Fatal(err)
	}
	again, err := Acquire(ctx, data)
	if err != nil {
		t.Fatal(err)
	}
	again.Release()
}
