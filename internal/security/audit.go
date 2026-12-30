//go:build !windows

// Package security — append-only, hash-chained audit log.
//
// Every entry is one JSON line in the log file. Each entry's Hash
// chains it to the previous one via PrevHash, so any modification of
// any line — or any reordering, deletion or insertion — breaks the
// chain and is caught by Verify.
//
// Versioning (see Entry.Version):
//
//   - v0 (legacy): the chain hash is unkeyed SHA-256 over the entry
//     fields (computeHash, length-prefixed; before that computeHashV1,
//     plain concatenation). A v0 chain verifies as legacy, but anyone
//     with write access to the log can recompute it after tampering,
//     and clean truncation of the tail is undetectable without a
//     checkpoint. v0 is accepted on read, never produced on write.
//   - v2 (current): the chain hash is HMAC-SHA256 keyed by a 32-byte
//     key stored in a SEPARATE directory from the log
//     (<log-dir>-keys/audit.key, 0600 in its own 0700 directory;
//     in production the log lives in ~/.orion, so the key is
//     ~/.orion-keys/audit.key — see audit_key.go). Recomputing the
//     chain after tampering requires the key, and verification with a
//     different key fails. New entries are always v2.
//
// Truncation detection: after every successful Append the log also
// updates a signed head checkpoint (<log>.head) recording the tip
// sequence number and hash, authenticated with the same key. Verify
// rejects a log whose last entry is behind the head (cleanly
// truncated tail) or whose entry at the head's sequence no longer
// matches the head.
//
// Downgrade defence (M-G5 fix round 1): legacy v0 entries are a
// PREFIX only. The unkeyed hash is recomputable by anyone with
// log-write access, so a v0 entry after the first v2 entry — or
// past the signed head's seq, where a real append is always v2 —
// is a forged append / tail downgrade and is rejected. And once a
// key exists, a non-empty log with NO head file is tamper-shaped
// (a keyed install always writes a head for a non-empty log; the
// head was deleted, e.g. to hide a full downgrade to forged v0
// entries): verification and daemon open fail rather than degrade
// to chain-only. The only headless shapes that verify are an empty
// log and a pure-legacy log with no key at all (never opened by a
// v2 build — opening it creates the key and writes a head at the
// verified tip). The head must still be protected like the log
// itself (0600, in the 0700 log directory): an attacker who can
// delete the head AND the key AND rewrite the log as pure legacy
// is indistinguishable from a never-migrated legacy log.
package security

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// auditVersionLegacy (0) is an entry whose Hash is unkeyed SHA-256
// (computeHash or the older computeHashV1). The field is absent from
// the JSON of entries written before versioning, so 0 is the legacy
// default. auditVersionHMAC (2) is an entry whose Hash is
// HMAC-SHA256 under the audit key. There is no version 1: the
// length-prefixed unkeyed hash was the second hash format, and
// version 2 marks the keyed one.
const (
	auditVersionLegacy = 0
	auditVersionHMAC   = 2
)

// maxAuditAppendLineBytes caps one encoded audit-log JSON line on
// the write side (statecap13 r261, Vega statecap4 verdict
// residual). It must stay equal to the reader-side per-line cap
// (statecap4 maxAuditLineBytes, 1 MiB): Append must never write a
// line its own readers refuse, or one oversized caller bricks the
// log until manual surgery. Legit entries are ~<1 KiB (every
// current caller truncates/sanitises), so the cap refuses only
// entries that could never be read back. Distinct name so the
// statecap4 reader cap and this writer cap can land in either
// promotion order without colliding.
const maxAuditAppendLineBytes = 1 << 20

// maxAuditLogBytes caps the whole audit log at load (statecap20
// r268): statecap15 bounded the key/head but the log itself still
// loaded whole via os.ReadFile at recoverTornTail, readLogEntries
// and ReadVerifiedAuditEntries — a FIFO at audit.jsonl hung daemon
// startup / `orion audit verify`, and a planted huge log loaded
// unbounded (and torn-tail recovery could truncate it). 64 MiB
// matches the tool-journal / review-transcript precedent; there
// is no rotation, so the trade-off is named: a legit log past the
// cap is refused whole, fail-closed, never truncated — rotation
// is a separate owner-visible decision.
const maxAuditLogBytes = 64 << 20

// Entry is one audit-log record. Hash chains this entry to the previous
// one via PrevHash; the first (genesis) entry has an empty PrevHash.
// Version selects the hash scheme: 0 (absent) is the legacy unkeyed
// SHA-256 chain, 2 is the HMAC-SHA256 chain. Any other value is
// rejected by Verify.
type Entry struct {
	Seq       int       `json:"seq"`
	Timestamp time.Time `json:"timestamp"`
	Actor     string    `json:"actor"`
	Action    string    `json:"action"`
	Detail    string    `json:"detail"`
	PrevHash  string    `json:"prev_hash"`
	Hash      string    `json:"hash"`
	Version   int       `json:"version,omitempty"`
}

// computeHash returns hex(sha256(...)) over the entry fields. Every
// field is length-prefixed, so field boundaries are unambiguous: moving
// characters between fields changes the hash. It is the single
// definition of the chain hash; Append and Verify both use it.
func computeHash(prevHash string, seq int, ts time.Time, actor, action, detail string) string {
	h := sha256.New()
	writeField := func(s string) {
		fmt.Fprintf(h, "%d:%s;", len(s), s)
	}
	writeField(prevHash)
	writeField(strconv.Itoa(seq))
	writeField(ts.Format(time.RFC3339Nano))
	writeField(actor)
	writeField(action)
	writeField(detail)
	return hex.EncodeToString(h.Sum(nil))
}

