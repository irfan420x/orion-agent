// Subagent state persistence (F-A17-12, rc23; locks slice 8a,
// contract r58 S7).
//
// Before this file the Manager's task registry and dead-letter
// ledger lived entirely in memory: a daemon reboot lost running
// tasks, finished results, and the evicted-but-never-charged token
// ledger, and a re-delivered brief re-spawned the task — the same
// work paid for twice. A Manager built with a store directory
// (NewManagerWithStore / NewManagerWithExecutorAndStore) persists
// to <dir>/subagent-state.json (0600, atomic temp + rename + dir
// fsync) on every state change — spawn, finish, eviction, forget,
// charge, fetch, drain, late usage — and reloads it at
// construction.
//
// Persist is operation-rebase, never snapshot overwrite (locks
// 8a): each mutation enqueues one op (upsert / mark / delete /
// ledgerAdd; drain is never queued, see drainDeadLetter), and a
// persist attempt drains the queue under the store flock —
// re-read fresh disk state, apply only the queued ops in seq
// order, write atomically, refresh the in-memory ledger and
// charged/fetched flags from the result. Two processes on one
// store dir (daemon + CLI) therefore cannot resurrect a forgotten
// task, un-mark a charge, or overwrite each other's ledger folds:
// a stale process writes only its own ops onto fresh state. A
// failed attempt (flock timeout, corrupt reload, pre-rename write
// error) leaves the ops queued for the next trigger and once at
// Shutdown; in-memory state stands (a finished task cannot roll
// back). A landed write whose dir fsync failed is success with a
// warning log (contract §2), drain excepted.
//
// Ownership: a Manager with a store dir mints an owner_id and
// creates subagent-owner-<id>.lock (O_EXCL, flock held for the
// Manager's lifetime, path inode verified against the fd) before
// it accepts spawns; only records spawned under that verified
// flock are stamped. If creation cannot be verified after bounded
// remints, persistence is disabled for this Manager (in-memory
// only, spawns unstamped) — never stamp an owner whose lock is
// not provably held. A task still running at load belongs to
// another (or a dead) owner: it reloads as failed-"lost on
// restart" in VIEW only, marked non-owned, excluded from every
// op, and never written back over the live owner's record.
//
// Reclaim lifecycle (locks 8b): at construction, after load, the
// Manager scans owner lock files and, for each whose flock is
// acquirable non-blocking (proof the owner is dead; would-block
// means alive and is skipped at once), persists that owner's
// running records as failed-lost and prunes its applied_seq /
// last_drain entries under the store flock, unlinking the lock
// file only after that write lands — the file is the retry
// token, so a failed reclaim leaves file and records exactly as
// found for the next construction. A running record whose lock
// file is missing is never reclaimed and no file is created at
// its path (restored backups skip *.lock; missing is not proof
// of death). Clean Shutdown prunes its own entries and unlinks
// its own lock file under the same landed-only rule; a shutdown
// with ops pending or own running records remaining keeps the
// file for the next construction to reclaim with proof.
//
// A corrupt or version≠1 state file starts the registry empty in
// memory (the daemon must start) and refuses every write while
// corrupt — the file stays byte-identical, ops queue pending, and
// they land once the operator fixes or deletes the file.
//
// A Manager with no store directory (NewManager /
// NewManagerWithExecutor, "" dir) behaves exactly as before:
// in-memory only, no file, no log line.
package subagent

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/irfan/orion/internal/filelock"
)

// subagentStateFileName is the persisted state's file name inside
// the store directory.
const subagentStateFileName = "subagent-state.json"

// persistedStateVersion is the only on-disk version this code
// reads or writes. A file with another version is treated as
// corrupt (log + start empty + refuse writes) rather than guessed
// at. Locks 8a adds only optional fields (owner_id, applied_seq,
// last_drain), so the version stays 1 and old binaries ignore
// them.
const persistedStateVersion = 1

// maxPersistedTasks bounds the state file: the newest finished
// tasks are kept, oldest first out; running tasks are always
// kept. The cap applies to the post-op disk state and folds
// nothing into the ledger (cap trim is not an evict op).
const maxPersistedTasks = 200

// maxPersistedOutputRunes / maxPersistedBriefRunes bound the
// strings stored per task, so one huge output cannot bloat the
// state file. Truncated values carry a marker.
const maxPersistedOutputRunes = 16 * 1024
const maxPersistedBriefRunes = 4 * 1024

// persistedTask is one task's on-disk record.
type persistedTask struct {
	ID           string        `json:"id"`
	Brief        string        `json:"brief"`
	Status       Status        `json:"status"`
	Output       string        `json:"output,omitempty"`
	Err          string        `json:"err,omitempty"`
	Tokens       int           `json:"tokens"`
	UsageSettled bool          `json:"usage_settled"`
	Charged      bool          `json:"charged"`
	Fetched      bool          `json:"fetched,omitempty"`
	ChatID       int64         `json:"chat_id"`
	StartedAt    time.Time     `json:"started_at"`
	FinishedAt   time.Time     `json:"finished_at,omitempty"`
	Duration     time.Duration `json:"duration_ns"`
	Timeout      time.Duration `json:"timeout_ns"`
	// OwnerID stamps the Manager instance that spawned the task
	// (locks 8a). Empty on records written by old binaries or by
	// a Manager whose persistence was disabled.
	OwnerID string `json:"owner_id,omitempty"`
}

