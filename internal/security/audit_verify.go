//go:build !windows

package security

// Read-only audit verification (M-G5 trust receipts) and the
// approval-decision audit record format.
//
// VerifyAuditLogReadOnly is the observer counterpart of
// NewAuditLog+Verify: it recomputes the hash chain and checks the
// signed head checkpoint WITHOUT writing anything — no key
// creation or migration, no mode tightening, no torn-tail
// truncation, no head advance, no lock file. `orion audit verify`
// can therefore run against the live log while the daemon appends
// to it. The price of not taking the flock: a verify racing an
// in-flight Append can see a partial last line and report it as
// such (rerun to confirm); Append's single Write makes that window
// tiny, and a partial tail that persists is exactly the truncation
// signal this command exists to surface.
//
// The report is aggregate only: counts, the first bad line/seq and
// a reason class. Entry contents (actor/action/detail — which can
// carry redacted chat text) are never included.

import (
	"bytes"
	"crypto/hmac"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// VerifyReport is the aggregate result of a read-only audit-log
// verification. FirstBadLine/FirstBadSeq locate the first problem
// (1-based; 0 when OK or when the failure is not tied to a line,
// e.g. a corrupt head checkpoint). Reason is a short class string,
// never entry contents.
type VerifyReport struct {
	OK             bool
	EntriesChecked int // entries that verified, in order, before any failure
	LegacyEntries  int // verified v0 (unkeyed) entries
	HMACEntries    int // verified v2 (HMAC) entries
	HeadPresent    bool
	HeadSeq        int  // seq recorded by the signed head (0 when absent/unreadable)
	Truncated      bool // log ends behind the signed head, or partial last line
	FirstBadLine   int
	FirstBadSeq    int
	Reason         string
}

// loadAuditKeyReadOnly loads the existing HMAC key for a log in dir
// without creating, migrating, chmodding or removing anything. It
// returns (nil, nil) when no key exists at either location: a
// legacy-only log verifies without one, and a v2 log then fails
// per-entry with a missing-key reason instead of the verifier
// silently minting a fresh key that would orphan the chain.
func loadAuditKeyReadOnly(dir string) ([]byte, error) {
	// auditkey1289: refuse a symlinked/non-dir key dir, as
	// loadOrCreateAuditKey does; a planted key outside the
	// intended dir must not authenticate the chain here.
	if err := checkAuditKeyDir(dir); err != nil {
		return nil, err
	}
	data, err := readAuditKeyBounded(dir, false)
	if err == nil {
		if len(data) != auditKeyLen {
			return nil, fmt.Errorf("security: audit key %s has length %d, want %d", auditKeyPath(dir), len(data), auditKeyLen)
		}
		legacy, lerr := readLegacyAuditKeyBounded(dir)
		if lerr == nil && !bytes.Equal(legacy, data) {
			return nil, fmt.Errorf("security: audit keys exist at both %s and %s with different values; refusing to guess which is authoritative", auditKeyPath(dir), auditKeyLegacyPath(dir))
		}
		if lerr != nil && !os.IsNotExist(lerr) {
			// Fail closed (statecap15), as in loadOrCreateAuditKey.
			return nil, fmt.Errorf("security: read audit key %s: %w", auditKeyLegacyPath(dir), lerr)
		}
		return data, nil
	}
	if !os.IsNotExist(err) {
		return nil, fmt.Errorf("security: read audit key %s: %w", auditKeyPath(dir), err)
	}
	legacy, lerr := readLegacyAuditKeyBounded(dir)
	if lerr == nil {
		if len(legacy) != auditKeyLen {
			return nil, fmt.Errorf("security: audit key %s has length %d, want %d", auditKeyLegacyPath(dir), len(legacy), auditKeyLen)
		}
		return legacy, nil
	}
	if !os.IsNotExist(lerr) {
		return nil, fmt.Errorf("security: read audit key %s: %w", auditKeyLegacyPath(dir), lerr)
	}
	return nil, nil
}

// readLegacyAuditKeyBounded reads the legacy key
// (<dir>/audit.key) through a pinned log-dir fd
// (legacykey1292): the dir is opened NOFOLLOW/non-blocking
// and must be a directory, then the key is Openat'd
// relative to that fd, bounded and regular-only as
// readAuditStateFileBounded. A planted symlinked final log
// dir is refused, and a post-check dir swap cannot
// redirect the read outside the intended dir — the inode
// checked is the inode used. Absent dir/file returns an
// IsNotExist error unchanged (missing-key semantics);
// symlinked ancestors above the final dir still work, and
// a symlinked legacy key file still follows (statecap15/29
// pin, as auditkey1289/auditverify1291 kept). Kept in this
// file so the slice touches no audit_key.go leg
// (auditkey1289 pending there); Atlas may dedupe the
// pinned readers at promote.
func readLegacyAuditKeyBounded(dir string) ([]byte, error) {
	// Clean strips a trailing slash that would make the
	// open follow a final symlink instead of refusing it.
	d, err := os.OpenFile(filepath.Clean(dir), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer d.Close()
	if info, err := d.Stat(); err != nil {
		return nil, err
	} else if !info.IsDir() {
		return nil, fmt.Errorf("security: audit log dir %s is not a directory (symlink refused)", dir)
	}
	fd, err := syscall.Openat(int(d.Fd()), auditKeyFilename, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), auditKeyLegacyPath(dir))
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("audit state file %q is not a regular file; refusing to load", auditKeyLegacyPath(dir))
	}
	if info.Size() > maxAuditKeyFileBytes {
		return nil, fmt.Errorf("audit state file %q over the %d byte cap; refusing to load", auditKeyLegacyPath(dir), maxAuditKeyFileBytes)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxAuditKeyFileBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxAuditKeyFileBytes {
		return nil, fmt.Errorf("audit state file %q over the %d byte cap; refusing to load", auditKeyLegacyPath(dir), maxAuditKeyFileBytes)
	}
	return data, nil
}

// VerifyAuditLogReadOnly verifies the audit log at path read-only
// (see the file comment). A missing/unreadable log or a corrupt key
// file is an error; a tampered, reordered, truncated or torn log is
// a failed report (OK=false), not an error, so callers can print
// the aggregate and exit non-zero.
func VerifyAuditLogReadOnly(path string) (VerifyReport, error) {
	_, rep, err := ReadVerifiedAuditEntries(path)
	return rep, err
}

// ReadVerifiedAuditEntries is VerifyAuditLogReadOnly plus the
// verified entries (for `orion audit approvals`, which lists only
// approval_decision records). Entries are returned only when the
// whole chain and head verify; on a failed report they are nil, so
// untrusted contents are never listed. Callers must not print entry
// details beyond the fields they explicitly query.
// checkAuditVerifyDir refuses a symlinked/non-directory
// final log dir on the read-only verify leg
// (auditverify1291): every verify read was path-based, so a
// planted symlinked log dir resolved the legacy key, head
// and log outside the intended dir and a forged
// log+head+key set there verified OK. An absent dir is not
// an error here — the missing-log error below is unchanged.
// A symlinked ancestor above the final log dir still works.
// Behaviour change: a legitimately symlinked final log dir
// now refuses on verify, as on the saver legs
// (auditsave1290) — point the path at the real dir.
// Distinct name from auditsave1290's checkAuditLogDir so
// the two pending slices compose without a symbol clash;
// Atlas may dedupe at promote.
func checkAuditVerifyDir(dir string) error {
	// Clean strips a trailing slash that would make Lstat
	// follow the final symlink instead of reporting it.
	info, err := os.Lstat(filepath.Clean(dir))
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("security: stat audit log dir %s: %w", dir, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("security: audit log dir %s is not a directory (symlink refused)", dir)
	}
	return nil
}

// openAuditVerifyDir opens the log dir fd-bound NOFOLLOW
// (auditverify1291): the inode checked is the inode used,
// so a post-check swap for a symlink cannot redirect
// verify reads outside the intended dir.
func openAuditVerifyDir(dir string) (*os.File, error) {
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

// readAuditVerifyBounded reads name through the pinned log
// dir fd (auditverify1291): bounded, regular-only,
// non-blocking as readAuditStateFileBounded, but the dir
// leg cannot be swapped for a symlink between check and
// read. A symlinked final file still follows (statecap15
// pin). display is the path used in error messages.
func readAuditVerifyBounded(dirFd *os.File, name, display string, capBytes int64) ([]byte, error) {
	fd, err := syscall.Openat(int(dirFd.Fd()), name, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), display)
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("audit state file %q is not a regular file; refusing to load", display)
	}
	if info.Size() > capBytes {
		return nil, fmt.Errorf("audit state file %q over the %d byte cap; refusing to load", display, capBytes)
	}
	data, err := io.ReadAll(io.LimitReader(f, capBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > capBytes {
		return nil, fmt.Errorf("audit state file %q over the %d byte cap; refusing to load", display, capBytes)
	}
	return data, nil
}

// readHeadVerifyPinned is readHead through the pinned log
// dir fd (auditverify1291), same semantics and error
// strings: ok=false when no head file exists, a
// present-but-corrupt head is an error. Kept in this file
// so the slice touches no audit.go leg (auditsave1290
// pending there); Atlas may dedupe with readHead at
// promote.
func readHeadVerifyPinned(dirFd *os.File, name, display string, key []byte) (head auditHead, ok bool, err error) {
	data, err := readAuditVerifyBounded(dirFd, name, display, maxAuditHeadBytes)
	if err != nil {
		if os.IsNotExist(err) {
			return auditHead{}, false, nil
		}
		return auditHead{}, false, fmt.Errorf("security: read audit head %s: %w", display, err)
	}
	if err := json.Unmarshal(data, &head); err != nil {
		return auditHead{}, false, fmt.Errorf("security: audit head %s is malformed: %w", display, err)
	}
	if head.Version != auditVersionHMAC {
		return auditHead{}, false, fmt.Errorf("security: audit head %s has unknown version %d", display, head.Version)
	}
	if head.Seq < 1 || head.Hash == "" {
		return auditHead{}, false, fmt.Errorf("security: audit head %s is incomplete (seq=%d)", display, head.Seq)
	}
	want, err := hex.DecodeString(head.HMAC)
	if err != nil {
		return auditHead{}, false, fmt.Errorf("security: audit head %s has a malformed hmac", display)
	}
	got, err := hex.DecodeString(headHMAC(key, head.Seq, head.Hash))
	if err != nil {
		return auditHead{}, false, fmt.Errorf("security: audit head %s: %v", display, err)
	}
	if !hmac.Equal(got, want) {
		return auditHead{}, false, fmt.Errorf("security: audit head %s failed authentication (head tampered or wrong key)", display)
	}
	return head, true, nil
}

func ReadVerifiedAuditEntries(path string) ([]Entry, VerifyReport, error) {
	var rep VerifyReport
	if strings.TrimSpace(path) == "" {
		return nil, rep, fmt.Errorf("security: audit log path is empty")
	}
	dir := filepath.Dir(path)
	// auditverify1291: refuse a planted symlinked/non-dir
	// log dir BEFORE any key/head/log read, so the legacy
	// key inside a planted dir is never adopted either.
	if err := checkAuditVerifyDir(dir); err != nil {
		return nil, rep, err
	}
	key, err := loadAuditKeyReadOnly(dir)
	if err != nil {
		return nil, rep, err
	}
	// Pin the log dir fd for the head/log reads below. A
	// missing dir keeps the missing-log error semantics.
	dirFd, err := openAuditVerifyDir(dir)
	if err != nil {
		return nil, rep, fmt.Errorf("security: open audit log %s: %w", path, err)
	}
	defer dirFd.Close()
	// Stat the head up front (M-G5 fix round 1, P2-1): an early
	// chain failure must still report head presence accurately,
	// not "absent" merely because the head check was never
	// reached. When a key exists the head is also authenticated
	// up front so its seq can bound where legacy entries may sit
	// during the chain walk; a corrupt head is reported after
	// the walk, so a chain failure is still located by line.
	// auditverify1291: head presence + head/log reads go
	// through the pinned dir fd, never the path, so a
	// swapped symlinked dir cannot redirect them.
	if fd, statErr := syscall.Openat(int(dirFd.Fd()), filepath.Base(path)+".head", os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0); statErr == nil {
		rep.HeadPresent = true
		_ = syscall.Close(fd)
	} else if _, lerr := os.Lstat(path + ".head"); lerr == nil {
		rep.HeadPresent = true
	}
	var head auditHead
	headOK := false
	var headErr error
	if key != nil && rep.HeadPresent {
		head, headOK, headErr = readHeadVerifyPinned(dirFd, filepath.Base(path)+".head", path+".head", key)
		if headOK {
			rep.HeadSeq = head.Seq
		}
	}
	data, err := readAuditVerifyBounded(dirFd, filepath.Base(path), path, maxAuditLogBytes)
	if err != nil {
		return nil, rep, fmt.Errorf("security: open audit log %s: %w", path, err)
	}
	verifier := &AuditLog{path: path, headPath: path + ".head", key: key}

	var entries []Entry
	var entryLines []int
	prevHash := ""
	expectedSeq := 1
	seenHMAC := false
	unterminated := len(data) > 0 && data[len(data)-1] != '\n'
	lines := bytes.Split(data, []byte("\n"))
	fail := func(line, seq int, truncated bool, format string, args ...any) ([]Entry, VerifyReport, error) {
		rep.OK = false
		rep.FirstBadLine = line
		rep.FirstBadSeq = seq
		rep.Truncated = truncated
		rep.Reason = fmt.Sprintf(format, args...)
		return nil, rep, nil
	}
	for i, raw := range lines {
		line := strings.TrimSpace(string(raw))
		if line == "" {
			continue
		}
		lineNo := i + 1
		isLast := i == len(lines)-1
		if unterminated && isLast {
			// Append writes entry+"\n" in one Write; an
			// unterminated tail is a torn/partial write (or a
			// truncation mid-line). Unlike NewAuditLog, the
			// read-only verifier never truncates it away — it
			// reports it loudly.
			return fail(lineNo, expectedSeq, true,
				"partial last line (unterminated entry at seq %d: torn write or truncation)", expectedSeq)
		}
		var e Entry
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			return fail(lineNo, expectedSeq, false, "malformed entry (invalid JSON)")
		}
		if e.Seq != expectedSeq {
			return fail(lineNo, expectedSeq, false,
				"seq mismatch: expected seq %d, got %d (entry deleted, inserted or reordered)", expectedSeq, e.Seq)
		}
		if e.PrevHash != prevHash {
			return fail(lineNo, e.Seq, false, "prev_hash mismatch (chain broken)")
		}
		// Downgrade defence (M-G5 fix round 1, P1): legacy v0
		// entries are a prefix only. The unkeyed hash is
		// recomputable by anyone with log-write access, so a
		// v0 entry after the first v2 entry — or past the
		// signed head's seq, where a real append is always
		// v2 — is a forged append / tail downgrade, however
		// well its unkeyed hash recomputes.
		if e.Version == auditVersionLegacy && seenHMAC {
			return fail(lineNo, e.Seq, false,
				"legacy (v0) entry at seq %d after HMAC entries (downgrade or forged append)", e.Seq)
		}
		if e.Version == auditVersionLegacy && headOK && e.Seq > head.Seq {
			return fail(lineNo, e.Seq, false,
				"legacy (v0) entry at seq %d past signed head seq %d (downgrade or forged append)", e.Seq, head.Seq)
		}
		if err := verifier.verifyEntry(e); err != nil {
			if e.Version == auditVersionHMAC && key == nil {
				return fail(lineNo, e.Seq, false,
					"missing audit key: v2 (HMAC) entries cannot be verified without the key file")
			}
			return fail(lineNo, e.Seq, false, "%s", err.Error())
		}
		entries = append(entries, e)
		entryLines = append(entryLines, lineNo)
		prevHash = e.Hash
		expectedSeq++
		rep.EntriesChecked++
		if e.Version == auditVersionHMAC {
			rep.HMACEntries++
			seenHMAC = true
		} else {
			rep.LegacyEntries++
		}
	}

	// Signed head checkpoint: clean tail truncation (whole lines
	// removed, file still newline-terminated) is caught here.
	if rep.HeadPresent && key == nil {
		return fail(0, 0, false,
			"missing audit key: signed head checkpoint cannot be authenticated without the key file")
	}
	if headErr != nil {
		return fail(0, 0, false, "head checkpoint invalid: %s", stripPathPrefix(headErr.Error(), path))
	}
	if !rep.HeadPresent && key != nil && len(entries) > 0 {
		// Key present + non-empty log + no head (M-G5 fix round
		// 1, P1): a keyed install always writes a head for a
		// non-empty log, so the head was deleted — the shape
		// of a full downgrade to forged legacy entries, or of
		// truncation with the checkpoint removed. Fail loudly
		// instead of degrading to chain-only. (Pure-legacy
		// with no key keeps the caveat path; an empty log has
		// nothing to checkpoint yet.)
		return fail(0, 0, false,
			"signed head checkpoint missing but audit key present (head deleted or log replaced; refusing chain-only verification)")
	}
	if headOK {
		if head.Seq > len(entries) {
			return fail(len(entries)+1, len(entries)+1, true,
				"truncated: signed head records seq %d but the log ends at seq %d (%d entries missing)",
				head.Seq, len(entries), head.Seq-len(entries))
		}
		if entries[head.Seq-1].Hash != head.Hash {
			return fail(entryLines[head.Seq-1], head.Seq, false,
				"head checkpoint mismatch at seq %d (entry rewritten or log replaced)", head.Seq)
		}
	}
	rep.OK = true
	if entries == nil {
		entries = []Entry{}
	}
	return entries, rep, nil
}

// readAuditVerifyFileNoFollow1294 is readAuditStateFileBounded
// plus O_NOFOLLOW on the final component (auditcli1294): the
// daemon saver refuses a symlinked log file outright
// (statecap25), so the trust-receipt CLI must not adopt one —
// a planted audit.jsonl symlink to an outside forged legacy
// log (unkeyed v0 hash, recomputable) otherwise verifies OK
// and `orion audit approvals` lists forged decisions. Same
// caps, regular-only and error strings as the bounded reader;
// symlinked ancestors and the key file (statecap15/29 pin)
// still follow. Distinct name from auditverify1291's pinned
// dir readers so the union hunk-composes; at promote Atlas
// may instead add O_NOFOLLOW to 1291's Openat reads and drop
// this — either way final-component refusal must survive.
func readAuditVerifyFileNoFollow1294(path string, capBytes int64) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("audit state file %q is not a regular file; refusing to load", path)
	}
	if info.Size() > capBytes {
		return nil, fmt.Errorf("audit state file %q over the %d byte cap; refusing to load", path, capBytes)
	}
	data, err := io.ReadAll(io.LimitReader(f, capBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > capBytes {
		return nil, fmt.Errorf("audit state file %q over the %d byte cap; refusing to load", path, capBytes)
	}
	return data, nil
}

// readHeadNoFollow1294 is readHead with the auditcli1294
// NOFOLLOW final component: a planted audit.jsonl.head
// symlink to an outside checkpoint is refused, never
// followed. Same error strings/semantics as readHead.
func readHeadNoFollow1294(path string, key []byte) (head auditHead, ok bool, err error) {
	data, err := readAuditVerifyFileNoFollow1294(path, maxAuditHeadBytes)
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

// stripPathPrefix trims the "security: audit log <path>: " style
// prefixes readHead errors carry, keeping the report reason a short
// class string (the CLI prints the path itself).
func stripPathPrefix(msg, path string) string {
	msg = strings.TrimPrefix(msg, "security: ")
	msg = strings.Replace(msg, path+".head", "head file", 1)
	msg = strings.Replace(msg, path, "log file", 1)
	return msg
}

// ApprovalDecisionAction is the audit Action recorded for every
// permission-gate decision (M-G5): approved/denied, the tool, the
// decision source and the chat — never the tool arguments.
const ApprovalDecisionAction = "approval_decision"

// ApprovalDecision is one parsed approval_decision audit record.
type ApprovalDecision struct {
	Seq       int
	Timestamp time.Time
	Tool      string
	Decision  string // "approved" or "denied"
	Source    string // prompt, prompt-always, prompt-never, rule, denylist, ...
	ChatID    int64
}

// sanitizeDecisionToken keeps a value to one whitespace-free token
// so a model-chosen tool name can never inject extra key=value
// fields into the audit detail (or a newline into the log line —
// JSON encoding already prevents the latter).
func sanitizeDecisionToken(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9',
			r == '_', r == '-', r == ':', r == '.':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
		if b.Len() >= 64 {
			break
		}
	}
	if b.Len() == 0 {
		return "unknown"
	}
	return b.String()
}

// FormatApprovalDecisionDetail renders the audit Detail for one
// gate decision: "tool=<tool> decision=<approved|denied>
// source=<source> chat=<id>". No argument contents, ever.
func FormatApprovalDecisionDetail(tool, decision, source string, chatID int64) string {
	if decision != "approved" {
		decision = "denied"
	}
	return fmt.Sprintf("tool=%s decision=%s source=%s chat=%d",
		sanitizeDecisionToken(tool), decision, sanitizeDecisionToken(source), chatID)
}

// ParseApprovalDecisionDetail parses a detail written by
// FormatApprovalDecisionDetail. Anything else (including the legacy
// pending-card details) reports ok=false. Tool and source are
// re-sanitised to the writer's token alphabet on parse (M-G5 fix
// round 1, P3): a record that did not come through
// FormatApprovalDecisionDetail — e.g. crafted with ANSI/control
// bytes in the tool field — can never smuggle terminal escapes
// into `orion audit approvals` output.
func ParseApprovalDecisionDetail(detail string) (ApprovalDecision, bool) {
	var dec ApprovalDecision
	seen := map[string]bool{}
	for _, field := range strings.Fields(detail) {
		k, v, found := strings.Cut(field, "=")
		if !found || v == "" {
			return ApprovalDecision{}, false
		}
		seen[k] = true
		switch k {
		case "tool":
			dec.Tool = sanitizeDecisionToken(v)
		case "decision":
			if v != "approved" && v != "denied" {
				return ApprovalDecision{}, false
			}
			dec.Decision = v
		case "source":
			dec.Source = sanitizeDecisionToken(v)
		case "chat":
			id, err := strconv.ParseInt(v, 10, 64)
			if err != nil {
				return ApprovalDecision{}, false
			}
			dec.ChatID = id
		default:
			return ApprovalDecision{}, false
		}
	}
	if !seen["tool"] || !seen["decision"] || !seen["source"] || !seen["chat"] {
		return ApprovalDecision{}, false
	}
	return dec, true
}

// RecentApprovalDecisions extracts the newest limit approval
// decisions from verified entries, in chronological order. It also
// returns how many approval_decision entries were malformed and
// skipped, so a damaged record is counted, not silently dropped.
// limit <= 0 means no decisions.
func RecentApprovalDecisions(entries []Entry, limit int) ([]ApprovalDecision, int) {
	var all []ApprovalDecision
	skipped := 0
	for _, e := range entries {
		if e.Action != ApprovalDecisionAction {
			continue
		}
		dec, ok := ParseApprovalDecisionDetail(e.Detail)
		if !ok {
			skipped++
			continue
		}
		dec.Seq = e.Seq
		dec.Timestamp = e.Timestamp
		all = append(all, dec)
	}
	if limit <= 0 {
		return nil, skipped
	}
	if len(all) > limit {
		all = all[len(all)-limit:]
	}
	return all, skipped
}
