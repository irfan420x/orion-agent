// Package filelock is the shared cross-process flock helper for
// Orion's data stores (locks contract r58 S6, decision D9/D10).
//
// Every store seam that rebases under flock (slices 4-8) takes
// its lock through here so lock discipline cannot drift per
// copy: lock file is <data file>.lock beside the data file,
// opened 0600 via os.OpenFile (Go sets O_CLOEXEC, so a spawned
// child never inherits the fd and holds the lock past the
// parent's death), LOCK_EX|LOCK_NB with retry up to a bounded
// timeout (default 10s, the planning precedent) or ctx
// cancellation — never unbounded blocking while a caller holds
// its in-process mu. Release is close; the lock file itself is
// never deleted (deleting breaks flock identity: a holder locks
// the unlinked inode while a newcomer creates and locks a fresh
// file at the same path, and both believe they hold it).
//
// Global order (contract §2): in-process mu first, then flock,
// everywhere; never hold two store flocks at once; never call
// another store's op while holding a flock. This package cannot
// enforce the mu half — call sites own it.
//
// Self-deadlock: flock is per open-file-description, so the same
// process opening the same .lock twice blocks against itself.
// Acquire tracks held lock paths in-process and a second
// Acquire of an already-held path fails immediately with
// ErrHeldInProcess instead of hanging (contract §5 S6: nested
// op completes or errors by name, never hangs). Named tradeoff:
// same-process contention on one file from another goroutine
// also errors instead of queueing — planned seams serialize on
// the store mu before flock, so same-file same-process
// contention is a nesting or second-instance bug, not a queue
// case, and failing by name surfaces it.
//
// Existing hand-rolled flock sites (planning, skills stats,
// inbox, room, review, transcript, instance lock) are NOT
// migrated here (D9: shared helper for new seams).
package filelock

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

// DefaultTimeout bounds Acquire's retry loop (D10: 10s
// planning-style bound).
const DefaultTimeout = 10 * time.Second

// retryInterval is the LOCK_NB retry cadence.
const retryInterval = 10 * time.Millisecond

// ErrTimeout is returned when the flock stays contended past
// the bound. The op that wanted the lock has not run; callers
// must not diverge in-memory state (contract §2).
var ErrTimeout = errors.New("filelock: timed out waiting for lock")

// ErrHeldInProcess is returned when this process already holds
// the same lock path: a nested op or second store instance on
// one file, which would otherwise self-deadlock.
var ErrHeldInProcess = errors.New("filelock: lock already held by this process")

// held tracks lock paths held by this process, keyed by
// canonical absolute path.
var held = struct {
	sync.Mutex
	paths map[string]struct{}
}{paths: map[string]struct{}{}}

// Lock is one held flock. Release closes the fd; the lock file
// stays on disk.
type Lock struct {
	f    *os.File
	path string // canonical lock-file path, registry key
	once sync.Once
}

// Path returns the lock file's path (<data file>.lock).
func (l *Lock) Path() string { return l.path }

// Release drops the flock by closing the fd. Idempotent. The
// lock file is never deleted (see package comment).
func (l *Lock) Release() {
	l.once.Do(func() {
		held.Lock()
		delete(held.paths, l.path)
		held.Unlock()
		_ = l.f.Close()
	})
}

// Acquire takes the flock for dataFile (<dataFile>.lock) with
// the default 10s bound.
func Acquire(ctx context.Context, dataFile string) (*Lock, error) {
	return AcquireTimeout(ctx, dataFile, DefaultTimeout)
}

// AcquireTimeout is Acquire with a caller-chosen bound.
// timeout <= 0 means a single non-blocking attempt.
func AcquireTimeout(ctx context.Context, dataFile string, timeout time.Duration) (*Lock, error) {
	if dataFile == "" {
		return nil, fmt.Errorf("filelock: data file path must not be empty")
	}
	lockPath := dataFile + ".lock"
	abs, err := filepath.Abs(lockPath)
	if err != nil {
		return nil, fmt.Errorf("filelock: resolve lock path %q: %w", lockPath, err)
	}
	// Claim the in-process registry slot before opening: a
	// nested/second-instance Acquire errors by name here
	// instead of flocking against itself. The slot is dropped
	// on every failure path below.
	held.Lock()
	if _, ok := held.paths[abs]; ok {
		held.Unlock()
		return nil, fmt.Errorf("%w: %s", ErrHeldInProcess, abs)
	}
	held.paths[abs] = struct{}{}
	held.Unlock()
	unclaim := func() {
		held.Lock()
		delete(held.paths, abs)
		held.Unlock()
	}

	// statecap22 r271: O_NOFOLLOW + regular-only — a symlinked
	// .lock flocked the target inode (false contention / split
	// lock identity), a FIFO/device plant made exclusion depend
	// on a replaceable non-regular inode. Refuse into the
	// existing open-error leg; never unlink/repair the plant.
	f, err := os.OpenFile(abs, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		unclaim()
		return nil, fmt.Errorf("filelock: open lock file %q: %w", abs, err)
	}
	if info, serr := f.Stat(); serr != nil || !info.Mode().IsRegular() {
		_ = f.Close()
		unclaim()
		return nil, fmt.Errorf("filelock: lock file %q is not a regular file; refusing", abs)
	}
	deadline := time.Now().Add(timeout)
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return &Lock{f: f, path: abs}, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			_ = f.Close()
			unclaim()
			return nil, fmt.Errorf("filelock: flock %q: %w", abs, err)
		}
		if cerr := ctx.Err(); cerr != nil {
			_ = f.Close()
			unclaim()
			return nil, cerr
		}
		if !time.Now().Before(deadline) {
			_ = f.Close()
			unclaim()
			return nil, fmt.Errorf("%w: %s", ErrTimeout, abs)
		}
		select {
		case <-ctx.Done():
			_ = f.Close()
			unclaim()
			return nil, ctx.Err()
		case <-time.After(retryInterval):
		}
	}
}