// drainRecord is one owner's last_drain recovery entry: the seq
// of the drain attempt and the total its zeroing write removed,
// recorded on every drain write so an ambiguous-landed drain can
// be resolved exactly once by the caller's retry.
type drainRecord struct {
	Seq    uint64 `json:"seq"`
	Tokens int    `json:"tokens"`
	Tasks  int    `json:"tasks"`
}

// persistedState is the on-disk state.
type persistedState struct {
	Version          int             `json:"version"`
	SavedAt          time.Time       `json:"saved_at"`
	DeadLetterTokens int             `json:"dead_letter_tokens"`
	DeadLetterTasks  int             `json:"dead_letter_tasks"`
	Tasks            []persistedTask `json:"tasks"`
	// AppliedSeq is the last applied op seq per owner_id: the
	// dedupe guard that makes a queued-op retry exactly-once.
	AppliedSeq map[string]uint64 `json:"applied_seq,omitempty"`
	// LastDrain is the per-owner drain recovery record; a drain
	// sets only its own owner's entry and every other op
	// preserves all entries verbatim (they rebase onto fresh
	// state, which carries them).
	LastDrain map[string]drainRecord `json:"last_drain,omitempty"`
}

// persistOpKind enumerates the queued mutation ops (contract S7).
// Drain is deliberately absent: it is a consuming read with a
// return-value handoff and is never queued.
type persistOpKind int

const (
	opUpsert persistOpKind = iota
	opMarkCharged
	opMarkFetched
	opDeleteForget
	opDeleteEvict
	opLedgerAdd
)

// persistOp is one queued mutation. seq is this Manager's op
// sequence (shared with drain attempts); record carries the
// upsert payload; id the mark/delete target; tokens/taskDelta
// the ledgerAdd delta.
type persistOp struct {
	kind      persistOpKind
	seq       uint64
	record    persistedTask
	id        string
	tokens    int
	taskDelta int
}

// Failure-injection seams (permissions precedent). Tests swap
// them; production values are the real operations.
var (
	// subagentSyncDir fsyncs the store dir after rename; an
	// error here is the ambiguous-landed case.
	subagentSyncDir = syncSubagentDir
	// subagentWriteHook, when set, runs before the temp write;
	// an error is a pre-rename (not-landed) failure.
	subagentWriteHook func() error
	// subagentOwnerLockWindowHook, when set, runs between
	// owner-lock O_EXCL creation and flock (the create→flock
	// window pair).
	subagentOwnerLockWindowHook func(path string)
)

func syncSubagentDir(dir string) error {
	// statecap26: O_NONBLOCK+IsDir — plain os.Open blocks forever
	// on a FIFO at the dir path (planted or swap-raced).
	d, err := os.OpenFile(dir, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer d.Close()
	if info, err := d.Stat(); err != nil {
		return err
	} else if !info.IsDir() {
		return fmt.Errorf("dir-sync: %q is not a directory; refusing to sync", dir)
	}
	return d.Sync()
}

// NewManagerWithStore is NewManager with a persistence directory:
// the Manager mints its owner lock, loads any state found there
// at construction, and persists ops on every state change. An
// empty dir is in-memory-only (identical to NewManager).
func NewManagerWithStore(maxConcurrent int, dir string) *Manager {
	m := NewManager(maxConcurrent)
	m.initStore(dir)
	return m
}

// NewManagerWithExecutorAndStore is NewManagerWithExecutor with a
// persistence directory (the daemon wires cfg.DataDir; "" means
// in-memory-only).
func NewManagerWithExecutorAndStore(maxConcurrent int, exec Executor, dir string) *Manager {
	m := NewManagerWithExecutor(maxConcurrent, exec)
	m.initStore(dir)
	return m
}

// StoreDir returns the Manager's persistence directory ("" when
// in-memory-only).
func (m *Manager) StoreDir() string {
	return m.storeDir
}

// lostOnRestartErr is the failed-lost error text, shared by the
// load view transform and the persisted reclaim transform so the
// two can never drift.
const lostOnRestartErr = "subagent: task was running when the daemon stopped; result lost on restart"

// refuseSymlinkStoreDir refuses a symlinked or non-directory
// store dir (substore1304): the store dir is cfg.DataDir in
// production, and a planted symlink there redirected owner-lock
// creation, state load, owner-lock scan/reclaim unlinks, and the
// state saver into the link target. Only the final component is
// Lstat'ed, so symlinked ancestors keep working; an absent dir
// is not an error (callers keep their create-it semantics).
func refuseSymlinkStoreDir(dir string) error {
	// trailclean1312: Clean first — Lstat("link/") and
	// Lstat("link/.") report the target directory, so a
	// trailing-slash/dot spelling of a symlinked store dir
	// (cfg.DataDir is stored verbatim) skipped the refusal.
	dir = filepath.Clean(dir)
	info, err := os.Lstat(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("subagent: store dir %q is not a directory (symlink or other); refusing persistence outside it", dir)
	}
	return nil
}

// initStore wires persistence: owner lock first (creation before
// stamp), then load, then the reclaim scan. Runs at
// construction, before any spawn.
func (m *Manager) initStore(dir string) {
	m.storeDir = dir
	if dir == "" {
		return
	}
	// substore1304: refuse before load — loadPersistedState does
	// not check persistenceEnabled, so refusing only in
	// createOwnerLock would still adopt outside state. Refusal
	// is the existing failure mode: in-memory only.
	if err := refuseSymlinkStoreDir(dir); err != nil {
		m.persistDisabled = true
		log.Printf("subagent: store dir %s refused: %v; persistence disabled for this Manager (in-memory only)", dir, err)
		return
	}
	m.createOwnerLock()
	m.loadPersistedState()
	m.scanOwnerLocks()
}

// createOwnerLock mints owner_id and creates its lock file
// O_CREATE|O_EXCL|O_NOFOLLOW 0600, flocks it NB, and verifies
// the path still names the flocked inode (os.SameFile) — between
// create and flock another construction's orphan scan could
// unlink the just-created file, and stamping under an owner
// whose lock path is missing would strand its running records
// forever (missing file = no reclaim). On any mismatch/failure:
// close, stamp nothing, remint, bounded at 3 attempts; after
// that, disable persistence for this Manager. The fd is held for
// the Manager's lifetime; Shutdown unlinks the file only after
// its self-prune lands (locks 8b).
func (m *Manager) createOwnerLock() {
	// substore1304: MkdirAll no-ops on a planted symlink, so
	// refuse it before and re-check after (the dir may have
	// appeared since the first check).
	if err := refuseSymlinkStoreDir(m.storeDir); err != nil {
		m.persistDisabled = true
		log.Printf("subagent: store dir %s refused: %v; persistence disabled for this Manager (in-memory only)", m.storeDir, err)
		return
	}
	if err := os.MkdirAll(m.storeDir, 0o700); err != nil {
		m.persistDisabled = true
		log.Printf("subagent: create state dir %s: %v; persistence disabled for this Manager (in-memory only)", m.storeDir, err)
		return
	}
	if err := refuseSymlinkStoreDir(m.storeDir); err != nil {
		m.persistDisabled = true
		log.Printf("subagent: store dir %s refused: %v; persistence disabled for this Manager (in-memory only)", m.storeDir, err)
		return
	}
	for attempt := 0; attempt < 3; attempt++ {
		id, err := mintOwnerID()
		if err != nil {
			continue
		}
		path := filepath.Join(m.storeDir, ownerLockPrefix+id+ownerLockSuffix)
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR|syscall.O_NOFOLLOW, 0o600)
		if err != nil {
			continue
		}
		if subagentOwnerLockWindowHook != nil {
			subagentOwnerLockWindowHook(path)
		}
		if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			_ = f.Close()
			continue
		}
		fdInfo, fdErr := f.Stat()
		pathInfo, pathErr := os.Stat(path)
		if fdErr != nil || pathErr != nil || !os.SameFile(fdInfo, pathInfo) {
			// The path no longer names the inode we flocked:
			// stamp nothing under this ID. The file at the
			// path (if any) is not ours to unlink.
			_ = f.Close()
			continue
		}
		m.ownerID = id
		m.ownerLock = f
		m.ownerLockPath = path
		return
	}
	m.persistDisabled = true
	log.Printf("subagent: could not create a verified owner lock in %s; persistence disabled for this Manager (in-memory only, spawns unstamped)", m.storeDir)
}