// computeHashV1 is the pre-hardening hash (plain concatenation, no
// length prefixes). It is kept only so logs written before the fix
// still verify; new entries always use computeHash. A v1 hash is
// accepted on read, never produced on write.
func computeHashV1(prevHash string, seq int, ts time.Time, actor, action, detail string) string {
	h := sha256.New()
	fmt.Fprintf(h, "%s%d%s%s%s%s",
		prevHash,
		seq,
		ts.Format(time.RFC3339Nano),
		actor,
		action,
		detail,
	)
	return hex.EncodeToString(h.Sum(nil))
}

// computeHashHMAC returns hex(HMAC-SHA256(key, ...)) over the entry
// fields, length-prefixed exactly like computeHash. The domain label
// "orion-audit-v2" and the version are part of the MAC input, so a v2
// hash can never validate as a legacy entry and flipping Version on a
// stored entry breaks its hash. It is the only hash produced on
// write; computeHash and computeHashV1 survive solely as legacy
// verifiers. The key is never logged or printed.
func computeHashHMAC(key []byte, prevHash string, seq int, ts time.Time, actor, action, detail string) string {
	mac := hmac.New(sha256.New, key)
	writeField := func(s string) {
		fmt.Fprintf(mac, "%d:%s;", len(s), s)
	}
	writeField("orion-audit-v2")
	writeField(strconv.Itoa(auditVersionHMAC))
	writeField(prevHash)
	writeField(strconv.Itoa(seq))
	writeField(ts.Format(time.RFC3339Nano))
	writeField(actor)
	writeField(action)
	writeField(detail)
	return hex.EncodeToString(mac.Sum(nil))
}

// AuditLog is an append-only JSON-lines audit log with a hash chain.
// New entries are chained with HMAC-SHA256 under a persistent key
// (see audit_key.go) and a signed head checkpoint records the chain
// tip after every append, so Verify also detects clean truncation of
// the tail. It is safe for concurrent use in one process: Append
// takes the write lock, while Verify and Entries take the read lock,
// so reads never block appends (and vice versa only for the duration
// of an in-flight read). It is also safe across processes (P2-O8):
// every Append and every open takes an exclusive flock on
// <log>.lock, and Verify/Entries take a shared flock, so an oriond
// daemon and a CLI App appending to the same log can never
// interleave sequence numbers or race the head checkpoint — flock
// is released automatically if a process dies, so a crash can never
// leave a stale lock behind. Append re-reads the on-disk tip under
// the lock (another process may have appended since this handle
// last read) and recovers a torn tail first, so the sequence number
// it assigns is always the true tip + 1.
type AuditLog struct {
	mu       sync.RWMutex
	path     string
	headPath string
	lockPath string
	key      []byte
	lastSeq  int
	lastHash string
}

// acquireAuditLock takes an exclusive flock on the lock file (creating
// it 0600), returning a release function. acquireAuditLockShared takes
// a shared flock for readers. Both block until the lock is available;
// the critical sections they guard (one append, one verify) are short.
// The lock file itself is never removed: its contents are irrelevant,
// only the flock on it matters.
func acquireAuditLock(lockPath string) (func(), error) {
	// statecap23 r272: O_NOFOLLOW + regular-only — a symlinked
	// lock flocked the target inode, a FIFO plant split audit
	// exclusion identity. Refuse into the open-error leg.
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, fmt.Errorf("security: open audit lock %s: %w", lockPath, err)
	}
	if info, serr := f.Stat(); serr != nil || !info.Mode().IsRegular() {
		_ = f.Close()
		return nil, fmt.Errorf("security: audit lock %s is not a regular file; refusing", lockPath)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("security: lock audit log %s: %w", lockPath, err)
	}
	return func() { _ = f.Close() }, nil
}

func acquireAuditLockShared(lockPath string) (func(), error) {
	// statecap23 r272: O_NOFOLLOW + regular-only (see above).
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, fmt.Errorf("security: open audit lock %s: %w", lockPath, err)
	}
	if info, serr := f.Stat(); serr != nil || !info.Mode().IsRegular() {
		_ = f.Close()
		return nil, fmt.Errorf("security: audit lock %s is not a regular file; refusing", lockPath)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_SH); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("security: lock audit log %s: %w", lockPath, err)
	}
	return func() { _ = f.Close() }, nil
}

// checkAuditLogDir refuses a symlinked/non-directory log
// dir (auditsave1290): MkdirAll is a no-op on a planted
// symlink-to-dir and the path-based saver legs (create,
// append, lock, head temp+rename) then landed audit state
// in the victim dir, which open also chmodded 0700. An
// absent dir is not an error unless mustExist. A symlinked
// ancestor above the final log dir still works. Behaviour
// change: a legitimately symlinked final log/data dir now
// refuses (reverses the statecap28 pin; consistent with
// filesave1280's final-data-dir refusal) — point dataDir
// at the real dir.
func checkAuditLogDir(dir string, mustExist bool) error {
	// Clean strips a trailing slash that would make Lstat
	// follow the final symlink instead of reporting it.
	info, err := os.Lstat(filepath.Clean(dir))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) && !mustExist {
			return nil
		}
		return fmt.Errorf("security: stat audit log dir %s: %w", dir, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("security: audit log dir %s is not a directory (symlink refused)", dir)
	}
	return nil
}

