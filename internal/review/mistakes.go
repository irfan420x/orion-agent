package review

// Deterministic mistake ledger (M-D4, P3-3): the feedback loop
// from repeated mistakes.
//
// The reference design (Orion Core background review) lets a model
// notice repeated patterns post-session and silently rewrite
// skills/memory. Orion's ledger is stricter and deterministic —
// no model call is involved in detection at all:
//
//   - Every finding from a wired source (today: drift
//     verification in core recall, and the session-extraction
//     save gate dropping a summary whole) is fingerprinted by
//     normalised kind+subject+rule, so case/whitespace variants
//     of the same finding are the same mistake.
//   - Occurrences count per DISTINCT source (session/chat):
//     repeats inside one session count once, so one bad turn
//     cannot manufacture a "pattern".
//   - At >= MistakeThreshold distinct sources the ledger creates
//     exactly ONE pending feedback proposal in the M-D1 store —
//     owner approve/reject, never applied silently. Further
//     distinct occurrences update that proposal's occurrence
//     refs, count and confidence in place; they never fork a
//     duplicate.
//   - A rejected fingerprint stays suppressed (no re-proposal
//     spam) until its distinct-source count doubles past the
//     count at rejection; then it is re-proposed exactly once,
//     with the re-proposal stated in the Why. An applied
//     fingerprint is never re-proposed: the rule is already
//     standing guidance.
//   - Confidence is a deterministic function of the count
//     (0.5 + 0.1 per distinct source, capped at 0.95), not a
//     model estimate.
//   - The ledger persists atomically at 0600 next to the
//     proposals (<dataDir>/review/mistake-ledger.json). A
//     corrupt ledger is an error, never a silent wipe.
//
// Finding sources (M-I3 completed the set): drift, extraction-gate,
// repeated tool failures (tool ran and failed; subject = tool name
// only, never args/error text), and user corrections (only an
// extractable, bounded don't/stop/never phrase from an interactive
// turn; a bare signal records nothing). The ledger wires only
// findings whose kind/subject/rule are known exactly at the point
// they are produced — see internal/core/mistakes.go.
//
// Concurrency: the mutex is in-process, like Store's. The owner
// rejecting a proposal from a second process (orion review
// reject) is picked up by status sync on the next Record; the
// read-modify-write of a pending proposal's count runs under
// the store's decision lock (M-I3 fix 2), so a rejection landing
// mid-update can never be overwritten back to pending.
//
// Cost (m-d4-review.md P3-1, documented, not yet optimised):
// Record is synchronous on its caller's goroutine. Same-source
// repeats short-circuit before any disk/store read, but the first
// occurrence per distinct source does a full proposal-store scan
// (Store.Get/listLocked), possibly a proposal rewrite+fsync, and a
// full ledger rewrite+fsync+dir-sync. For the drift source that
// caller is the recall turn path (before the model call),
// multiplied by simultaneously drifted memories; extraction-gate
// recording already runs in a background goroutine. Async/
// debounced drift recording is future work; the cost is bounded
// by distinct sources, never by turns, and only when the owner
// opted in.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

// ProposalSourceMistakeLedger marks a proposal created by the
// deterministic mistake ledger rather than a model review.
const ProposalSourceMistakeLedger = "mistake-ledger"

// MistakeThreshold is the number of DISTINCT sources a finding
// must recur in before it becomes a feedback proposal.
const MistakeThreshold = 2

// maxLedgerSources caps the distinct-source refs retained per
// fingerprint. Beyond it, occurrences still count (Overflow) but
// their refs are not retained, so a repeat from an overflowed
// source can count twice — a bounded, documented trade against
// unbounded ledger growth from pathological source ids.
const maxLedgerSources = 200

// Finding is one deterministic mistake observation from a wired
// source. Kind/Subject/Rule identify the mistake (they form the
// fingerprint); Source identifies where it was seen (a session or
// chat ref — repeats from the same Source count once); How is
// optional application guidance for the eventual proposal (the
// first non-empty How wins; it is not part of the fingerprint).
type Finding struct {
	Kind    string
	Subject string
	Rule    string
	How     string
	Source  string
}