// mintOwnerID returns 32 hex characters from 16 crypto-random
// bytes. Owner IDs are never reused.
func mintOwnerID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("subagent: generating owner id: %w", err)
	}
	return hex.EncodeToString(b[:]), nil
}

// persistenceEnabled reports whether ops should queue at all.
func (m *Manager) persistenceEnabled() bool {
	return m.storeDir != "" && !m.persistDisabled
}

// ownerLockPrefix / ownerLockSuffix name the per-owner lock
// files in the store dir: subagent-owner-<owner_id>.lock.
const (
	ownerLockPrefix = "subagent-owner-"
	ownerLockSuffix = ".lock"
)

// samePathInode reports whether path still names the inode f is
// open on. The create->flock window cuts both ways: a reclaimer
// must not trust a death proof, or unlink a path, that no longer
// names the inode it flocked.
func samePathInode(path string, f *os.File) bool {
	fdInfo, fdErr := f.Stat()
	pathInfo, pathErr := os.Stat(path)
	return fdErr == nil && pathErr == nil && os.SameFile(fdInfo, pathInfo)
}

// scanOwnerLocks is the construction reclaim trigger (locks 8b):
// after load, every foreign owner lock file in the store dir is
// a candidate. Running records whose lock file is missing are
// never candidates and no file is created at their path —
// missing is not proof of death (backup/restore skips *.lock).
// A persistence-disabled Manager writes nothing, reclaim
// included. Construction never fails on a candidate: failures
// keep the lock file for the next construction.
func (m *Manager) scanOwnerLocks() {
	if !m.persistenceEnabled() {
		return
	}
	entries, err := os.ReadDir(m.storeDir)
	if err != nil {
		log.Printf("subagent: scanning owner locks in %s: %v (reclaim skipped)", m.storeDir, err)
		return
	}
	type candidate struct{ owner, path string }
	var candidates []candidate
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, ownerLockPrefix) || !strings.HasSuffix(name, ownerLockSuffix) {
			continue
		}
		owner := strings.TrimSuffix(strings.TrimPrefix(name, ownerLockPrefix), ownerLockSuffix)
		if owner == "" || owner == m.ownerID {
			continue
		}
		candidates = append(candidates, candidate{owner, filepath.Join(m.storeDir, name)})
	}
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].owner < candidates[j].owner })
	for _, c := range candidates {
		m.reclaimOwner(c.owner, c.path)
	}
}

