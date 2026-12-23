package review

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Store persists proposals and the append-only review log under
// <dataDir>/review/. Files are 0600 in a 0700 directory, written
// atomically (temp + fsync + rename), matching the typed-memory
// store's discipline: a crash never leaves a torn proposal.
//
// The mutex is in-process only, so the sequences that must be
// exactly-once across processes take an flock on a dedicated lock
// file in the review dir (the audit-log pattern,
// internal/security): the owner DECISION lock (LockDecision,
// bounded wait) and the review RUN (TryLockRun, non-blocking: a
// second concurrent run skips instead of double-spending a model
// call). flock is per open-file-description, so fresh Store/Engine
// values in the same process contend exactly like separate
// processes (CLI vs daemon card tap), and a crashed holder
// releases it.
//
// EVERY proposal-status writer holds the decision lock for its
// whole read-modify-write (M-I3 fix 2, P1 — a Deny must never be
// resurrected by a racing writer): Engine.Apply/Reject
// (Get -> pending check -> act -> Update -> audit), Store.Add
// (list -> dedup check -> write; a stale list must not overwrite
// a rejection that landed between list and write), and the
// mistake ledger's pending-provenance update (re-Get -> pending
// check -> Update). Store.Update itself does not lock: its
// callers already hold the decision lock (flock is not
// reentrant, so a caller holding it must never call Add).
//
// Lock ordering (acyclic, checked M-I3 fix 2): engine run
// (e.mu -> run flock -> decision flock via Add -> store.mu) and
// ledger (ledger.mu -> decision flock -> store.mu) both acquire
// decision before store.mu; the decision holder (Apply/Reject)
// takes only store.mu inside and never waits on the run lock,
// the ledger, or the delivery loop, so no cycle exists.
type Store struct {
	mu           sync.Mutex
	dir          string // <dataDir>/review
	proposalsDir string
	logPath      string
	now          func() time.Time
}

// checkReviewDir refuses a symlinked/non-directory final dir
// (reviewsave1283): Stat follows a planted symlink and MkdirAll
// is a no-op on it, after which proposal/ledger temp+rename,
// log append and lock creation all landed in the resolved
// target. review/ and review/proposals/ are app-constructed,
// so a planted link there is a real escape. An absent dir is
// not an error unless mustExist; creation re-checks after
// MkdirAll. A symlinked ancestor above the checked dir (incl.
// dataDir itself) is still allowed — callers checking
// proposals must check review too, since Lstat of proposals
// alone sees a plain dir inside a swapped review target.
// Behaviour change: a legitimately symlinked review/proposals
// dir now refuses instead of silently writing through the link.
func checkReviewDir(dir string, mustExist bool) error {
	info, err := os.Lstat(filepath.Clean(dir))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) && !mustExist {
			return nil
		}
		return fmt.Errorf("review: stat dir %q: %w", dir, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("review: dir %q is not a directory (symlink refused)", dir)
	}
	return nil
}

// createReviewTemp creates an O_EXCL 0600 temp file inside an
// OpenRoot-bound dir (reviewsave1283): a dir swapped for a
// symlink after the Lstat check cannot make the temp+rename
// land outside the intended dir. Rename replaces a symlinked
// target file itself, never follows it.
func createReviewTemp(root *os.Root, prefix string) (*os.File, string, error) {
	for i := 0; i < 8; i++ {
		var suffix [8]byte
		if _, err := rand.Read(suffix[:]); err != nil {
			return nil, "", fmt.Errorf("review: temp file suffix: %w", err)
		}
		name := prefix + hex.EncodeToString(suffix[:]) + ".json"
		tmp, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err == nil {
			return tmp, name, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return nil, "", err
		}
	}
	return nil, "", errors.New("review: create temp file: too many collisions")
}

