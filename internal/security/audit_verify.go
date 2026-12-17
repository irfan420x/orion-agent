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
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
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
	data, err := readAuditStateFileBounded(auditKeyPath(dir), maxAuditKeyFileBytes)
	if err == nil {
		if len(data) != auditKeyLen {
			return nil, fmt.Errorf("security: audit key %s has length %d, want %d", auditKeyPath(dir), len(data), auditKeyLen)
		}
		legacy, lerr := readAuditStateFileBounded(auditKeyLegacyPath(dir), maxAuditKeyFileBytes)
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
	legacy, lerr := readAuditStateFileBounded(auditKeyLegacyPath(dir), maxAuditKeyFileBytes)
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
func ReadVerifiedAuditEntries(path string) ([]Entry, VerifyReport, error) {
	var rep VerifyReport
	if strings.TrimSpace(path) == "" {
		return nil, rep, fmt.Errorf("security: audit log path is empty")
	}
	key, err := loadAuditKeyReadOnly(filepath.Dir(path))
	if err != nil {
		return nil, rep, err
	}
	// Stat the head up front (M-G5 fix round 1, P2-1): an early
	// chain failure must still report head presence accurately,
	// not "absent" merely because the head check was never
	// reached. When a key exists the head is also authenticated
	// up front so its seq can bound where legacy entries may sit
	// during the chain walk; a corrupt head is reported after
	// the walk, so a chain failure is still located by line.
	if _, statErr := os.Stat(path + ".head"); statErr == nil {
		rep.HeadPresent = true
	}
	var head auditHead
	headOK := false
	var headErr error
	if key != nil && rep.HeadPresent {
		head, headOK, headErr = readHead(path+".head", key)
		if headOK {
			rep.HeadSeq = head.Seq
		}
	}
	data, err := readAuditStateFileBounded(path, maxAuditLogBytes)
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