// reclaimOwner runs one candidate through death proof and, if
// dead, the reclaim/prune write. Lock order: candidate owner
// lock first, then per-path mu, then store flock — never the
// reverse.
func (m *Manager) reclaimOwner(owner, path string) {
	// O_NOFOLLOW, never O_CREATE: a symlink candidate is not
	// followed, and a missing file is not recreated.
	f, err := os.OpenFile(path, os.O_RDWR|syscall.O_NOFOLLOW, 0)
	if err != nil {
		if !os.IsNotExist(err) {
			log.Printf("subagent: opening owner lock %s: %v (left for next construction)", path, err)
		}
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		log.Printf("subagent: owner lock %s is not a regular file (left untouched)", path)
		return
	}
	// Death proof, NB only: acquired = owner dead, would-block =
	// owner alive. Reclaim never blocks or waits.
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			log.Printf("subagent: flocking owner lock %s: %v (left for next construction)", path, err)
		}
		return
	}
	if !samePathInode(path, f) {
		// The path no longer names the inode we flocked (the
		// create->flock window, or another reclaimer won):
		// the proof does not cover whatever the path names
		// now. Stamp nothing, unlink nothing.
		return
	}
	shared, landed := m.reclaimOrPrune(owner)
	if !landed {
		// The lock file is the retry token: keep it and the
		// records exactly as found; closing f releases the
		// flock and the next construction retries.
		return
	}
	// Store flock already released inside reclaimOrPrune; unlink
	// while still holding the candidate flock, and only the
	// inode we flocked.
	if samePathInode(path, f) {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			log.Printf("subagent: unlinking reclaimed owner lock %s: %v (next construction prunes it)", path, err)
		}
	}
	m.adoptReclaimed(shared)
}

// reclaimOrPrune persists one dead owner's reclaim under the
// store flock: running/pending records become failed-lost
// (mirroring the load view exactly; charged/fetched and
// identity/owner preserved) and its applied_seq / last_drain
// entries are removed in the same write — after the transform
// no running records remain, so the entries are prunable, and
// leaving them would orphan them once the lock file is
// unlinked. Nothing to change is success with no write (§2.5).
// Landed includes ambiguous-landed (rename landed, dir fsync
// failed). Returns the owner's now-finished disk records.
func (m *Manager) reclaimOrPrune(owner string) (shared []persistedTask, landed bool) {
	unlockPath := lockSubagentPath(m.statePath())
	defer unlockPath()
	lock, err := filelock.Acquire(context.Background(), m.statePath())
	if err != nil {
		log.Printf("subagent: reclaiming owner %s: %v (lock file kept)", owner, err)
		return nil, false
	}
	defer lock.Release()
	fresh, err := readDiskState(m.statePath())
	if err != nil {
		log.Printf("subagent: reclaiming owner %s: %v (lock file kept, file untouched)", owner, err)
		return nil, false
	}
	changed := false
	for i, pt := range fresh.Tasks {
		if pt.OwnerID != owner {
			continue
		}
		if pt.Status == StatusRunning || pt.Status == StatusPending {
			pt.Status = StatusFailed
			pt.Output = ""
			pt.Err = lostOnRestartErr
			pt.Tokens = 0
			pt.UsageSettled = false
			pt.FinishedAt = pt.StartedAt
			pt.Duration = 0
			fresh.Tasks[i] = pt
			changed = true
		}
		shared = append(shared, fresh.Tasks[i])
	}
	if _, ok := fresh.AppliedSeq[owner]; ok {
		delete(fresh.AppliedSeq, owner)
		changed = true
	}
	if _, ok := fresh.LastDrain[owner]; ok {
		delete(fresh.LastDrain, owner)
		changed = true
	}
	if !changed {
		return shared, true
	}
	capPersistedTasks(&fresh)
	fresh.Version = persistedStateVersion
	fresh.SavedAt = time.Now()
	landedWrite, err := writePersistedState(m.storeDir, fresh)
	if err != nil && !landedWrite {
		log.Printf("subagent: reclaiming owner %s: %v (lock file kept for next construction)", owner, err)
		return nil, false
	}
	if err != nil {
		log.Printf("subagent: reclaim write for owner %s landed but dir fsync failed: %v", owner, err)
	}
	return shared, true
}

// adoptReclaimed turns local view-only entries for a reclaimed
// owner's records into shared finished entries refreshed from
// the landed disk records: the record is finished state now, so
// forget/evict/mark follow the shared-record rules.
func (m *Manager) adoptReclaimed(shared []persistedTask) {
	if len(shared) == 0 {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, pt := range shared {
		e, ok := m.entries[pt.ID]
		if !ok || !e.nonOwned || e.ownerID != pt.OwnerID {
			continue
		}
		e.nonOwned = false
		e.status = pt.Status
		e.charged = e.charged || pt.Charged
		e.fetched = e.fetched || pt.Fetched
		var resErr error
		if pt.Err != "" {
			resErr = errors.New(pt.Err)
		}
		e.result = Result{
			TaskID:       pt.ID,
			Output:       pt.Output,
			Err:          resErr,
			Usage:        Usage{Tokens: pt.Tokens},
			UsageSettled: pt.UsageSettled,
			Duration:     pt.Duration,
			FinishedAt:   pt.FinishedAt,
		}
	}
}

// shutdownOwnerLockLocked is clean-shutdown removal (locks 8b),
// called with m.mu held after the final pending-queue attempt:
// if the queue is empty and no running records of this owner
// remain on disk, persist the self-prune (own applied_seq /
// last_drain removed; nothing to remove = no write) and unlink
// the owner lock file while holding its flock only if that
// lands. Otherwise keep the file and just close the fd — the
// next construction reclaims/prunes with proof, as for a crash.
func (m *Manager) shutdownOwnerLockLocked() {
	if m.ownerLock == nil {
		return
	}
	f, path := m.ownerLock, m.ownerLockPath
	m.ownerLock = nil
	defer f.Close()
	if !m.persistenceEnabled() || len(m.pendingOps) > 0 {
		if len(m.pendingOps) > 0 {
			log.Printf("subagent: shutdown with %d persist op(s) pending; owner lock file kept for reclaim", len(m.pendingOps))
		}
		return
	}
	if !m.pruneSelfLocked() {
		return
	}
	if samePathInode(path, f) {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			log.Printf("subagent: unlinking owner lock %s at shutdown: %v (next construction prunes it)", path, err)
		}
	}
}