// openAuditLogDir opens the log dir fd-bound NOFOLLOW
// (auditsave1290): the inode checked is the inode used, so
// a post-check swap for a symlink cannot redirect saver
// I/O outside the intended dir (os.OpenRoot would follow a
// swapped final symlink; a NOFOLLOW dir fd does not).
func openAuditLogDir(dir string) (*os.File, error) {
	d, err := os.OpenFile(filepath.Clean(dir), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	if info, err := d.Stat(); err != nil {
		_ = d.Close()
		return nil, err
	} else if !info.IsDir() {
		_ = d.Close()
		return nil, fmt.Errorf("security: audit log dir %s is not a directory (symlink refused)", dir)
	}
	return d, nil
}

// NewAuditLog opens (or creates) the audit log at path. The parent
// directory is created with mode 0700 if missing and the log file with
// mode 0600. Modes are enforced on every open, not only on creation:
// a pre-existing world-readable audit.jsonl is tightened to 0600 (and
// its parent directory to 0700). The HMAC key is loaded or created in
// its own directory (<log-dir>-keys/audit.key, 0600; see
// loadOrCreateAuditKey). An existing log is fully loaded and its hash
// chain verified; a corrupt chain, a malformed line, a wrong key, a
// tampered head, or a log truncated behind its signed head is an error
// and the log is not opened. A torn tail — a partially written last
// line left by a crash mid-Append, with no trailing newline — is
// truncated on open so the log recovers instead of refusing to open;
// see recoverTornTail. On a successful open the signed head is
// advanced to the verified tip, so a legacy log (or a log whose last
// append crashed between the log fsync and the head update) gains a
// truncation checkpoint. The open holds an exclusive flock for the
// verify + head-advance, so two processes opening the same log
// concurrently cannot race the checkpoint (P2-O8).
func NewAuditLog(path string) (*AuditLog, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("security: audit log path is empty")
	}
	dir := filepath.Dir(path)
	// auditsave1290: refuse a planted symlinked/non-dir log
	// dir BEFORE MkdirAll (which silently accepts a symlink
	// to a directory), then re-check after creation. Absent
	// dir is created as before; symlinked ancestors work.
	if err := checkAuditLogDir(dir, false); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("security: create audit log dir %s: %w", dir, err)
	}
	if err := checkAuditLogDir(dir, true); err != nil {
		return nil, err
	}
	// Enforce the directory mode on open, not only when created.
	// statecap28 r277: fd-bound — path Chmod re-resolves the
	// name. auditsave1290: NOFOLLOW fd, so a dir swapped for
	// a symlink after the check is refused, not chmodded
	// through (reverses statecap28's follow-by-design pin).
	if d, err := openAuditLogDir(dir); err != nil {
		return nil, fmt.Errorf("security: open audit log dir %s: %w", dir, err)
	} else if err := d.Chmod(0o700); err != nil {
		_ = d.Close()
		return nil, fmt.Errorf("security: chmod audit log dir %s: %w", dir, err)
	} else if err := d.Close(); err != nil {
		return nil, fmt.Errorf("security: close audit log dir %s: %w", dir, err)
	}
	// Whether a key already existed decides the head requirement
	// below (M-G5 fix round 1): a pre-existing key means this log
	// was already under v2 management, so a non-empty log with no
	// head is tamper-shaped (head deleted — e.g. a full downgrade
	// to forged legacy entries) and open must refuse rather than
	// write a fresh head over the forged tip. A key created by
	// THIS open is the legacy-migration path: no head can exist
	// yet, and one is written at the verified tip below.
	_, keyStatErr := os.Stat(auditKeyPath(dir))
	_, legacyKeyStatErr := os.Stat(auditKeyLegacyPath(dir))
	keyPreexisted := keyStatErr == nil || legacyKeyStatErr == nil
	// Load (or generate) the HMAC key before touching the log: a v2
	// chain cannot be verified without it, and a fresh key must never
	// be generated after the log is read.
	key, err := loadOrCreateAuditKey(dir)
	if err != nil {
		return nil, err
	}
	// Ensure the file exists with private permissions.
	// O_NONBLOCK: a FIFO planted at the log path must error
	// (ENXIO, no reader) instead of hanging startup on the
	// write-only open (statecap20 r268); regular files unaffected.
	// statecap25 r274: O_NOFOLLOW + regular-only, matching Append
	// and the locks — a symlink plant was followed here, then the
	// path chmod below and recoverTornTail's truncate damaged the
	// target before verify could refuse. Mode is enforced via the
	// fd, never the path (swap-proof): a pre-existing
	// world-readable log is still tightened on open.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, fmt.Errorf("security: create audit log %s: %w", path, err)
	}
	if info, serr := f.Stat(); serr != nil || !info.Mode().IsRegular() {
		_ = f.Close()
		if serr != nil {
			return nil, fmt.Errorf("security: create audit log %s: %w", path, serr)
		}
		return nil, fmt.Errorf("security: create audit log %s: not a regular file; refusing", path)
	}
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("security: chmod audit log %s: %w", path, err)
	}
	if err := f.Close(); err != nil {
		return nil, fmt.Errorf("security: close audit log %s: %w", path, err)
	}
	al := &AuditLog{path: path, headPath: path + ".head", lockPath: path + ".lock", key: key}
	// Exclusive flock for the recover + verify + head-advance: a
	// second process opening (or appending to) the same log must
	// wait, so the head checkpoint cannot be raced.
	unlock, err := acquireAuditLock(al.lockPath)
	if err != nil {
		return nil, err
	}
	defer unlock()
	// Recover a torn tail from a crash mid-Append before verifying.
	if err := recoverTornTail(path); err != nil {
		return nil, err
	}
	entries, err := al.readAndVerify(false, keyPreexisted)
	if err != nil {
		return nil, err
	}
	if len(entries) > 0 {
		last := entries[len(entries)-1]
		al.lastSeq = last.Seq
		al.lastHash = last.Hash
		// Advance the signed head to the verified tip: this closes
		// the window where a log entry exists but no checkpoint
		// covers it (crash between log fsync and head update, or a
		// legacy log opened for the first time by a v2 build).
		if err := writeHead(al.headPath, key, last.Seq, last.Hash); err != nil {
			return nil, err
		}
	}
	return al, nil
}