// LedgerResult is one Record's outcome.
type LedgerResult struct {
	Fingerprint string
	// Count is the distinct-source count after this Record.
	Count int
	// NewSource reports whether Source was not seen before for
	// this fingerprint (same-session repeats are not new).
	NewSource bool
	// ProposalID is the live proposal for this fingerprint, if
	// one exists (pending, or the rejected/applied one).
	ProposalID string
	// Proposed reports whether THIS Record created a proposal
	// (first crossing, or a re-proposal after doubling).
	Proposed bool
	// Suppressed, when non-empty, says why a threshold-crossing
	// finding did not (re-)propose.
	Suppressed string
}

// ledgerEntry is one fingerprint's persisted state.
type ledgerEntry struct {
	Kind    string   `json:"kind"`
	Subject string   `json:"subject"`
	Rule    string   `json:"rule"`
	How     string   `json:"how,omitempty"`
	Sources []string `json:"sources"`
	// Overflow counts distinct sources beyond maxLedgerSources
	// whose refs were not retained.
	Overflow  int       `json:"overflow,omitempty"`
	FirstSeen time.Time `json:"first_seen"`
	LastSeen  time.Time `json:"last_seen"`
	// ProposalID is the current proposal for this fingerprint.
	ProposalID string `json:"proposal_id,omitempty"`
	// Epoch counts re-proposals after rejection (0 = original).
	Epoch int `json:"epoch,omitempty"`
	// RejectedAtCount is the distinct-source count when the
	// current proposal's rejection was first observed; the
	// fingerprint re-proposes when Count reaches twice it.
	RejectedAtCount int `json:"rejected_at_count,omitempty"`
	// Applied records that the owner applied the proposal: the
	// rule is standing guidance and is never re-proposed.
	Applied bool `json:"applied,omitempty"`
}

func (e *ledgerEntry) count() int { return len(e.Sources) + e.Overflow }

// ledgerFile is the on-disk shape.
type ledgerFile struct {
	Version int                     `json:"version"`
	Entries map[string]*ledgerEntry `json:"entries"`
}

// Ledger is the deterministic mistake ledger over a proposal
// Store. Construct with NewLedger; Record is safe for concurrent
// use within the process.
type Ledger struct {
	mu      sync.Mutex
	store   *Store
	path    string
	now     func() time.Time
	entries map[string]*ledgerEntry
	// dirty records that in-memory entries have changes the last
	// persist failed to write; the next Record retries the persist
	// even on a same-source repeat (P3-4).
	dirty bool
	// updatePendingFn, when set, replaces updatePendingLocked.
	// Test seam: a store failure between status sync and the
	// pending-proposal update cannot be induced via the filesystem
	// alone (sync reads the same store first).
	updatePendingFn func(*ledgerEntry) error
}

const maxLedgerBytes = 8 << 20

// Bounded state-file read (statecap12 r260, reused for proposals
// statecap17 r265): plain os.ReadFile blocked forever on a FIFO
// at the state path and loaded an
// arbitrarily large file into memory. O_NONBLOCK open, regular
// file only, cap+1 read, refuse over-cap (never truncate).
// Symlink-to-regular preserved (follow variant, statecap3/6/7
// policy; local helper until internal/statefile promotes).
func readReviewFileBounded(path string, capBytes int64) ([]byte, error) {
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

// NewLedger opens (creating if needed) the mistake ledger in the
// store's review directory. An absent file is an empty ledger; a
// corrupt file is an error and is left untouched.
func NewLedger(store *Store) (*Ledger, error) {
	if store == nil {
		return nil, errors.New("review: mistake ledger needs a proposal store")
	}
	l := &Ledger{
		store:   store,
		path:    filepath.Join(store.Dir(), "mistake-ledger.json"),
		now:     time.Now,
		entries: map[string]*ledgerEntry{},
	}
	data, err := readReviewFileBounded(l.path, maxLedgerBytes)
	if errors.Is(err, os.ErrNotExist) {
		return l, nil
	}
	if err != nil {
		return nil, fmt.Errorf("review: read mistake ledger: %w", err)
	}
	var f ledgerFile
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("review: mistake ledger %q is corrupt (left untouched): %w", l.path, err)
	}
	if f.Version != 1 {
		return nil, fmt.Errorf("review: mistake ledger %q has unsupported version %d (left untouched)", l.path, f.Version)
	}
	if f.Entries != nil {
		l.entries = f.Entries
	}
	if err := validateLedgerEntries(l.entries); err != nil {
		return nil, fmt.Errorf("review: mistake ledger %q is semantically invalid (left untouched): %w", l.path, err)
	}
	return l, nil
}