// pruneSelfLocked persists the clean-shutdown self-prune under
// the store flock and reports whether the owner lock file may
// be unlinked: false when own running records remain on disk,
// the state is corrupt/unreadable, or the prune write did not
// land. Callers must hold m.mu.
func (m *Manager) pruneSelfLocked() bool {
	unlockPath := lockSubagentPath(m.statePath())
	defer unlockPath()
	lock, err := filelock.Acquire(context.Background(), m.statePath())
	if err != nil {
		log.Printf("subagent: shutdown self-prune: %v (owner lock file kept)", err)
		return false
	}
	defer lock.Release()
	fresh, err := readDiskState(m.statePath())
	if err != nil {
		log.Printf("subagent: shutdown self-prune: %v (owner lock file kept, file untouched)", err)
		return false
	}
	for _, pt := range fresh.Tasks {
		if pt.OwnerID == m.ownerID && (pt.Status == StatusRunning || pt.Status == StatusPending) {
			log.Printf("subagent: shutdown with own running task %s still on disk; owner lock file kept for reclaim", pt.ID)
			return false
		}
	}
	changed := false
	if _, ok := fresh.AppliedSeq[m.ownerID]; ok {
		delete(fresh.AppliedSeq, m.ownerID)
		changed = true
	}
	if _, ok := fresh.LastDrain[m.ownerID]; ok {
		delete(fresh.LastDrain, m.ownerID)
		changed = true
	}
	if !changed {
		return true
	}
	capPersistedTasks(&fresh)
	fresh.Version = persistedStateVersion
	fresh.SavedAt = time.Now()
	landed, err := writePersistedState(m.storeDir, fresh)
	if err != nil && !landed {
		log.Printf("subagent: shutdown self-prune: %v (owner lock file kept for next construction)", err)
		return false
	}
	if err != nil {
		log.Printf("subagent: shutdown self-prune landed but dir fsync failed: %v", err)
	}
	return true
}

// statePath is the state file's path.
func (m *Manager) statePath() string {
	return filepath.Join(m.storeDir, subagentStateFileName)
}

const maxSubagentStateBytes = 32 << 20