// recoverTornTail truncates a partially written last line. Append
// writes one JSON line plus "\n" in a single Write, so a crash
// mid-write leaves a trailing fragment with no newline. A fragment
// that still parses as a complete entry (only the newline was lost)
// is kept — readAndVerify will check its hash and sequence — and any
// other unterminated fragment is dropped by truncating the file to
// the end of the last complete line. A malformed line that DOES end
// with a newline is not a torn write: it is corruption or tampering
// and is left untouched for readAndVerify to reject.
func recoverTornTail(path string) error {
	data, err := readAuditStateFileBounded(path, maxAuditLogBytes)
	if err != nil {
		return fmt.Errorf("security: read audit log %s: %w", path, err)
	}
	if len(data) == 0 || data[len(data)-1] == '\n' {
		return nil
	}
	idx := bytes.LastIndexByte(data, '\n')
	var e Entry
	if json.Unmarshal(data[idx+1:], &e) == nil {
		// Complete entry, only the newline was lost.
		return nil
	}
	// Truncate via an O_NOFOLLOW fd (statecap25 r274): os.Truncate
	// follows a symlink swapped in after the bounded read and
	// would cut the target file instead of the log.
	f, err := os.OpenFile(path, os.O_WRONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return fmt.Errorf("security: truncate torn audit log tail %s: %w", path, err)
	}
	defer f.Close()
	if info, serr := f.Stat(); serr != nil || !info.Mode().IsRegular() {
		if serr != nil {
			return fmt.Errorf("security: truncate torn audit log tail %s: %w", path, serr)
		}
		return fmt.Errorf("security: truncate torn audit log tail %s: not a regular file; refusing", path)
	}
	if err := f.Truncate(int64(idx + 1)); err != nil {
		return fmt.Errorf("security: truncate torn audit log tail %s: %w", path, err)
	}
	return nil
}

// auditHead is the signed checkpoint of the chain tip: the sequence
// number and hash of the last entry known to be in the log, with an
// HMAC over both so the checkpoint itself cannot be forged without
// the audit key. It lives in <log>.head and is rewritten atomically
// after every successful Append (and advanced to the verified tip on
// open). It is what makes clean truncation of the tail detectable:
// a log whose last entry is behind the head has lost entries.
type auditHead struct {
	Version int    `json:"version"`
	Seq     int    `json:"seq"`
	Hash    string `json:"hash"`
	HMAC    string `json:"hmac"`
}

// headHMAC authenticates a head checkpoint: HMAC-SHA256 over the
// domain label, the sequence number and the tip hash, all
// length-prefixed so field boundaries are unambiguous.
func headHMAC(key []byte, seq int, hash string) string {
	mac := hmac.New(sha256.New, key)
	writeField := func(s string) {
		fmt.Fprintf(mac, "%d:%s;", len(s), s)
	}
	writeField("orion-audit-head-v1")
	writeField(strconv.Itoa(seq))
	writeField(hash)
	return hex.EncodeToString(mac.Sum(nil))
}