// NewStore opens (creating if needed) the review store rooted at
// dataDir.
func NewStore(dataDir string) (*Store, error) {
	if strings.TrimSpace(dataDir) == "" {
		return nil, errors.New("review: data directory must not be empty")
	}
	dir := filepath.Join(dataDir, "review")
	proposalsDir := filepath.Join(dir, "proposals")
	for _, d := range []string{dir, proposalsDir} {
		if err := checkReviewDir(d, false); err != nil {
			return nil, err
		}
		_, statErr := os.Stat(d)
		created := errors.Is(statErr, os.ErrNotExist)
		if err := os.MkdirAll(d, 0o700); err != nil {
			return nil, fmt.Errorf("review: create %q: %w", d, err)
		}
		if err := checkReviewDir(d, true); err != nil {
			return nil, err
		}
		if created {
			if err := chmodDirNoFollow(d, 0o700); err != nil {
				return nil, fmt.Errorf("review: chmod %q: %w", d, err)
			}
		}
	}
	return &Store{
		dir:          dir,
		proposalsDir: proposalsDir,
		logPath:      filepath.Join(dir, "review-log.jsonl"),
		now:          time.Now,
	}, nil
}

// ErrProposalNotFound is returned by Get when no proposal matches
// the id/prefix. It is distinct from a corrupt/unreadable store:
// callers (the mistake ledger) may treat a deleted proposal as
// owner intent, but must keep suppression state on any other error.
var ErrProposalNotFound = errors.New("review: proposal not found")

// Dir returns the review directory.
func (s *Store) Dir() string { return s.dir }

// Add stores p as a new pending proposal, assigning its dedup hash
// and id. If a proposal with the same dedup hash already exists —
// in ANY status, so a rejected suggestion is not re-proposed
// forever — Add returns it with deduped=true and writes nothing.
//
// The whole list -> dedup-check -> write sequence holds the
// decision lock (M-I3 fix 2, P1): without it, two concurrent
// Adds of the same substance (fresh Stores, cross-process) could
// both list empty, and the second write would land after the
// owner's Deny and resurrect the rejected proposal to pending.
// Callers must NOT already hold the decision lock (flock is not
// reentrant); no current caller does — Apply/Reject never Add.
func (s *Store) Add(p Proposal) (stored Proposal, deduped bool, err error) {
	unlock, err := s.LockDecision()
	if err != nil {
		return Proposal{}, false, err
	}
	defer unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	p.DedupHash = dedupHashFor(p)
	// 24 hex chars (96 bits): the old 12-char id made a collision
	// between different substances plausible at pipeline volume,
	// and Add would silently overwrite the earlier proposal file.
	p.ID = "rev-" + p.DedupHash[:24]
	existing, existingBytes, err := s.listLockedWithBytes()
	if err != nil {
		return Proposal{}, false, err
	}
	for _, e := range existing {
		if e.DedupHash == p.DedupHash {
			return e, true, nil
		}
		if e.ID == p.ID {
			return Proposal{}, false, fmt.Errorf("review: proposal id %s already exists with different substance; refusing to overwrite it", p.ID)
		}
	}
	// statecap35 r284: never create a store listLocked would
	// refuse — a new proposal at the count cap is refused
	// (a dedup hit above still returns the existing one).
	if len(existing) >= maxProposals {
		return Proposal{}, false, fmt.Errorf("review: proposal cap of %d reached; refusing to add", maxProposals)
	}
	// Bookkeeping is ours, never the proposer's: a model-set
	// applied_target/decided_at/created_at must not survive into
	// the stored record (a backdated created_at would also skew
	// list order).
	p.Status = StatusPending
	p.AppliedTarget = ""
	p.DecidedAt = time.Time{}
	p.CreatedAt = s.now().UTC()
	// statecap35fix r294: the byte leg of the same rule —
	// Add checked only count, so it could push the store
	// over the byte total cap List then refused. Refuse
	// when the existing total plus the exact bytes about
	// to be written would exceed it; nothing is written.
	data, err := marshalProposal(p)
	if err != nil {
		return Proposal{}, false, err
	}
	if existingBytes+int64(len(data)) > maxProposalsTotalBytes {
		return Proposal{}, false, fmt.Errorf("review: proposals at %d bytes, adding %d would exceed the %d byte total cap; refusing to add", existingBytes, len(data), maxProposalsTotalBytes)
	}
	if err := s.writeDataLocked(p.ID, data); err != nil {
		return Proposal{}, false, err
	}
	return p, false, nil
}

