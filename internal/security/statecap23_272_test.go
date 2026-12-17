package security

// statecap23 r272: audit lock (exclusive + shared) must refuse a
// symlinked/FIFO lock file, never flock the planted inode — audit
// append/verify exclusion identity is the regular lock file.

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestStatecap23AuditSymlinkLockRefused(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "elsewhere")
	if err := os.WriteFile(target, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	lockPath := filepath.Join(dir, "audit.jsonl.lock")
	if err := os.Symlink(target, lockPath); err != nil {
		t.Fatal(err)
	}
	if unlock, err := acquireAuditLock(lockPath); err == nil {
		unlock()
		t.Fatal("symlinked audit lock flocked through (exclusive), want refusal")
	}
	if unlock, err := acquireAuditLockShared(lockPath); err == nil {
		unlock()
		t.Fatal("symlinked audit lock flocked through (shared), want refusal")
	}
}

func TestStatecap23AuditFIFOLockRefused(t *testing.T) {
	dir := t.TempDir()
	lockPath := filepath.Join(dir, "audit.jsonl.lock")
	if err := syscall.Mkfifo(lockPath, 0o600); err != nil {
		t.Fatal(err)
	}
	if unlock, err := acquireAuditLock(lockPath); err == nil {
		unlock()
		t.Fatal("FIFO audit lock flocked (exclusive), want refusal")
	}
	if unlock, err := acquireAuditLockShared(lockPath); err == nil {
		unlock()
		t.Fatal("FIFO audit lock flocked (shared), want refusal")
	}
}