// Bounded state-file read (statecap12 r260): plain os.ReadFile
// blocked forever on a FIFO at the subagent-state path and loaded an
// arbitrarily large file into memory. O_NONBLOCK open, regular
// file only, cap+1 read, refuse over-cap (never truncate).
// Symlink-to-regular preserved (follow variant, statecap3/6/7
// policy; local helper until internal/statefile promotes).
func readSubagentStateBounded(path string, capBytes int64) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("state file %q is not a regular file; refusing to load", path)
	}
	data, err := io.ReadAll(io.LimitReader(f, capBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > capBytes {
		return nil, fmt.Errorf("state file %q over %d byte cap; refusing to load", path, capBytes)
	}
	return data, nil
}

// loadPersistedState rebuilds finished tasks and the dead-letter
// ledger from the state file, if any. Running/pending records
// belong to another or a dead owner: view-only failed transform,
// marked non-owned, never written back. A missing/empty file is
// a first run (silent). A corrupt file logs, starts empty, and
// refuses writes while corrupt (ops queue pending).
func (m *Manager) loadPersistedState() {
	path := m.statePath()
	data, err := readSubagentStateBounded(path, maxSubagentStateBytes)
	if err != nil {
		if os.IsNotExist(err) {
			return
		}
		log.Printf("subagent: persisted state %s unreadable (%v); starting with empty registry, writes refused while unreadable (file left untouched)", path, err)
		return
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return
	}
	var st persistedState
	if err := json.Unmarshal(data, &st); err != nil {
		log.Printf("subagent: persisted state %s corrupt (%v); starting with empty registry, writes refused while corrupt (file left untouched; ops queue pending)", path, err)
		return
	}
	if st.Version != persistedStateVersion {
		log.Printf("subagent: persisted state %s has unsupported version %d (want %d); starting with empty registry, writes refused (file left untouched; ops queue pending)", path, st.Version, persistedStateVersion)
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.deadLetterTokens = st.DeadLetterTokens
	m.deadLetterTasks = st.DeadLetterTasks
	recovered, lost := 0, 0
	for _, pt := range st.Tasks {
		entry := &taskEntry{
			task:      Task{ID: pt.ID, Brief: pt.Brief, Timeout: pt.Timeout, CreatedAt: pt.StartedAt, ChatID: pt.ChatID},
			status:    pt.Status,
			startedAt: pt.StartedAt,
			done:      make(chan struct{}),
			finished:  true,
			charged:   pt.Charged,
			fetched:   pt.Fetched,
			ownerID:   pt.OwnerID,
		}
		if pt.Status == StatusRunning || pt.Status == StatusPending {
			// Foreign or dead owner's task: lost in VIEW only.
			// The disk record stays running under its owner;
			// this entry is non-owned and excluded from ops.
			lost++
			entry.nonOwned = true
			entry.status = StatusFailed
			entry.result = Result{
				TaskID:       pt.ID,
				Err:          errors.New(lostOnRestartErr),
				UsageSettled: false,
				Duration:     0,
				FinishedAt:   pt.StartedAt,
			}
		} else {
			recovered++
			var resErr error
			if pt.Err != "" {
				resErr = errors.New(pt.Err)
			}
			entry.result = Result{
				TaskID:       pt.ID,
				Output:       pt.Output,
				Err:          resErr,
				Usage:        Usage{Tokens: pt.Tokens},
				UsageSettled: pt.UsageSettled,
				Duration:     pt.Duration,
				FinishedAt:   pt.FinishedAt,
			}
		}
		close(entry.done)
		m.entries[pt.ID] = entry
	}
	if recovered > 0 || lost > 0 || st.DeadLetterTasks > 0 {
		log.Printf("subagent: recovered %d finished task(s) and dead-letter ledger (%d tokens, %d tasks) from %s; %d running task(s) were lost on restart", recovered, st.DeadLetterTokens, st.DeadLetterTasks, path, lost)
	}
}

// entryRecordLocked renders one entry as its persisted record
// (the upsert payload). Callers must hold m.mu.
func (m *Manager) entryRecordLocked(e *taskEntry) persistedTask {
	pt := persistedTask{
		ID:        e.task.ID,
		Brief:     truncateRunes(e.task.Brief, maxPersistedBriefRunes),
		Status:    e.status,
		Charged:   e.charged,
		Fetched:   e.fetched,
		ChatID:    e.task.ChatID,
		StartedAt: e.startedAt,
		Timeout:   e.task.Timeout,
		OwnerID:   e.ownerID,
	}
	if e.finished {
		pt.Output = truncateRunes(e.result.Output, maxPersistedOutputRunes)
		pt.Tokens = e.result.Usage.Tokens
		pt.UsageSettled = e.result.UsageSettled
		pt.FinishedAt = e.result.FinishedAt
		pt.Duration = e.result.Duration
		if e.result.Err != nil {
			pt.Err = e.result.Err.Error()
		}
	}
	return pt
}

// allocSeqLocked returns the next op/drain seq. Callers hold mu.
func (m *Manager) allocSeqLocked() uint64 {
	seq := m.nextSeq
	m.nextSeq++
	return seq
}

// queueOpLocked enqueues one mutation op (no-op when persistence
// is off). Callers must hold m.mu and call attemptPersistLocked
// before releasing it, so the synchronous persist attempt the
// claim qualifier promises actually happens.
func (m *Manager) queueOpLocked(op persistOp) {
	if !m.persistenceEnabled() {
		return
	}
	op.seq = m.allocSeqLocked()
	m.pendingOps = append(m.pendingOps, op)
}

// persistSnapshot flushes queued ops (the §2.5 Save shape: no
// pending ops = no write, never a snapshot). Kept as the named
// flush seam for tests and Shutdown.
func (m *Manager) persistSnapshot() {
	m.mu.Lock()
	defer m.mu.Unlock()
	_ = m.attemptPersistLocked()
}

// Per-path in-process mutexes, canonicalised and refcounted
// (permissions s7 pattern): filelock's registry errors a second
// Acquire of a held path by name, assuming same-file same-process
// contention serialises on the store mu — but Manager mu is
// per-instance, so two Managers on one dir queue here instead of
// erroring. Order everywhere: m.mu → path mu → flock.
type subagentPathMu struct {
	mu   sync.Mutex
	refs int
}

var subagentPathMus = struct {
	sync.Mutex
	byPath map[string]*subagentPathMu
}{byPath: map[string]*subagentPathMu{}}

func lockSubagentPath(path string) func() {
	dir := filepath.Dir(path)
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		dir = resolved
	} else if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	key := filepath.Join(dir, filepath.Base(path))
	subagentPathMus.Lock()
	entry, ok := subagentPathMus.byPath[key]
	if !ok {
		entry = &subagentPathMu{}
		subagentPathMus.byPath[key] = entry
	}
	entry.refs++
	subagentPathMus.Unlock()
	entry.mu.Lock()
	return func() {
		entry.mu.Unlock()
		subagentPathMus.Lock()
		entry.refs--
		if entry.refs == 0 {
			delete(subagentPathMus.byPath, key)
		}
		subagentPathMus.Unlock()
	}
}

// attemptPersistLocked drains the pending-op queue onto fresh
// disk state under flock. Callers must hold m.mu. Landed
// (including ambiguous dir-fsync failure: nil + warning log)
// clears the queue and refreshes in-memory ledger/flags from the
// written state. Not-landed (flock, corrupt reload, pre-rename
// write) keeps the queue and in-memory state, logs, and returns
// the error; the next trigger retries. Empty queue = no write.
func (m *Manager) attemptPersistLocked() error {
	if !m.persistenceEnabled() || len(m.pendingOps) == 0 {
		return nil
	}
	unlockPath := lockSubagentPath(m.statePath())
	defer unlockPath()
	lock, err := filelock.Acquire(context.Background(), m.statePath())
	if err != nil {
		log.Printf("subagent: persisting state: %v (ops stay queued)", err)
		return err
	}
	defer lock.Release()
	fresh, err := readDiskState(m.statePath())
	if err != nil {
		log.Printf("subagent: persisting state: %v (ops stay queued, file untouched)", err)
		return err
	}
	for _, op := range m.pendingOps {
		if op.seq <= fresh.AppliedSeq[m.ownerID] {
			continue // already applied: exactly-once dedupe
		}
		applyPersistOp(&fresh, op)
		if fresh.AppliedSeq == nil {
			fresh.AppliedSeq = map[string]uint64{}
		}
		fresh.AppliedSeq[m.ownerID] = op.seq
	}
	capPersistedTasks(&fresh)
	fresh.Version = persistedStateVersion
	fresh.SavedAt = time.Now()
	landed, err := writePersistedState(m.storeDir, fresh)
	if err != nil && !landed {
		log.Printf("subagent: persisting state: %v (ops stay queued)", err)
		return err
	}
	if err != nil {
		log.Printf("subagent: state write landed but dir fsync failed: %v", err)
	}
	m.pendingOps = nil
	m.refreshFromDiskLocked(fresh)
	return nil
}

// applyPersistOp applies one op's delta to fresh disk state.
func applyPersistOp(st *persistedState, op persistOp) {
	switch op.kind {
	case opUpsert:
		for i, pt := range st.Tasks {
			if pt.ID == op.record.ID {
				st.Tasks[i] = mergeUpsert(pt, op.record)
				return
			}
		}
		st.Tasks = append(st.Tasks, op.record)
	case opMarkCharged, opMarkFetched:
		for i, pt := range st.Tasks {
			if pt.ID == op.id {
				if op.kind == opMarkCharged {
					st.Tasks[i].Charged = true
				} else {
					st.Tasks[i].Fetched = true
				}
				return
			}
		}
		// Absent on disk (forgotten/evicted/trimmed elsewhere):
		// no-op, never resurrects the record.
	case opDeleteForget:
		st.Tasks = removeTask(st.Tasks, op.id)
	case opDeleteEvict:
		for _, pt := range st.Tasks {
			if pt.ID == op.id {
				// Fold decided on the DISK record: a charge
				// recorded by another process is not folded
				// again.
				st.DeadLetterTasks++
				if !pt.Charged && pt.UsageSettled {
					st.DeadLetterTokens += pt.Tokens
				}
				break
			}
		}
		st.Tasks = removeTask(st.Tasks, op.id)
	case opLedgerAdd:
		st.DeadLetterTokens += op.tokens
		st.DeadLetterTasks += op.taskDelta
	}
}

func removeTask(tasks []persistedTask, id string) []persistedTask {
	for i, pt := range tasks {
		if pt.ID == id {
			return append(tasks[:i], tasks[i+1:]...)
		}
	}
	return tasks
}

// mergeUpsert merges an upsert payload onto the disk record
// (contract field merge): identity and owner disk-wins,
// charged/fetched OR, result unit whole from one side — disk
// settled is never regressed, both-settled disk (first settled)
// wins, neither-settled the later op wins with tokens 0.
func mergeUpsert(disk, mine persistedTask) persistedTask {
	out := disk
	out.Charged = disk.Charged || mine.Charged
	out.Fetched = disk.Fetched || mine.Fetched
	if !disk.UsageSettled {
		out.Status = mine.Status
		out.Output = mine.Output
		out.Err = mine.Err
		out.Tokens = mine.Tokens
		out.UsageSettled = mine.UsageSettled
		out.FinishedAt = mine.FinishedAt
		out.Duration = mine.Duration
	}
	if !out.UsageSettled {
		out.Tokens = 0
	}
	return out
}

// capPersistedTasks trims the post-op disk state to the newest
// maxPersistedTasks finished records; running always kept, trim
// folds nothing.
func capPersistedTasks(st *persistedState) {
	finished := 0
	for _, pt := range st.Tasks {
		if pt.Status != StatusRunning && pt.Status != StatusPending {
			finished++
		}
	}
	if finished <= maxPersistedTasks {
		return
	}
	sorted := make([]persistedTask, 0, finished)
	for _, pt := range st.Tasks {
		if pt.Status != StatusRunning && pt.Status != StatusPending {
			sorted = append(sorted, pt)
		}
	}
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].FinishedAt.Equal(sorted[j].FinishedAt) {
			return sorted[i].ID < sorted[j].ID
		}
		return sorted[i].FinishedAt.After(sorted[j].FinishedAt)
	})
	keep := map[string]bool{}
	for _, pt := range sorted[:maxPersistedTasks] {
		keep[pt.ID] = true
	}
	out := st.Tasks[:0]
	for _, pt := range st.Tasks {
		if pt.Status == StatusRunning || pt.Status == StatusPending || keep[pt.ID] {
			out = append(out, pt)
		}
	}
	st.Tasks = out
}