// Get loads one proposal by id or unique id prefix (the CLI shows
// full ids, but a prefix is enough to type).
func (s *Store) Get(idOrPrefix string) (Proposal, error) {
	// An empty prefix is a prefix of every id: with exactly one
	// proposal, apply "" would silently apply it.
	if strings.TrimSpace(idOrPrefix) == "" {
		return Proposal{}, fmt.Errorf("review: empty proposal id (try: orion review list --all)")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	all, err := s.listLocked()
	if err != nil {
		return Proposal{}, err
	}
	var matches []Proposal
	for _, p := range all {
		if p.ID == idOrPrefix {
			return p, nil
		}
		if strings.HasPrefix(p.ID, idOrPrefix) {
			matches = append(matches, p)
		}
	}
	switch len(matches) {
	case 1:
		return matches[0], nil
	case 0:
		return Proposal{}, fmt.Errorf("%w: %q (try: orion review list --all)", ErrProposalNotFound, idOrPrefix)
	default:
		return Proposal{}, fmt.Errorf("review: proposal prefix %q is ambiguous (%d matches); use the full id", idOrPrefix, len(matches))
	}
}

// List returns proposals in creation order, filtered by status when
// status is non-empty.
func (s *Store) List(status Status) ([]Proposal, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	all, err := s.listLocked()
	if err != nil {
		return nil, err
	}
	if status == "" {
		return all, nil
	}
	var out []Proposal
	for _, p := range all {
		if p.Status == status {
			out = append(out, p)
		}
	}
	return out, nil
}

// Update rewrites one proposal (status transitions). The id and
// dedup hash are immutable.
func (s *Store) Update(p Proposal) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.writeLocked(p)
}

// AppendLog appends one entry to the append-only review log and
// fsyncs it: the log is the audit trail, so a recorded outcome
// must survive a crash.
func (s *Store) AppendLog(e LogEntry) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e.Time.IsZero() {
		e.Time = s.now().UTC()
	}
	data, err := json.Marshal(e)
	if err != nil {
		return fmt.Errorf("review: marshal log entry: %w", err)
	}
	// reviewsave1283: refuse a review dir swapped for a symlink
	// after open before the append creates the log in its target.
	if err := checkReviewDir(s.dir, true); err != nil {
		return err
	}
	// statecap21 r270: a FIFO at the review log path blocked this
	// O_WRONLY open forever under s.mu; a symlink redirected the
	// append. O_NONBLOCK|O_NOFOLLOW + regular-only refuse.
	f, err := os.OpenFile(s.logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return fmt.Errorf("review: open review log: %w", err)
	}
	if fi, serr := f.Stat(); serr != nil || !fi.Mode().IsRegular() {
		_ = f.Close()
		if serr != nil {
			return fmt.Errorf("review: stat review log: %w", serr)
		}
		return fmt.Errorf("review: review log is not a regular file; refusing to append")
	}
	if _, err := f.Write(append(data, '\n')); err != nil {
		_ = f.Close()
		return fmt.Errorf("review: append review log: %w", err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return fmt.Errorf("review: sync review log: %w", err)
	}
	return f.Close()
}

// maxProposalBytes caps one proposals/*.json read (statecap17
// r265). Proposal bodies are validated to <=8000 runes on the
// store paths, so 1 MiB per file is generous while still bounded.
const maxProposalBytes = 1 << 20

// Aggregate proposals caps (statecap35 r284): the per-file cap
// alone left the directory total unbounded — listLocked read
// and unmarshalled every proposal into one slice on every
// List/Get/Add, and proposals are never pruned. 4096 proposals
// at the <=8000-rune body bound is ~32MiB of legit bodies;
// 64MiB aggregate aligns the audit/journal caps. Over either
// cap is refused, never truncated or skipped.
const (
	maxProposals           = 4096
	maxProposalsTotalBytes = 64 << 20
)