// validateLedgerEntries rejects hand-edited/corrupt entry shapes
// JSON alone accepts (m-d4-review.md P3-4): a null entry would
// panic Record on the turn path when its fingerprint is hit, and
// duplicated sources would inflate the distinct-source count.
// Every entry must be exactly what Record could have written:
// key = fingerprint of kind/subject/rule, 1..maxLedgerSources
// distinct non-empty sources, overflow only past a full source
// list, non-negative epoch/rejection snapshot consistent with the
// count, and sane seen timestamps.
func validateLedgerEntries(entries map[string]*ledgerEntry) error {
	for fp, e := range entries {
		if e == nil {
			return fmt.Errorf("entry %q is null", fp)
		}
		if !isLowerHex64(fp) {
			return fmt.Errorf("entry key %q is not a 64-hex fingerprint", fp)
		}
		if strings.TrimSpace(e.Kind) == "" || strings.TrimSpace(e.Subject) == "" || strings.TrimSpace(e.Rule) == "" {
			return fmt.Errorf("entry %s has empty kind/subject/rule", fp[:12])
		}
		if want := MistakeFingerprint(e.Kind, e.Subject, e.Rule); want != fp {
			return fmt.Errorf("entry key %s does not match its kind/subject/rule fingerprint %s", fp[:12], want[:12])
		}
		if len(e.Sources) == 0 || len(e.Sources) > maxLedgerSources {
			return fmt.Errorf("entry %s retains %d sources, want 1..%d", fp[:12], len(e.Sources), maxLedgerSources)
		}
		seen := make(map[string]bool, len(e.Sources))
		for _, s := range e.Sources {
			if s == "" || s != strings.TrimSpace(s) {
				return fmt.Errorf("entry %s has empty or padded source %q", fp[:12], s)
			}
			if seen[s] {
				return fmt.Errorf("entry %s duplicates source %q; sources are distinct", fp[:12], s)
			}
			seen[s] = true
		}
		if e.Overflow < 0 {
			return fmt.Errorf("entry %s has negative overflow %d", fp[:12], e.Overflow)
		}
		if e.Overflow > 0 && len(e.Sources) != maxLedgerSources {
			return fmt.Errorf("entry %s has overflow %d but only %d retained sources", fp[:12], e.Overflow, len(e.Sources))
		}
		if e.Epoch < 0 {
			return fmt.Errorf("entry %s has negative epoch %d", fp[:12], e.Epoch)
		}
		if e.RejectedAtCount < 0 || e.RejectedAtCount > e.count() {
			return fmt.Errorf("entry %s rejected_at_count %d outside 0..count %d", fp[:12], e.RejectedAtCount, e.count())
		}
		if e.RejectedAtCount > 0 && e.ProposalID == "" {
			return fmt.Errorf("entry %s has a rejection snapshot but no proposal link", fp[:12])
		}
		if e.FirstSeen.IsZero() || e.LastSeen.IsZero() || e.LastSeen.Before(e.FirstSeen) {
			return fmt.Errorf("entry %s has invalid first/last seen %v/%v", fp[:12], e.FirstSeen, e.LastSeen)
		}
	}
	return nil
}

// MistakeFingerprint is the deterministic identity of a finding:
// sha256 over normalised kind, subject and rule. Normalisation
// lowercases and collapses whitespace, so the same finding
// reported with different casing or spacing is one mistake.
func MistakeFingerprint(kind, subject, rule string) string {
	h := sha256.Sum256([]byte(strings.Join([]string{
		normaliseFinding(kind), normaliseFinding(subject), normaliseFinding(rule),
	}, "\x00")))
	return hex.EncodeToString(h[:])
}

func normaliseFinding(s string) string {
	return strings.Join(strings.Fields(strings.ToLower(s)), " ")
}

// confidenceForCount scales deterministically with the
// distinct-source count: 0.7 at the threshold of 2, +0.1 per
// further source, capped at 0.95. Integer arithmetic keeps the
// stored float exact (0.7, not 0.7000000000000001).
func confidenceForCount(count int) float64 {
	c := 50 + 10*count
	if c > 95 {
		c = 95
	}
	return float64(c) / 100
}

