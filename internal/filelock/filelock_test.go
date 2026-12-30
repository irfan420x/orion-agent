//go:build !windows

package filelock

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// Locks slice 3 (contract r58 S6 + §5 S6 pairs): shared flock
// helper — NB+retry+bounded timeout, O_CLOEXEC, self-deadlock
// errors by name instead of hanging, release by close, lock
// file never deleted.

func TestAcquireReleaseReacquire(t *testing.T) {
	dataFile := filepath.Join(t.TempDir(), "memory.json")
	lk, err := Acquire(context.Background(), dataFile)
	if err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(dataFile + ".lock")
	if err != nil {
		t.Fatalf("lock file: %v", err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("lock file mode = %o, want 600", fi.Mode().Perm())
	}
	lk.Release()
	lk.Release() // idempotent
	if _, err := os.Stat(dataFile + ".lock"); err != nil {
		t.Errorf("lock file deleted on release: %v", err)
	}
	lk2, err := Acquire(context.Background(), dataFile)
	if err != nil {
		t.Fatalf("re-acquire after release: %v", err)
	}
	lk2.Release()
}

func TestAcquireNestedSameProcessErrorsByName(t *testing.T) {
	dataFile := filepath.Join(t.TempDir(), "budget.json")
	lk, err := Acquire(context.Background(), dataFile)
	if err != nil {
		t.Fatal(err)
	}
	defer lk.Release()
	start := time.Now()
	_, err = Acquire(context.Background(), dataFile)
	if !errors.Is(err, ErrHeldInProcess) {
		t.Fatalf("nested acquire err = %v, want ErrHeldInProcess", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Errorf("nested acquire took %v, want immediate named error, never a hang", elapsed)
	}
	// A different store file is independent.
	other, err := Acquire(context.Background(), filepath.Join(filepath.Dir(dataFile), "sessions.json"))
	if err != nil {
		t.Fatalf("different file acquire: %v", err)
	}
	other.Release()
}

func TestAcquireContendedTimesOutByName(t *testing.T) {
	dataFile := filepath.Join(t.TempDir(), "memory.json")
	// Another open-file-description holds the flock (the
	// other-process shape; flock is per-OFD).
	holder, err := os.OpenFile(dataFile+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Close()
	if err := syscall.Flock(int(holder.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	_, err = AcquireTimeout(context.Background(), dataFile, 150*time.Millisecond)
	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("contended acquire err = %v, want ErrTimeout", err)
	}
	if elapsed := time.Since(start); elapsed < 150*time.Millisecond || elapsed > 5*time.Second {
		t.Errorf("timeout after %v, want ~150ms bound", elapsed)
	}
	// Holder releases: acquire now succeeds (retry path).
	if err := syscall.Flock(int(holder.Fd()), syscall.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	lk, err := AcquireTimeout(context.Background(), dataFile, 2*time.Second)
	if err != nil {
		t.Fatalf("acquire after holder release: %v", err)
	}
	lk.Release()
}

func TestAcquireContextCancel(t *testing.T) {
	dataFile := filepath.Join(t.TempDir(), "memory.json")
	holder, err := os.OpenFile(dataFile+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Close()
	if err := syscall.Flock(int(holder.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Acquire(ctx, dataFile); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled acquire err = %v, want context.Canceled", err)
	}
}

func TestLockFDIsCloexec(t *testing.T) {
	dataFile := filepath.Join(t.TempDir(), "memory.json")
	lk, err := Acquire(context.Background(), dataFile)
	if err != nil {
		t.Fatal(err)
	}
	defer lk.Release()
	flags, _, errno := syscall.Syscall(syscall.SYS_FCNTL, lk.f.Fd(), syscall.F_GETFD, 0)
	if errno != 0 {
		t.Fatalf("fcntl F_GETFD: %v", errno)
	}
	if flags&syscall.FD_CLOEXEC == 0 {
		t.Error("lock fd missing FD_CLOEXEC: a spawned child would inherit and hold the lock past parent death")
	}
}