// refreshFromDiskLocked adopts the landed disk ledger and ORs
// charged/fetched flags from disk records into local entries.
// Local entries absent on disk (forgotten elsewhere) stay as
// stale reads; only flags/ledger refresh (contract step 4).
func (m *Manager) refreshFromDiskLocked(st persistedState) {
	m.deadLetterTokens = st.DeadLetterTokens
	m.deadLetterTasks = st.DeadLetterTasks
	for _, pt := range st.Tasks {
		if e, ok := m.entries[pt.ID]; ok {
			e.charged = e.charged || pt.Charged
			e.fetched = e.fetched || pt.Fetched
		}
	}
}

// drainDeadLetter is DrainDeadLetter's store-backed path: flush
// pending ops first (queued folds must land before the total is
// read; a failed flush returns 0 with no drain write), then a
// synchronous flock read-and-zero on fresh state. Drain never
// enters the pending queue. Outcomes per contract: clean landed
// returns the disk total once; pre-rename failure returns 0, no
// op left, ledger intact; ambiguous landed returns 0 with an
// unresolved marker the caller's next drain resolves from
// last_drain exactly once. Every drain write records
// last_drain[owner]={seq,tokens,tasks}, zero-total included.
func (m *Manager) drainDeadLetter() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.persistenceEnabled() {
		total := m.deadLetterTokens
		m.deadLetterTokens = 0
		m.deadLetterTasks = 0
		return total
	}
	if err := m.attemptPersistLocked(); err != nil || len(m.pendingOps) > 0 {
		return 0
	}
	seq := m.allocSeqLocked()
	unlockPath := lockSubagentPath(m.statePath())
	defer unlockPath()
	lock, err := filelock.Acquire(context.Background(), m.statePath())
	if err != nil {
		log.Printf("subagent: draining dead-letter ledger: %v", err)
		return 0
	}
	defer lock.Release()
	fresh, err := readDiskState(m.statePath())
	if err != nil {
		log.Printf("subagent: draining dead-letter ledger: %v (ledger intact)", err)
		return 0
	}
	if m.unresolvedDrainSeq != 0 {
		if rec, ok := fresh.LastDrain[m.ownerID]; ok && rec.Seq == m.unresolvedDrainSeq {
			m.unresolvedDrainSeq = 0
			m.refreshFromDiskLocked(fresh)
			return rec.Tokens
		}
		// The ambiguous write truly did not land: fresh drain.
		m.unresolvedDrainSeq = 0
	}
	total, tasks := fresh.DeadLetterTokens, fresh.DeadLetterTasks
	fresh.DeadLetterTokens = 0
	fresh.DeadLetterTasks = 0
	if fresh.LastDrain == nil {
		fresh.LastDrain = map[string]drainRecord{}
	}
	fresh.LastDrain[m.ownerID] = drainRecord{Seq: seq, Tokens: total, Tasks: tasks}
	if fresh.AppliedSeq == nil {
		fresh.AppliedSeq = map[string]uint64{}
	}
	fresh.AppliedSeq[m.ownerID] = seq
	capPersistedTasks(&fresh)
	fresh.Version = persistedStateVersion
	fresh.SavedAt = time.Now()
	landed, err := writePersistedState(m.storeDir, fresh)
	if err != nil && !landed {
		log.Printf("subagent: draining dead-letter ledger: %v (ledger intact, no op queued)", err)
		return 0
	}
	m.refreshFromDiskLocked(fresh)
	if err != nil {
		// Ambiguous landed: sole exception to landed = success.
		// Return 0; the caller's next drain resolves the
		// recorded total exactly once.
		m.unresolvedDrainSeq = seq
		log.Printf("subagent: drain write landed but dir fsync failed: %v (total recoverable on next drain)", err)
		return 0
	}
	return total
}