// Record folds one finding into the ledger: it counts the
// occurrence if Source is new for this fingerprint, creates the
// single feedback proposal when the distinct-source threshold is
// crossed (or re-proposes after a rejection's count doubles),
// and updates the pending proposal's provenance as the finding
// recurs. It never applies anything and never calls a model.
func (l *Ledger) Record(f Finding) (LedgerResult, error) {
	kind := strings.TrimSpace(f.Kind)
	subject := strings.TrimSpace(f.Subject)
	rule := strings.TrimSpace(f.Rule)
	source := strings.TrimSpace(f.Source)
	if kind == "" || subject == "" || rule == "" || source == "" {
		return LedgerResult{}, fmt.Errorf("review: mistake finding needs kind, subject, rule and source (got kind=%q subject=%q rule=%q source=%q)",
			kind, subject, rule, source)
	}
	fp := MistakeFingerprint(kind, subject, rule)

	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now().UTC()
	entry, ok := l.entries[fp]
	changed := false
	if !ok {
		entry = &ledgerEntry{
			Kind: kind, Subject: subject, Rule: rule,
			How: strings.TrimSpace(f.How), FirstSeen: now, LastSeen: now,
		}
		l.entries[fp] = entry
		changed = true
	} else if entry.How == "" && strings.TrimSpace(f.How) != "" {
		entry.How = strings.TrimSpace(f.How)
		changed = true
	}

	// Same-source repeat of a known fingerprint: nothing counts,
	// nothing is written, and the proposal store is not even read
	// (drift findings can fire every turn of a session). Owner
	// decisions are observed on the next DISTINCT source instead,
	// before that occurrence is counted — the rejection snapshot
	// below is still exact, because only distinct sources move
	// the count.
	if ok && !changed {
		for _, s := range entry.Sources {
			if s == source {
				res := LedgerResult{
					Fingerprint: fp, Count: entry.count(),
					ProposalID: entry.ProposalID,
				}
				// A previous persist failed (P3-4): flush the
				// dirty ledger now instead of waiting for the
				// next distinct source to retry it.
				if l.dirty {
					if err := l.persistLocked(); err != nil {
						return res, err
					}
				}
				return res, nil
			}
		}
	}

	// Sync the proposal's owner-decided status first: a reject or
	// apply from `orion review ...` (another process) is observed
	// here, before this occurrence is counted, so RejectedAtCount
	// snapshots the count as it stood at rejection.
	status := Status("")
	var syncErr error
	if entry.ProposalID != "" && !entry.Applied {
		p, err := l.store.Get(entry.ProposalID)
		if errors.Is(err, ErrProposalNotFound) {
			// The proposal file is gone: owner deletion is intent.
			// Forget the link and let the threshold logic below
			// re-propose if warranted.
			entry.ProposalID = ""
			entry.RejectedAtCount = 0
			changed = true
		} else if err != nil {
			// Corrupt/unreadable store (P3-2): NOT deletion. Keep
			// the proposal link and any rejection snapshot —
			// suppression must survive store corruption. The
			// occurrence is still counted and persisted below,
			// nothing is (re-)proposed while the status is
			// unknown, and the error is surfaced to the caller.
			syncErr = fmt.Errorf("review: sync mistake proposal %s status (suppression kept): %w",
				entry.ProposalID, err)
		} else {
			status = p.Status
			switch p.Status {
			case StatusRejected:
				if entry.RejectedAtCount == 0 {
					entry.RejectedAtCount = entry.count()
					changed = true
				}
			case StatusApplied:
				entry.Applied = true
				changed = true
			}
		}
	}

	newSource := true
	for _, s := range entry.Sources {
		if s == source {
			newSource = false
			break
		}
	}
	if newSource {
		if len(entry.Sources) < maxLedgerSources {
			entry.Sources = append(entry.Sources, source)
		} else {
			entry.Overflow++
		}
		entry.LastSeen = now
		changed = true
	}
	count := entry.count()
	res := LedgerResult{
		Fingerprint: fp, Count: count, NewSource: newSource,
		ProposalID: entry.ProposalID,
	}

	propose := false
	switch {
	case count < MistakeThreshold:
		// One distinct source is an incident, not a pattern.
	case entry.Applied:
		res.Suppressed = "already applied: the rule is standing guidance"
	case entry.ProposalID == "":
		propose = true
	case status == StatusRejected:
		if entry.RejectedAtCount > 0 && count >= 2*entry.RejectedAtCount {
			propose = true
		} else {
			res.Suppressed = fmt.Sprintf("rejected at count %d; suppressed until the count doubles to %d",
				entry.RejectedAtCount, 2*entry.RejectedAtCount)
		}
	case status == StatusPending && newSource:
		// Recurrence while pending: update provenance/count/
		// confidence on the one proposal, never fork another.
		update := l.updatePendingLocked
		if l.updatePendingFn != nil {
			update = l.updatePendingFn
		}
		if err := update(entry); err != nil {
			// Persist the counted occurrence even though the
			// proposal update failed (P3-4): the in-memory count
			// would otherwise block same-source retry and the
			// occurrence would be lost on restart. The next
			// distinct source brings the proposal up to date.
			if perr := l.persistLocked(); perr != nil {
				return res, fmt.Errorf("%w (also persisting the counted occurrence failed: %v)", err, perr)
			}
			return res, err
		}
		changed = true
	}
	if syncErr != nil && res.Suppressed == "" && count >= MistakeThreshold && !entry.Applied {
		res.Suppressed = "proposal status unreadable (store error); not re-proposing until it can be read"
	}

	if propose {
		p, err := l.createProposalLocked(fp, entry)
		if err != nil {
			// Persist the counted occurrence even though the
			// proposal failed: the next distinct occurrence
			// retries creation (ProposalID is still unset or
			// still the rejected one).
			_ = l.persistLocked()
			return res, err
		}
		entry.ProposalID = p.ID
		entry.RejectedAtCount = 0
		res.ProposalID = p.ID
		res.Proposed = true
		changed = true
		if logErr := l.store.AppendLog(LogEntry{
			Time: now, Event: "mistake-proposal", SessionID: source,
			ProposalID: p.ID,
			Detail: fmt.Sprintf("fingerprint %s kind %s subject %q distinct_sources %d epoch %d",
				fp[:12], entry.Kind, entry.Subject, count, entry.Epoch),
		}); logErr != nil {
			_ = l.persistLocked()
			return res, fmt.Errorf("review: mistake proposal %s stored but appending to the review log failed: %w", p.ID, logErr)
		}
	}

	if changed || l.dirty {
		if err := l.persistLocked(); err != nil {
			return res, err
		}
	}
	if syncErr != nil {
		return res, syncErr
	}
	return res, nil
}