func (s *Store) listLocked() ([]Proposal, error) {
	out, _, err := s.listLockedWithBytes()
	return out, err
}

// listLockedWithBytes is listLocked plus the aggregate byte
// total it enforced, so Add can refuse a write that would
// push the store over the byte cap (statecap35fix r294).
func (s *Store) listLockedWithBytes() ([]Proposal, int64, error) {
	// reviewsave1283: refuse dirs swapped for symlinks after
	// open before reading proposals out of the resolved target.
	if err := checkReviewDir(s.dir, true); err != nil {
		return nil, 0, err
	}
	if err := checkReviewDir(s.proposalsDir, true); err != nil {
		return nil, 0, err
	}
	entries, err := os.ReadDir(s.proposalsDir)
	if err != nil {
		return nil, 0, fmt.Errorf("review: read proposals dir: %w", err)
	}
	var out []Proposal
	var totalBytes int64
	for _, entry := range entries {
		// Skip writeLocked's temp files: a reader racing a writer
		// must not try to parse (or fail on the rename of) a
		// half-written ".tmp-*.json" (M-I3 fix 2).
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") ||
			strings.HasPrefix(entry.Name(), ".tmp-") {
			continue
		}
		if len(out) >= maxProposals {
			return nil, 0, fmt.Errorf("review: more than %d proposals, over the cap; refusing to load", maxProposals)
		}
		data, err := readReviewFileBounded(filepath.Join(s.proposalsDir, entry.Name()), maxProposalBytes)
		if err != nil {
			return nil, 0, fmt.Errorf("review: read proposal %q: %w", entry.Name(), err)
		}
		totalBytes += int64(len(data))
		if totalBytes > maxProposalsTotalBytes {
			return nil, 0, fmt.Errorf("review: proposals over the %d byte total cap; refusing to load", maxProposalsTotalBytes)
		}
		var p Proposal
		if err := json.Unmarshal(data, &p); err != nil {
			return nil, 0, fmt.Errorf("review: proposal %q is corrupt: %w", entry.Name(), err)
		}
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out, totalBytes, nil
}

// marshalProposal is the exact on-disk encoding writeLocked
// writes, shared so Add can size-check before writing.
func marshalProposal(p Proposal) ([]byte, error) {
	data, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("review: marshal proposal: %w", err)
	}
	return append(data, '\n'), nil
}

func (s *Store) writeLocked(p Proposal) error {
	data, err := marshalProposal(p)
	if err != nil {
		return err
	}
	return s.writeDataLocked(p.ID, data)
}