// writeHead atomically replaces the head file: write to a temp file in
// the same directory, fsync, chmod 0600, rename over the old head,
// fsync the directory. A crash mid-update leaves either the old or
// the new head, never a half-written one.
// chmodDirBound chmods a directory via a non-blocking fd
// (statecap28 r277), refusing non-directories.
func chmodDirBound(dir string, perm os.FileMode) error {
	d, err := os.OpenFile(dir, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer d.Close()
	if info, err := d.Stat(); err != nil {
		return err
	} else if !info.IsDir() {
		return fmt.Errorf("security: %q is not a directory; refusing to chmod", dir)
	}
	return d.Chmod(perm)
}

func writeHead(path string, key []byte, seq int, hash string) error {
	head := auditHead{Version: auditVersionHMAC, Seq: seq, Hash: hash, HMAC: headHMAC(key, seq, hash)}
	data, err := json.Marshal(head)
	if err != nil {
		return fmt.Errorf("security: marshal audit head: %w", err)
	}
	dir := filepath.Dir(path)
	// auditsave1290: pin the log dir NOFOLLOW and run the
	// temp+rename inside that fd — CreateTemp(dir)+Rename
	// by path landed the signed head in a planted/swapped
	// symlinked dir's victim. Rename replaces a symlinked
	// head target itself, never follows it.
	d, err := openAuditLogDir(dir)
	if err != nil {
		return fmt.Errorf("security: open audit log dir %s: %w", dir, err)
	}
	defer d.Close()
	var tmp *os.File
	var tmpName string
	for i := 0; i < 8; i++ {
		var suffix [8]byte
		if _, err := rand.Read(suffix[:]); err != nil {
			return fmt.Errorf("security: create temp audit head in %s: %w", dir, err)
		}
		tmpName = ".audit-head-" + hex.EncodeToString(suffix[:])
		fd, oerr := syscall.Openat(int(d.Fd()), tmpName,
			os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
		if oerr == nil {
			tmp = os.NewFile(uintptr(fd), filepath.Join(dir, tmpName))
			break
		}
		if !errors.Is(oerr, os.ErrExist) {
			return fmt.Errorf("security: create temp audit head in %s: %w", dir, oerr)
		}
	}
	if tmp == nil {
		return fmt.Errorf("security: create temp audit head in %s: %w", dir, os.ErrExist)
	}
	// Best-effort cleanup of the temp file on any failure path; after
	// a successful rename the name no longer exists and unlinkat is a
	// harmless no-op.
	defer syscall.Unlinkat(int(d.Fd()), tmpName)
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("security: write temp audit head %s: %w", tmpName, err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("security: fsync temp audit head %s: %w", tmpName, err)
	}
	// statecap28 r277: chmod via the held fd, never the path —
	// a symlink swapped onto tmpName after Close redirected
	// the path chmod onto its target.
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("security: chmod temp audit head %s: %w", tmpName, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("security: close temp audit head %s: %w", tmpName, err)
	}
	if err := syscall.Renameat(int(d.Fd()), tmpName, int(d.Fd()), filepath.Base(path)); err != nil {
		return fmt.Errorf("security: rename audit head %s: %w", path, err)
	}
	if err := d.Sync(); err != nil {
		return fmt.Errorf("security: fsync audit head dir %s: %w", dir, err)
	}
	return nil
}

// readHead reads and authenticates the head file. It reports ok=false
// when no head file exists (a legacy log, or a log with no entries
// yet): truncation detection needs a head, so such logs verify the
// chain only. A present-but-corrupt head is an error, never ignored:
// silently dropping the checkpoint would hide exactly the truncation
// it exists to detect.
func readHead(path string, key []byte) (head auditHead, ok bool, err error) {
	data, err := readAuditStateFileBounded(path, maxAuditHeadBytes)
	if err != nil {
		if os.IsNotExist(err) {
			return auditHead{}, false, nil
		}
		return auditHead{}, false, fmt.Errorf("security: read audit head %s: %w", path, err)
	}
	if err := json.Unmarshal(data, &head); err != nil {
		return auditHead{}, false, fmt.Errorf("security: audit head %s is malformed: %w", path, err)
	}
	if head.Version != auditVersionHMAC {
		return auditHead{}, false, fmt.Errorf("security: audit head %s has unknown version %d", path, head.Version)
	}
	if head.Seq < 1 || head.Hash == "" {
		return auditHead{}, false, fmt.Errorf("security: audit head %s is incomplete (seq=%d)", path, head.Seq)
	}
	want, err := hex.DecodeString(head.HMAC)
	if err != nil {
		return auditHead{}, false, fmt.Errorf("security: audit head %s has a malformed hmac", path)
	}
	got, err := hex.DecodeString(headHMAC(key, head.Seq, head.Hash))
	if err != nil {
		return auditHead{}, false, fmt.Errorf("security: audit head %s: %v", path, err)
	}
	if !hmac.Equal(got, want) {
		return auditHead{}, false, fmt.Errorf("security: audit head %s failed authentication (head tampered or wrong key)", path)
	}
	return head, true, nil
}

// readAndVerify reads every entry from the log file and verifies the
// hash chain: each entry's PrevHash must equal the previous entry's
// Hash (empty for the genesis entry), sequence numbers must increase
// by exactly one from 1, and each Hash must recompute from the
// entry's own fields under the scheme its Version selects (see
// verifyEntry). It returns the entries in file order. Finally, when
// a signed head checkpoint exists, the log must contain at least the
// head's entry and that entry's hash must match the head — otherwise
// the tail was cleanly truncated or the entry at the head's sequence
// was rewritten.
//
// When tolerateTornTail is true (Verify/Entries, which can run
// concurrently with an Append), an unterminated last line that fails
// to parse or verify is treated as an in-flight partial write and
// ignored instead of failing the whole read; the log is reported as
// ending at the last complete entry. A malformed line that ends with
// a newline is never tolerated: that is corruption or tampering.
// NewAuditLog passes false — it truncates a torn tail first and then
// verifies strictly.
//
// Torn-tail boundary: tolerance applies only to an unterminated
// fragment (a crash mid-write, no trailing newline). A complete line
// that was cleanly removed — the file still ends with a newline, or
// the whole last line is gone — is NOT a torn tail: with a head
// checkpoint it is detected as truncation (see above); without a
// head (legacy log never opened by a v2 build) it is undetectable,
// which is exactly the weakness the v2 head exists to close.
// readLogEntries reads the log file and verifies the hash chain
// (sequence numbers, PrevHash linkage, per-entry hash), returning
// the entries. It does not consult the head checkpoint.
func (a *AuditLog) readLogEntries(tolerateTornTail bool) ([]Entry, error) {
	path := a.path
	data, err := readAuditStateFileBounded(path, maxAuditLogBytes)
	if err != nil {
		return nil, fmt.Errorf("security: open audit log %s: %w", path, err)
	}

	// The signed head's seq bounds where legacy entries may sit
	// (M-G5 fix round 1): past the head, a real append is always
	// v2, so a v0 entry there is a forged append / tail downgrade
	// behind a lagging checkpoint. A missing/corrupt head yields
	// headSeq 0 here — readAndVerify owns reporting that; this
	// reader only needs the bound when an authentic head exists.
	headSeq := 0
	if head, ok, herr := readHead(a.headPath, a.key); herr == nil && ok {
		headSeq = head.Seq
	}

	var entries []Entry
	prevHash := ""
	expectedSeq := 1
	seenHMAC := false
	unterminated := len(data) > 0 && data[len(data)-1] != '\n'
	lines := bytes.Split(data, []byte("\n"))
	for i, raw := range lines {
		line := strings.TrimSpace(string(raw))
		if line == "" {
			continue
		}
		lineNo := i + 1
		isLast := i == len(lines)-1
		var e Entry
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			if tolerateTornTail && unterminated && isLast {
				break
			}
			return nil, fmt.Errorf("security: audit log %s line %d: malformed entry: %w", path, lineNo, err)
		}
		if e.Seq != expectedSeq {
			if tolerateTornTail && unterminated && isLast {
				break
			}
			return nil, fmt.Errorf("security: audit log %s line %d: expected seq %d, got %d", path, lineNo, expectedSeq, e.Seq)
		}
		if e.PrevHash != prevHash {
			if tolerateTornTail && unterminated && isLast {
				break
			}
			return nil, fmt.Errorf("security: audit log %s line %d: prev_hash mismatch (chain broken)", path, lineNo)
		}
		// Downgrade defence: legacy entries are a prefix only.
		// The unkeyed v0 hash is recomputable by anyone with
		// log-write access, so a v0 entry after the first v2
		// entry, or past the signed head's seq, can only be a
		// forged append / substituted tail — never a real
		// append, which is always v2.
		if e.Version == auditVersionLegacy && (seenHMAC || (headSeq > 0 && e.Seq > headSeq)) {
			if tolerateTornTail && unterminated && isLast {
				break
			}
			return nil, fmt.Errorf("security: audit log %s line %d: legacy (v0) entry at seq %d after HMAC entries/head checkpoint (downgrade or forged append)", path, lineNo, e.Seq)
		}
		if err := a.verifyEntry(e); err != nil {
			if tolerateTornTail && unterminated && isLast {
				break
			}
			return nil, fmt.Errorf("security: audit log %s line %d: %w", path, lineNo, err)
		}
		if e.Version == auditVersionHMAC {
			seenHMAC = true
		}
		entries = append(entries, e)
		prevHash = e.Hash
		expectedSeq++
	}
	return entries, nil
}

// readAndVerify re-reads the log file from disk and verifies the
// whole chain, then checks the log against the signed head
// checkpoint: a log truncated behind the head, or an entry
// rewritten at the head's sequence, fails. When requireHead is set
// (Verify/Entries always; NewAuditLog when the key pre-existed), a
// non-empty log with no head file also fails (M-G5 fix round 1):
// a keyed install always writes a head for a non-empty log, so a
// missing head is tamper-shaped — deleted to hide truncation or a
// full downgrade to forged legacy entries — and must not degrade
// to chain-only verification.
func (a *AuditLog) readAndVerify(tolerateTornTail, requireHead bool) ([]Entry, error) {
	entries, err := a.readLogEntries(tolerateTornTail)
	if err != nil {
		return nil, err
	}
	// Head checkpoint: the log must reach at least the head's entry,
	// and that entry must still hash as the head records. A shorter
	// log lost its tail; a mismatching entry was rewritten.
	head, ok, err := readHead(a.headPath, a.key)
	if err != nil {
		return nil, fmt.Errorf("security: audit log %s: %w", a.path, err)
	}
	if !ok && requireHead && len(entries) > 0 {
		return nil, fmt.Errorf("security: audit log %s: signed head checkpoint missing for a non-empty log under an existing audit key (head deleted or log replaced; refusing chain-only verification)", a.path)
	}
	if ok {
		if head.Seq > len(entries) {
			return nil, fmt.Errorf("security: audit log %s: truncated: signed head records seq %d but the log ends at seq %d", a.path, head.Seq, len(entries))
		}
		if entries[head.Seq-1].Hash != head.Hash {
			return nil, fmt.Errorf("security: audit log %s: head checkpoint mismatch at seq %d (entry rewritten or log replaced)", a.path, head.Seq)
		}
	}
	return entries, nil
}

// verifyEntry checks one entry's hash under the scheme its Version
// selects, covering every field: any change to seq, timestamp,
// actor, action, detail or prev_hash changes the recomputed hash.
//   - Version 0 (legacy): the unkeyed length-prefixed hash, or the
//     older plain-concatenation hash. Accepted on read, never
//     produced on write; it cannot detect recomputation by an
//     attacker who rewrites the chain, which is why v2 exists.
//   - Version 2: HMAC-SHA256 under the audit key. Recomputation
//     without the key fails, and verification with the wrong key
//     fails (constant-time comparison).
//   - Any other version is rejected outright.
func (a *AuditLog) verifyEntry(e Entry) error {
	switch e.Version {
	case auditVersionLegacy:
		want := computeHash(e.PrevHash, e.Seq, e.Timestamp, e.Actor, e.Action, e.Detail)
		if e.Hash != want && e.Hash != computeHashV1(e.PrevHash, e.Seq, e.Timestamp, e.Actor, e.Action, e.Detail) {
			return errors.New("hash mismatch (entry tampered)")
		}
		return nil
	case auditVersionHMAC:
		if a.key == nil {
			return errors.New("v2 entry but no HMAC key loaded")
		}
		want, err := hex.DecodeString(computeHashHMAC(a.key, e.PrevHash, e.Seq, e.Timestamp, e.Actor, e.Action, e.Detail))
		if err != nil {
			return fmt.Errorf("recomputed v2 hash is malformed: %w", err)
		}
		got, err := hex.DecodeString(e.Hash)
		if err != nil {
			return errors.New("hash mismatch (entry hash is malformed hex)")
		}
		if !hmac.Equal(got, want) {
			return errors.New("hash mismatch (entry tampered or wrong key)")
		}
		return nil
	default:
		return fmt.Errorf("unknown audit entry version %d", e.Version)
	}
}

// Append adds one v2 (HMAC-signed) entry to the log, fsyncing the
// write so it survives a crash, then atomically advances the signed
// head checkpoint to the new tip so truncation of this entry is
// detectable. It is mutex-protected in-process and flock-protected
// across processes (P2-O8): under the exclusive lock it recovers a
// torn tail and re-reads the on-disk tip, so a second process that
// appended since this handle last read cannot make it reuse a
// sequence number. If the head update fails, Append returns an
// error even though the entry itself is already durable in the log
// — the next open re-advances the head from the verified tip, but
// until then the checkpoint is stale and truncation of the new
// entry would not be detected, so the failure must not be silent.
func (a *AuditLog) Append(actor, action, detail string) (Entry, error) {
	// Writer-side line cap (statecap13): refuse-not-repair, before
	// touching the lock or the file. JSON encoding never shrinks a
	// field (escapes only expand it), so a raw field sum over the
	// cap can never encode under it; the exact encoded-length
	// check after Marshal below catches escape expansion.
	if len(actor)+len(action)+len(detail) > maxAuditAppendLineBytes {
		return Entry{}, fmt.Errorf("security: audit entry fields total %d bytes, over the %d byte line cap; refusing to append", len(actor)+len(action)+len(detail), maxAuditAppendLineBytes)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	// auditsave1290: refuse a log dir swapped for a symlink
	// after open before the lock/append/head legs follow it
	// into the victim. Refusal consumes no sequence number.
	if err := checkAuditLogDir(filepath.Dir(a.path), true); err != nil {
		return Entry{}, err
	}
	unlock, err := acquireAuditLock(a.lockPath)
	if err != nil {
		return Entry{}, err
	}
	defer unlock()
	// Recover a torn tail left by a crashed concurrent append,
	// then re-read the true on-disk tip: another process may have
	// appended since this handle last read, and the sequence
	// number below must be tip+1, not this handle's stale tip+1.
	// The re-read verifies the chain (readLogEntries) and then
	// the guards below consult the signed head: an AUTHENTIC head
	// that contradicts the log refuses the append (fix round 2),
	// while an absent or corrupt head does not stop the entry
	// itself from landing — the head update below recreates /
	// overwrites it, and Verify still catches a log truncated
	// behind an authentic head afterwards.
	if err := recoverTornTail(a.path); err != nil {
		return Entry{}, err
	}
	if entries, err := a.readLogEntries(false); err != nil {
		return Entry{}, err
	} else {
		// Downgrade/truncation guard (M-G5 fix round 1): never
		// append over — and thereby head-cover — a log that was
		// truncated or rewritten under this running process.
		// The on-disk chain must still contain the tip this
		// handle last verified/wrote, byte-identical by hash.
		// (Another process appending is fine: the disk tip is
		// then ahead, with our tip as its prefix.) A handle
		// opened on an empty log that now finds headless
		// entries likewise refuses: real first appends write a
		// head, so headless entries appeared out of band.
		if a.lastSeq > 0 && (len(entries) < a.lastSeq || entries[a.lastSeq-1].Hash != a.lastHash) {
			return Entry{}, fmt.Errorf("security: audit log %s: log truncated or rewritten under the running process (verified tip seq %d no longer present); refusing to append", a.path, a.lastSeq)
		}
		if a.lastSeq == 0 && len(entries) > 0 {
			if _, statErr := os.Stat(a.headPath); os.IsNotExist(statErr) {
				return Entry{}, fmt.Errorf("security: audit log %s: entries appeared without a signed head checkpoint (head deleted or log replaced); refusing to append", a.path)
			}
		}
		// Signed-head guard (M-G5 fix round 2): the tip guard
		// above only proves THIS handle's tip survives. If a
		// second writer appended past it (head ahead of our tip)
		// and the log was then truncated back to our tip — or
		// replaced by a divergent chain — our tip is still
		// present, and appending would regress the head to the
		// new tip and launder the truncation/divergence into a
		// log that verifies OK. An authentic head that
		// contradicts the on-disk log (ahead of it, or recording
		// a different hash at its seq) is proof entries are
		// missing or rewritten: refuse, leaving the head and
		// the evidence untouched.
		//
		// Residuals, accepted: an ABSENT head does not refuse —
		// head-deleted + truncate-to-our-tip is indistinguishable
		// from the head-write-failure self-heal (entry durable,
		// head update failed, next append recreates the head;
		// pinned by TestAuditAppendHeadFailureResyncsTip), and
		// refusing would brick that recovery. A CORRUPT head
		// (unparseable / failed authentication) likewise does
		// not refuse: it cannot be trusted as evidence, a broken
		// head must not stop entries landing, and the head
		// update below overwrites it — so corrupting the head
		// plus truncating still launders. Both need write access
		// to the head file itself, which must be protected like
		// the log (0600 in the 0700 log directory).
		if head, ok, herr := readHead(a.headPath, a.key); herr == nil && ok {
			if head.Seq > len(entries) {
				return Entry{}, fmt.Errorf("security: audit log %s: truncated: signed head records seq %d but the log ends at seq %d; refusing to append over the missing entries", a.path, head.Seq, len(entries))
			}
			if entries[head.Seq-1].Hash != head.Hash {
				return Entry{}, fmt.Errorf("security: audit log %s: head checkpoint mismatch at seq %d (entry rewritten or log replaced); refusing to append", a.path, head.Seq)
			}
		}
		if len(entries) > 0 {
			a.lastSeq = entries[len(entries)-1].Seq
			a.lastHash = entries[len(entries)-1].Hash
		}
	}

	e := Entry{
		Seq:       a.lastSeq + 1,
		Timestamp: time.Now().UTC(),
		Actor:     actor,
		Action:    action,
		Detail:    detail,
		PrevHash:  a.lastHash,
		Version:   auditVersionHMAC,
	}
	e.Hash = computeHashHMAC(a.key, e.PrevHash, e.Seq, e.Timestamp, e.Actor, e.Action, e.Detail)

	line, err := json.Marshal(e)
	if err != nil {
		return Entry{}, fmt.Errorf("security: marshal audit entry: %w", err)
	}
	// Exact encoded-line cap (statecap13): escape expansion can
	// push a raw-under-cap entry over the reader cap. Refuse
	// before opening the log for append — log and head stay
	// byte-identical and the sequence number is not consumed.
	if len(line) > maxAuditAppendLineBytes {
		return Entry{}, fmt.Errorf("security: audit entry encodes to %d bytes, over the %d byte line cap; refusing to append", len(line), maxAuditAppendLineBytes)
	}
	// statecap21 r270: append open matches the r268 create open —
	// O_NONBLOCK so a FIFO swapped in after the re-read errors
	// instead of blocking under a.mu; O_NOFOLLOW + regular-only
	// refuse so the entry cannot land through a symlink/pipe.
	// Refusal consumes no sequence number (lastSeq untouched).
	f, err := os.OpenFile(a.path, os.O_WRONLY|os.O_APPEND|os.O_CREATE|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return Entry{}, fmt.Errorf("security: open audit log %s for append: %w", a.path, err)
	}
	if fi, serr := f.Stat(); serr != nil || !fi.Mode().IsRegular() {
		_ = f.Close()
		if serr != nil {
			return Entry{}, fmt.Errorf("security: stat audit log %s: %w", a.path, serr)
		}
		return Entry{}, fmt.Errorf("security: audit log %s is not a regular file; refusing to append", a.path)
	}
	if _, err := f.Write(append(line, '\n')); err != nil {
		_ = f.Close()
		return Entry{}, fmt.Errorf("security: write audit log %s: %w", a.path, err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return Entry{}, fmt.Errorf("security: fsync audit log %s: %w", a.path, err)
	}
	if err := f.Close(); err != nil {
		return Entry{}, fmt.Errorf("security: close audit log %s: %w", a.path, err)
	}
	if err := writeHead(a.headPath, a.key, e.Seq, e.Hash); err != nil {
		// The entry is durable in the log but the head checkpoint
		// did not advance: resync the in-memory tip from the log
		// before returning, so the next Append does not reuse this
		// entry's sequence number (which would corrupt the chain).
		// If the resync itself fails, the tip is left stale and
		// the next Append will fail loudly on verification rather
		// than silently reusing a sequence number.
		if entries, rerr := a.readLogEntries(false); rerr == nil && len(entries) > 0 {
			a.lastSeq = entries[len(entries)-1].Seq
			a.lastHash = entries[len(entries)-1].Hash
		}
		return Entry{}, err
	}
	a.lastSeq = e.Seq
	a.lastHash = e.Hash
	return e, nil
}

// Verify re-reads the log file from disk, recomputes every hash and
// checks the PrevHash linkage, then checks the log against the signed
// head checkpoint: a log truncated behind the head, or an entry
// rewritten at the head's sequence, fails. It returns nil only if
// the whole chain is intact. It takes the read lock, so it never
// blocks Append in-process; across processes it takes a shared flock
// (P2-O8), so the log and head it reads cannot change under it mid-
// read — a partially written last line from a concurrent Append is
// still tolerated (the log is verified up to the last complete
// entry) when one is in flight.
func (a *AuditLog) Verify() error {
	a.mu.RLock()
	defer a.mu.RUnlock()
	unlock, err := acquireAuditLockShared(a.lockPath)
	if err != nil {
		return err
	}
	defer unlock()
	_, err = a.readAndVerify(true, true)
	return err
}

// Entries returns all entries in the log in file order. The returned
// slice is a fresh copy; the caller may mutate it freely. It takes
// the read lock, so it never blocks Append in-process, and a shared
// flock across processes (P2-O8); a partially written last line
// from a concurrent Append is omitted, not an error. A log truncated
// behind its signed head is an error, not a shorter list.
func (a *AuditLog) Entries() ([]Entry, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	unlock, err := acquireAuditLockShared(a.lockPath)
	if err != nil {
		return nil, err
	}
	defer unlock()
	entries, err := a.readAndVerify(true, true)
	if err != nil {
		return nil, err
	}
	if entries == nil {
		entries = []Entry{}
	}
	return entries, nil
}

// Path returns the filesystem path of the log file.
func (a *AuditLog) Path() string { return a.path }