// createProposalLocked builds and stores the feedback proposal
// for an entry crossing (or re-crossing) the threshold. The
// proposal's hashed substance (title/description/rule/why/how)
// is count-independent — the live count rides in the unhashed
// provenance fields — except that a re-proposal after rejection
// says so in its Why, which also makes its dedup hash differ
// from the rejected original's, so Store.Add cannot dedup it
// back into the rejected proposal.
func (l *Ledger) createProposalLocked(fp string, entry *ledgerEntry) (Proposal, error) {
	if entry.ProposalID != "" {
		// Re-proposal after rejection: bump the epoch first so
		// the Why (and therefore the dedup hash) is distinct.
		entry.Epoch++
	}
	why := fmt.Sprintf("The same %s finding about %q was recorded deterministically in at least %d distinct sessions/chats (repeats inside one session count once), so it is a repeated pattern, not a one-off. The occurrence refs and live distinct-source count are in this proposal's provenance; no model judged this — the ledger counted it.",
		entry.Kind, entry.Subject, MistakeThreshold)
	if entry.Epoch > 0 {
		why += fmt.Sprintf(" This is re-proposal %d: the previous proposal was rejected and the finding has since recurred enough to double its distinct-source count.", entry.Epoch)
	}
	how := entry.How
	if how == "" {
		how = fmt.Sprintf("Apply this rule whenever %q comes up. If the underlying cause is fixed, reject this proposal — the ledger stays quiet unless the finding's distinct-source count doubles again.", entry.Subject)
	}
	p := Proposal{
		Kind:        KindFeedback,
		Title:       truncateRunes(singleLine("Repeated "+entry.Kind+": "+entry.Subject), 120),
		Description: "Proposed by the deterministic mistake ledger after the same finding recurred in distinct sessions.",
		Body:        truncateRunes(entry.Rule, 2000),
		Rule:        truncateRunes(entry.Rule, 2000),
		Why:         truncateRunes(why, 1500),
		How:         truncateRunes(how, 500),
		SaveKind:    "correction",
		SessionID:   entry.Sources[0],
		Confidence:  confidenceForCount(entry.count()),
		Source:      ProposalSourceMistakeLedger,
		Fingerprint: fp,
		Occurrences: append([]string(nil), entry.Sources...),
		// OccurrenceCount is the full distinct count, including
		// any overflowed sources whose refs were not retained.
		OccurrenceCount: entry.count(),
	}
	if err := validateProposal(p, map[int]bool{}, nil, nil); err != nil {
		return Proposal{}, fmt.Errorf("review: mistake proposal for %q fails validation: %w", entry.Subject, err)
	}
	stored, deduped, err := l.store.Add(p)
	if err != nil {
		return Proposal{}, fmt.Errorf("review: store mistake proposal: %w", err)
	}
	if deduped && stored.Fingerprint != fp {
		return Proposal{}, fmt.Errorf("review: mistake proposal for %q collides with existing proposal %s of a different fingerprint; refusing to merge two mistakes", entry.Subject, stored.ID)
	}
	// deduped with our fingerprint is crash recovery: a previous
	// Record stored the proposal but died before persisting the
	// ledger link. Adopt it.
	return stored, nil
}