func (s *Store) writeDataLocked(id string, data []byte) error {
	final := filepath.Join(s.proposalsDir, id+".json")
	// reviewsave1283: check BOTH final dirs (a swapped review/
	// link makes proposals/ Lstat as a plain dir in the target),
	// then write through OpenRoot.
	if err := checkReviewDir(s.dir, true); err != nil {
		return err
	}
	if err := checkReviewDir(s.proposalsDir, true); err != nil {
		return err
	}
	root, err := os.OpenRoot(s.proposalsDir)
	if err != nil {
		return fmt.Errorf("review: open proposals dir %q: %w", s.proposalsDir, err)
	}
	defer root.Close()
	tmp, tmpName, err := createReviewTemp(root, ".tmp-")
	if err != nil {
		return fmt.Errorf("review: create temp proposal: %w", err)
	}
	defer root.Remove(tmpName) // no-op after a successful rename
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("review: chmod temp proposal: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("review: write proposal: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("review: sync proposal: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("review: close proposal: %w", err)
	}
	if err := root.Rename(tmpName, id+".json"); err != nil {
		return fmt.Errorf("review: rename proposal to %q: %w", final, err)
	}
	return syncDir(s.proposalsDir)
}

func syncDir(dir string) error {
	// statecap26: O_NONBLOCK+IsDir — plain os.Open blocks forever
	// on a FIFO at the dir path (planted or swap-raced).
	d, err := os.OpenFile(dir, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return fmt.Errorf("review: open dir for sync: %w", err)
	}
	defer d.Close()
	if info, err := d.Stat(); err != nil {
		return fmt.Errorf("review: stat dir for sync: %w", err)
	} else if !info.IsDir() {
		return fmt.Errorf("review: %q is not a directory; refusing to sync", dir)
	}
	if err := d.Sync(); err != nil {
		return fmt.Errorf("review: sync dir: %w", err)
	}
	return nil
}

// decisionLockTimeout bounds the decision-lock wait (M-I3 fix 2,
// P3): a wedged holder (hung process that has not died, so the
// kernel has not released its flock) must not hang a card tap,
// CLI decide, or proposal Add forever. Holders do bounded file
// work only (apply/reject/add/ledger update), so 30s is generous;
// on expiry the caller gets an honest error and nothing is
// decided or written. A var so tests can shrink it.
var decisionLockTimeout = 30 * time.Second

// LockDecision takes the cross-process owner-decision lock
// (flock on <dir>/decision.lock, bounded wait — see
// decisionLockTimeout), spanning the whole read-modify-write of
// every proposal-status writer (see the Store header). Exactly
// one decider wins; the loser then re-reads the decided status
// and gets the honest already-decided error. The lock file is
// never removed.
func (s *Store) LockDecision() (func(), error) {
	deadline := time.Now().Add(decisionLockTimeout)
	for {
		unlock, err := s.flock("decision.lock", false)
		if err == nil {
			return unlock, nil
		}
		if !errors.Is(err, errFlockBusy) {
			return nil, err
		}
		if !time.Now().Before(deadline) {
			return nil, fmt.Errorf("review: decision lock not acquired within %s; another process may be deciding a proposal or is wedged — nothing was decided or written, retry", decisionLockTimeout)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TryLockRun takes the cross-process review-run lock
// (non-blocking flock on <dir>/run.lock). ok=false means another
// run (rotation, nightly, or CLI) is already reviewing: the
// caller skips rather than double-spending a model call.
func (s *Store) TryLockRun() (unlock func(), ok bool, err error) {
	unlock, err = s.flock("run.lock", false)
	if err != nil {
		if errors.Is(err, errFlockBusy) {
			return nil, false, nil
		}
		return nil, false, err
	}
	return unlock, true, nil
}

var errFlockBusy = errors.New("review: lock busy")

func (s *Store) flock(name string, blocking bool) (func(), error) {
	if s == nil || s.dir == "" {
		return nil, errors.New("review: store not open")
	}
	// reviewsave1283: refuse a review dir swapped for a symlink
	// after open before the lock file is created in its target.
	if err := checkReviewDir(s.dir, true); err != nil {
		return nil, err
	}
	path := filepath.Join(s.dir, name)
	// statecap23 r272: O_NOFOLLOW + regular-only — a symlinked
	// lock flocked the target inode, a FIFO plant split lock
	// identity. Refuse into the open-error leg (never busy).
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, fmt.Errorf("review: open lock %s: %w", path, err)
	}
	if info, serr := f.Stat(); serr != nil || !info.Mode().IsRegular() {
		_ = f.Close()
		return nil, fmt.Errorf("review: lock %s is not a regular file; refusing", path)
	}
	how := syscall.LOCK_EX
	if !blocking {
		how |= syscall.LOCK_NB
	}
	if err := syscall.Flock(int(f.Fd()), how); err != nil {
		_ = f.Close()
		if !blocking && errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, errFlockBusy
		}
		return nil, fmt.Errorf("review: lock %s: %w", path, err)
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	}, nil
}

// chmodDirNoFollow chmods a plain directory via a NOFOLLOW
// non-blocking fd (statecap29 r278): a symlinked/non-dir plant at
// the final component is refused, never followed, and the inode
// checked is the inode chmodded. Symlinked ancestors still work.
func chmodDirNoFollow(dir string, perm os.FileMode) error {
	d, err := os.OpenFile(dir, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer d.Close()
	if info, err := d.Stat(); err != nil {
		return err
	} else if !info.IsDir() {
		return fmt.Errorf("%q is not a directory; refusing to chmod", dir)
	}
	return d.Chmod(perm)
}