// readDiskState re-reads the state file under flock. Missing or
// empty is an empty base; corrupt or version≠1 refuses.
func readDiskState(path string) (persistedState, error) {
	data, err := readSubagentStateBounded(path, maxSubagentStateBytes)
	if err != nil {
		if os.IsNotExist(err) {
			return persistedState{Version: persistedStateVersion}, nil
		}
		return persistedState{}, fmt.Errorf("subagent: read state file: %w", err)
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return persistedState{Version: persistedStateVersion}, nil
	}
	var st persistedState
	if err := json.Unmarshal(data, &st); err != nil {
		return persistedState{}, fmt.Errorf("subagent: state file corrupt, refusing overwrite: %w", err)
	}
	if st.Version != persistedStateVersion {
		return persistedState{}, fmt.Errorf("subagent: state file version %d unsupported (want %d), refusing overwrite", st.Version, persistedStateVersion)
	}
	return st, nil
}

// writePersistedState writes st atomically (temp file 0600 in the
// same directory + rename + dir fsync) and reports whether the
// write landed (rename succeeded): pre-rename errors are
// not-landed, a post-rename dir-fsync error is landed.
func writePersistedState(dir string, st persistedState) (bool, error) {
	if subagentWriteHook != nil {
		if err := subagentWriteHook(); err != nil {
			return false, err
		}
	}
	// substore1304: saver leg — a store dir swapped for a
	// symlink after construction must not redirect the
	// CreateTemp+Rename into the link target.
	if err := refuseSymlinkStoreDir(dir); err != nil {
		return false, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return false, fmt.Errorf("subagent: create state dir: %w", err)
	}
	if err := refuseSymlinkStoreDir(dir); err != nil {
		return false, err
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return false, fmt.Errorf("subagent: encode state: %w", err)
	}
	data = append(data, '\n')
	path := filepath.Join(dir, subagentStateFileName)
	tmp, err := os.CreateTemp(dir, ".subagent-state-*.tmp")
	if err != nil {
		return false, fmt.Errorf("subagent: create temp state file: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return false, fmt.Errorf("subagent: chmod temp state file: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return false, fmt.Errorf("subagent: write temp state file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return false, fmt.Errorf("subagent: sync temp state file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return false, fmt.Errorf("subagent: close temp state file: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return false, fmt.Errorf("subagent: rename temp state file: %w", err)
	}
	if err := subagentSyncDir(dir); err != nil {
		return true, fmt.Errorf("subagent: sync state dir: %w", err)
	}
	return true, nil
}

// truncateRunes caps s at max runes, appending a marker when it
// truncates.
func truncateRunes(s string, max int) string {
	if max <= 0 {
		return s
	}
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "…[truncated]"
}