// updatePendingLocked refreshes a pending proposal's occurrence
// provenance, count and confidence. The re-read -> pending-check
// -> write sequence holds the decision lock (M-I3 fix 2, P1):
// re-checking outside the lock left a window where the owner's
// Deny landed between Get and Update and was overwritten back
// to pending. Lock ordering: ledger.mu (held by Record) ->
// decision flock -> store.mu; Apply/Reject hold decision and
// never take ledger.mu, so this cannot deadlock.
func (l *Ledger) updatePendingLocked(entry *ledgerEntry) error {
	unlock, err := l.store.LockDecision()
	if err != nil {
		return err
	}
	defer unlock()
	p, err := l.store.Get(entry.ProposalID)
	if err != nil {
		return fmt.Errorf("review: reload mistake proposal %s: %w", entry.ProposalID, err)
	}
	if p.Status != StatusPending {
		return nil // decided since sync; next Record observes it
	}
	p.Occurrences = append([]string(nil), entry.Sources...)
	p.OccurrenceCount = entry.count()
	p.Confidence = confidenceForCount(entry.count())
	if err := l.store.Update(p); err != nil {
		return fmt.Errorf("review: update mistake proposal %s: %w", p.ID, err)
	}
	return nil
}

// persistLocked writes the ledger atomically and tracks the
// dirty flag: a failed persist marks the in-memory entries dirty
// so the next Record retries (P3-4), a successful one clears it.
func (l *Ledger) persistLocked() error {
	err := l.writeLedgerLocked()
	l.dirty = err != nil
	return err
}

// writeLedgerLocked writes the ledger atomically (temp + fsync +
// rename + dir sync) at 0600, matching the proposal store.
func (l *Ledger) writeLedgerLocked() error {
	data, err := json.MarshalIndent(ledgerFile{Version: 1, Entries: l.entries}, "", "  ")
	if err != nil {
		return fmt.Errorf("review: marshal mistake ledger: %w", err)
	}
	data = append(data, '\n')
	dir := filepath.Dir(l.path)
	// reviewsave1283: refuse a review dir swapped for a symlink
	// after open, then write through OpenRoot (shared helper).
	if err := checkReviewDir(dir, true); err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return fmt.Errorf("review: open review dir %q: %w", dir, err)
	}
	defer root.Close()
	tmp, tmpName, err := createReviewTemp(root, ".mistake-ledger-")
	if err != nil {
		return fmt.Errorf("review: create temp mistake ledger: %w", err)
	}
	defer root.Remove(tmpName) // no-op after a successful rename
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("review: chmod temp mistake ledger: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("review: write mistake ledger: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("review: sync mistake ledger: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("review: close mistake ledger: %w", err)
	}
	if err := root.Rename(tmpName, filepath.Base(l.path)); err != nil {
		return fmt.Errorf("review: rename mistake ledger to %q: %w", l.path, err)
	}
	return syncDir(dir)
}

func singleLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func truncateRunes(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max])
}
