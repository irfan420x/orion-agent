package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/irfan/orion/internal/filelock"
	"github.com/irfan/orion/internal/permissions"
	"github.com/irfan/orion/internal/security"
)

// ToolJournal is a durable per-update record of completed tool
// calls (F-A9-1). PollStream is at-least-once by design: an update
// whose turn was killed mid-execution (SIGTERM, VM reboot — four
// silent reboots happened on 2026-11-13 alone) is re-delivered
// after the restart, and the re-delivered turn used to run its
// tools a second time. The journal closes that: executeTool
// records every executed tool call under the update's id —
// durably, before the result is fed back to the model — and a
// re-delivered turn replays the recorded result instead of
// re-executing the tool.
//
// Records are keyed by (update id, tool name, canonical
// arguments, occurrence): the occurrence index disambiguates a
// repeated identical call inside one turn (the model may
// legitimately call the same tool with the same arguments twice)
// from a re-delivery replay. The index counts only calls that
// reached the journal lookup — gate denials, hook blocks and
// skill-restriction refusals never consume one — so both runs of
// an identical call sequence agree on the indices. A re-delivered
// turn that diverges (the model takes a different path) simply
// misses the journal and executes normally; a lookup can only
// hit for the identical call, so replay can never return a result
// for a call that did not happen.
//
// Storage is one JSONL file per update id under dir
// (<dir>/<updateID>.jsonl), 0600, appended with Sync before the
// result is returned — the record is durable before the model
// sees the result. Files older than journalRetention (24h) are
// pruned: Telegram re-delivers unconfirmed updates only within
// its 24h window, so an older record can never be replayed. A
// failed record is fail-open (executeTool logs it and the turn
// proceeds): the worst case is the pre-journal behaviour — a
// re-delivered turn may re-run that one call.
//
// The journal is advisory, not authoritative: a corrupt line is
// skipped at load, a missing or unwritable dir disables the
// journal (NewToolJournal returns the error and the caller runs
// without one), and a nil *ToolJournal is inert everywhere.
//
// Residual windows, documented not hidden: a kill between the
// tool returning and the record's Sync still double-runs that
// one call (the window is the Sync itself, microseconds —
// Record is called immediately after Execute returns, before
// anything else); and tools whose results reference in-process
// state that does not survive a restart are excluded from the
// journal entirely (see journalExcludedTools in agent.go), so
// they always re-execute against live state. The "skill" tool
// is excluded for the same structural reason: its effect is
// agent-loop activation state (setActiveSkill), and a replayed
// invoke would never re-activate, dropping the skill's tool
// restriction on a re-delivered turn (F-A10-1). A journal file
// written by rc14 may still hold a recorded skill invoke; it is
// ignored (the exclusion skips the lookup) and pruned with the
// rest of the file after journalRetention.
type ToolJournal struct {
	mu        sync.RWMutex
	dir       string
	byUpdate  map[int64][]toolJournalRecord
	lastPrune time.Time
}

// toolJournalRecord is one completed tool call, as stored (one
// JSON line per record).
type toolJournalRecord struct {
	UpdateID int64 `json:"update_id"`
	// Task identity stamp (taskid859): the surface/chat/sender of
	// the task that recorded this call. Replay is scoped to the
	// same task (LookupTask) — a bare update id is not a task:
	// another chat, or another surface whose ids share the
	// numeric space, must never replay this record. Records
	// written before the stamp existed have empty fields and
	// still replay (24h retention bounds that compat window).
	Surface    string `json:"surface,omitempty"`
	ChatID     int64  `json:"chat_id,omitempty"`
	SenderID   int64  `json:"sender_id,omitempty"`
	Occurrence int    `json:"occurrence"`
	ToolName   string `json:"tool"`
	Arguments  string `json:"arguments"`
	Result     string `json:"result"`
	// Failed is the typed tool-failure signal at record time, so
	// a replayed failure still counts as a tool error on the
	// re-delivered turn without sniffing the result text.
	// Records written before this field existed replay as
	// not-failed (24h retention bounds the window).
	Failed     bool      `json:"failed,omitempty"`
	Pending    bool      `json:"pending,omitempty"`
	RecordedAt time.Time `json:"recorded_at"`
}

// journalRetention bounds the journal on disk: records older
// than this can never be replayed (Telegram's re-delivery window
// is 24h), so they are pruned.
const journalRetention = 24 * time.Hour

// journalPruneInterval is how often Record re-checks for stale
// files, so a long-lived daemon prunes without a restart.
const journalPruneInterval = time.Hour

// maxJournalFileBytes caps one per-update journal file at load
// (statecap10 r258, room-transcript precedent): a turn's records
// are tool results, and 64MiB is far past any real turn, while a
// planted huge file cannot load whole with unbounded records
// indexed. Trade-off named: a legit journal past the cap is
// skipped whole at load — the advisory journal's documented
// fail-open (worst case a re-delivered turn re-runs its tools).
const maxJournalFileBytes = 64 << 20

// Aggregate journal load caps (statecap35 r284): the per-file
// cap alone left the directory total unbounded — load read and
// indexed every per-update file at startup, before prune, so
// 24h retention bounded age but not count or total bytes.
// Excess files are skipped newest-first (the advisory
// fail-open a bad file already gets); one legit max-size file
// still loads whole.
const (
	maxJournalLoadFiles = 8192
	maxJournalLoadBytes = 64 << 20
	// maxJournalScanBytes bounds total load() scan work
	// (statecap35fix r294): loaded + skipped file sizes.
	// 2x the load cap keeps innocent dirs (total <= load
	// cap) loading exactly as before while stopping a
	// planted run of just-over-remaining files from being
	// read/skipped without bound. Trade-off named: past
	// the scan budget, older small files that would have
	// fit the remainder are not reached — the journal is
	// advisory fail-open, bounded startup work wins.
	maxJournalScanBytes = 2 * maxJournalLoadBytes
)

// readJournalFile reads one journal file capped, refusing a
// symlinked or non-regular file: plain os.ReadFile blocked
// forever on a FIFO at <updateID>.jsonl, bricking daemon startup
// despite load's skip-bad-file contract, and a planted symlink
// imported replay records from elsewhere. O_NONBLOCK makes the
// FIFO open return so the fstat refusal can fire.
func readJournalFile(path string) ([]byte, error) {
	f, err := filelock.OpenFile(path, os.O_RDONLY|filelock.NoFollow|filelock.Nonblock, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("core: tool journal %q is not a regular file; refusing to load", path)
	}
	if info.Size() > maxJournalFileBytes {
		return nil, fmt.Errorf("core: tool journal %q is %d bytes, over the %d byte cap; refusing to load", path, info.Size(), maxJournalFileBytes)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxJournalFileBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxJournalFileBytes {
		return nil, fmt.Errorf("core: tool journal %q is over the %d byte cap; refusing to load", path, maxJournalFileBytes)
	}
	return data, nil
}

// refuseSymlinkJournalDir refuses a symlinked or non-directory
// journal dir (jrndir1305): MkdirAll no-ops on a planted symlink
// at <DataDir>/tool-journal, so load imported replay records
// from the link target, Record appended there, and prune
// deleted *.jsonl files there. Only the final component is
// Lstat'ed, so symlinked ancestors keep working; an absent dir
// is not an error (callers keep their create-it semantics).
func refuseSymlinkJournalDir(dir string) error {
	// trailclean1312: Clean first — Lstat("link/") and
	// Lstat("link/.") report the target directory, so a
	// trailing-slash/dot spelling skipped the refusal; the
	// helper must not depend on caller spelling.
	dir = filepath.Clean(dir)
	info, err := os.Lstat(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("core: tool journal dir %q is not a directory (symlink or other); refusing journal outside it", dir)
	}
	return nil
}

// NewToolJournal opens (or creates) the journal under dir,
// loading any records already on disk — a restarted daemon
// replays run-1 records from a killed turn — and pruning files
// older than journalRetention. A failure to create or read the
// directory is an error; the caller runs without a journal.
func NewToolJournal(dir string) (*ToolJournal, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, fmt.Errorf("core: tool journal directory must not be empty")
	}
	// jrndir1305: refuse before MkdirAll (which no-ops on a
	// planted symlink) and re-check after (the dir may have
	// appeared since the first check). Refusal is the existing
	// failure mode: caller runs without a journal.
	if err := refuseSymlinkJournalDir(dir); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("core: tool journal: create %s: %w", dir, err)
	}
	if err := refuseSymlinkJournalDir(dir); err != nil {
		return nil, err
	}
	j := &ToolJournal{dir: dir, byUpdate: map[int64][]toolJournalRecord{}}
	if err := j.load(); err != nil {
		return nil, err
	}
	j.prune(time.Now())
	j.lastPrune = time.Now()
	return j, nil
}

// load reads every *.jsonl file in the journal dir into the
// in-memory index. A malformed line is skipped (the record can
// never match a lookup anyway); a file that cannot be read at all
// is skipped the same way — the journal is advisory, and a bad
// file must not brick the daemon.
func (j *ToolJournal) load() error {
	entries, err := os.ReadDir(j.dir)
	if err != nil {
		return fmt.Errorf("core: tool journal: read %s: %w", j.dir, err)
	}
	type candidate struct {
		id   int64
		name string
	}
	var candidates []candidate
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".jsonl") {
			continue
		}
		id, err := strconv.ParseInt(strings.TrimSuffix(e.Name(), ".jsonl"), 10, 64)
		if err != nil {
			continue
		}
		candidates = append(candidates, candidate{id, e.Name()})
	}
	// Newest update ids first, so the aggregate caps below
	// keep the records a re-delivery can still replay.
	sort.Slice(candidates, func(i, k int) bool { return candidates[i].id > candidates[k].id })
	loadedFiles := 0
	examined := 0
	var loadedBytes, scannedBytes int64
	for _, c := range candidates {
		if loadedFiles >= maxJournalLoadFiles || loadedBytes >= maxJournalLoadBytes ||
			examined >= maxJournalLoadFiles || scannedBytes > maxJournalScanBytes {
			break
		}
		examined++
		id := c.id
		path := filepath.Join(j.dir, c.name)
		// statecap35fix r294: size pre-check before reading.
		// A file that cannot fit the remaining load budget
		// (or exceeds the per-file cap) is skipped WITHOUT
		// being read whole, and its size counts toward the
		// scan budget (counted size capped at the per-file
		// cap, so one huge sparse plant cannot alone exhaust
		// it). Lstat + regular-only matches readJournalFile's
		// NOFOLLOW refusal: symlink/FIFO plants are skipped
		// unopened. Examined candidates count toward the
		// file cap, bounding stat work too.
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		counted := info.Size()
		if counted > maxJournalFileBytes {
			counted = maxJournalFileBytes
		}
		if info.Size() > maxJournalFileBytes ||
			(loadedFiles > 0 && loadedBytes+info.Size() > maxJournalLoadBytes) {
			scannedBytes += counted
			continue
		}
		data, err := readJournalFile(path)
		if err != nil {
			scannedBytes += counted
			continue
		}
		scannedBytes += int64(len(data))
		if loadedBytes+int64(len(data)) > maxJournalLoadBytes && loadedFiles > 0 {
			continue
		}
		loadedFiles++
		loadedBytes += int64(len(data))
		for _, line := range strings.Split(string(data), "\n") {
			line = strings.TrimSpace(line)
			if line == "" {
				continue
			}
			var rec toolJournalRecord
			if err := json.Unmarshal([]byte(line), &rec); err != nil {
				continue
			}
			if rec.UpdateID != id || rec.ToolName == "" {
				continue
			}
			j.byUpdate[id] = append(j.byUpdate[id], rec)
		}
	}
	// Keep each update's records in file order (record order):
	// the file is append-only, so load order is record order.
	return nil
}

// prune deletes per-update files whose records are all older
// than journalRetention, and drops their index entries. It is
// called at open and lazily from Record. Errors are ignored:
// pruning is housekeeping, never load-bearing.
func (j *ToolJournal) prune(now time.Time) {
	// jrndir1305: prune deletes files, so a journal dir swapped
	// for a symlink after construction must delete nothing in
	// the link target.
	if err := refuseSymlinkJournalDir(j.dir); err != nil {
		return
	}
	cutoff := now.Add(-journalRetention)
	entries, err := os.ReadDir(j.dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".jsonl") {
			continue
		}
		id, err := strconv.ParseInt(strings.TrimSuffix(e.Name(), ".jsonl"), 10, 64)
		if err != nil {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		if info.ModTime().After(cutoff) {
			continue
		}
		_ = os.Remove(filepath.Join(j.dir, e.Name()))
		delete(j.byUpdate, id)
	}
}

// Lookup returns the recorded result (and its typed failure
// flag) for the occurrence-th identical call of (tool, canonical
// arguments) in update id's turn, and whether one exists.
// canonicalArgs must already be canonicalised with
// CanonicalToolArguments.
func (j *ToolJournal) Lookup(updateID int64, tool, canonicalArgs string, occurrence int) (string, bool, bool) {
	return j.LookupTask(TaskIdentity{UpdateID: updateID}, tool, canonicalArgs, occurrence)
}

// LookupTask is Lookup scoped to a task identity (taskid859): a
// record stamped with a different surface or chat is a different
// task's record and never replays here, even when the update id,
// tool, arguments and occurrence all match. An unstamped
// (pre-taskid859) record still matches — compat inside the 24h
// retention window. An identity without a surface is the legacy
// unscoped lookup (Lookup).
func (j *ToolJournal) LookupTask(id TaskIdentity, tool, canonicalArgs string, occurrence int) (string, bool, bool) {
	j.mu.RLock()
	defer j.mu.RUnlock()
	return j.lookupTaskLocked(id, tool, canonicalArgs, occurrence)
}

const unknownBrowserEffect = "Browser effect outcome unknown after interruption. Do not repeat or continue mutating this browser task. Observe the current page with look or snapshot/verify, report uncertainty and wait for a new owner-authorized task."

func journalRecordMatchesTask(id TaskIdentity, rec toolJournalRecord) bool {
	return !id.Valid() || rec.Surface == "" || id.SameTask(TaskIdentity{Surface: rec.Surface, ChatID: rec.ChatID, UpdateID: rec.UpdateID})
}

func (j *ToolJournal) lookupTaskLocked(id TaskIdentity, tool, canonicalArgs string, occurrence int) (string, bool, bool) {
	// Also ignore observations persisted by previous adapter versions.
	if liveObservation(tool) {
		return "", false, false
	}
	rec, ok := j.lookupRecordLocked(id, tool, canonicalArgs, occurrence)
	if !ok {
		return "", false, false
	}
	if rec.Pending {
		return unknownBrowserEffect, true, true
	}
	if isLiveAction(tool) {
		return "Historical Live receipt. Nothing dispatched now. Verify the current tab and target with a fresh look before continuing.\n" + rec.Result, rec.Failed, true
	}
	return rec.Result, rec.Failed, true
}

// journalArgsHash1350 is the stored form of a record's
// arguments (union1350, forkjournal1339 Vega residual):
// lookup needs equality only, so the journal persists a
// SHA-256 of the canonical arguments instead of the verbatim
// text — a login code, password or token in tool arguments
// never lands on disk in either the pending intent or the
// completion record. Records written before this change hold
// verbatim arguments and still match inside the 24h retention
// window.
func journalArgsHash1350(canonicalArgs string) string {
	sum := sha256.Sum256([]byte(canonicalArgs))
	return "sha256:" + hex.EncodeToString(sum[:])
}

func journalArgsMatch1350(stored, canonicalArgs string) bool {
	return stored == canonicalArgs || stored == journalArgsHash1350(canonicalArgs)
}

// journalRedactResult1350 scrubs a result before persist
// (union1350): known secret shapes via security.RedactSecrets
// for every tool, plus — for browser mutations and for
// sensitive-named argument fields on any tool, plus the
// typed-content fields of a browser type/enter_code call —
// echoed in the result (an enter_code/type result must not
// re-persist the code/text it just entered). echo1353: every
// string argument value len>=8, any key, nested, is also
// scrubbed when echoed — a secret under an innocuous key
// (q/query/text/url) must not persist via the echo. Short
// echoes (<8) stay. echo1353 neighbour (Vega FIX-NEEDED
// 1df3d7ec): the browser click label (text on action=click,
// incl. chain steps), a validated expect_origin (scheme://
// host[:port] only — an origin-shaped value carrying a
// path/query canary is NOT exempt) and the action name stay,
// so a completed mutation still replays its real outcome
// (label/origin fidelity, Vega scope acceptance 2).
// Tradeoff stated: a secret deliberately placed as a click
// label would persist if echoed — the label is visible page
// text by construction, and sensitive/typed fields are
// never exempt. Unknown-shape
// secrets present only in the result (not echoed from args)
// remain out of scope; sensitive values <4 chars are an
// accepted residual. Replay returns the redacted text; the
// first run's model already saw the original.
func journalRedactResult1350(tool, canonicalArgs, result string) string {
	result = security.RedactSecrets(result)
	var parsed any
	if json.Unmarshal([]byte(canonicalArgs), &parsed) != nil {
		return result
	}
	isBrowser := permissions.NormalizeToolName(tool) == "browser"
	typedContent := permissions.NormalizeToolName(tool) == "mcp__live__type"
	if isBrowser {
		if m, ok := parsed.(map[string]any); ok {
			switch m["action"] {
			case "type", "enter_code":
				typedContent = true
			}
		}
	}
	var values []string
	mustScrub := map[string]bool{}
	exempt := map[string]bool{}
	plain := map[string]bool{}
	// action is the enclosing browser action map's action, for
	// its direct string fields only (chain steps carry their
	// own); deeper nesting resets it via the slice/map cases.
	var walk func(key string, v any, action string)
	walk = func(key string, v any, action string) {
		switch t := v.(type) {
		case string:
			k := strings.ToLower(key)
			must := len(t) >= 4 && (journalSensitiveKey1350(key) || (typedContent && (k == "text" || k == "value" || k == "code")))
			if must {
				mustScrub[t] = true
			}
			if isBrowser && action != "" && (k == "action" ||
				(k == "expect_origin" && journalValidOrigin1353(t)) ||
				(action == "click" && k == "text")) {
				exempt[t] = true
			} else if len(t) >= 8 {
				// Same value also under a plain key: not exempt.
				plain[t] = true
			}
			if len(t) >= 8 || must {
				values = append(values, t)
			}
		case map[string]any:
			own := ""
			if isBrowser {
				if a, ok := t["action"].(string); ok {
					own = a
				}
			}
			for k, sub := range t {
				walk(k, sub, own)
			}
		case []any:
			for _, sub := range t {
				walk(key, sub, "")
			}
		}
	}
	walk("", parsed, "")
	sort.Slice(values, func(i, j int) bool { return len(values[i]) > len(values[j]) })
	for _, v := range values {
		if exempt[v] && !plain[v] && !mustScrub[v] {
			continue
		}
		result = strings.ReplaceAll(result, v, "[redacted]")
	}
	return result
}

// journalValidOrigin1353 reports whether v is exactly an
// http(s) origin (scheme://host[:port], optional trailing
// slash) — no userinfo, path, query or fragment a canary
// could hide in. Only such expect_origin values are exempt
// from the echo1353 len>=8 scrub.
func journalValidOrigin1353(v string) bool {
	u, err := url.Parse(v)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return false
	}
	origin := u.Scheme + "://" + u.Host
	return v == origin || v == origin+"/"
}

func journalSensitiveKey1350(key string) bool {
	k := strings.ToLower(key)
	for _, frag := range []string{"code", "password", "passwd", "secret", "token", "otp", "pin", "credential", "api_key", "apikey", "auth"} {
		if strings.Contains(k, frag) {
			return true
		}
	}
	return false
}

func (j *ToolJournal) lookupRecordLocked(id TaskIdentity, tool, canonicalArgs string, occurrence int) (toolJournalRecord, bool) {
	var pending toolJournalRecord
	found := false
	for _, rec := range j.byUpdate[id.UpdateID] {
		if rec.ToolName != tool || !journalArgsMatch1350(rec.Arguments, canonicalArgs) || rec.Occurrence != occurrence || !journalRecordMatchesTask(id, rec) {
			continue
		}
		if rec.Pending {
			pending, found = rec, true
			continue
		}
		// Completion supersedes pending; preserve legacy first completion.
		return rec, true
	}
	return pending, found
}

// BeginBrowserEffect records a dispatch intent before any browser
// mutation. The single daemon's journal lock makes the lookup/append
// atomic with respect to concurrent calls. Reload this update strictly:
// the advisory startup loader may skip corrupted or over-limit files,
// but uncertainty must not permit dispatch of an external effect.
func (j *ToolJournal) BeginBrowserEffect(id TaskIdentity, tool, canonicalArgs string, occurrence int) (result string, failed, replayed bool, err error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	path := filepath.Join(j.dir, strconv.FormatInt(id.UpdateID, 10)+".jsonl")
	data, err := readJournalFile(path)
	if err != nil && !os.IsNotExist(err) {
		return "", false, false, err
	}
	if err == nil {
		if len(data) > 0 && data[len(data)-1] != '\n' {
			return "", false, false, fmt.Errorf("core: browser dispatch journal has an incomplete record")
		}
		var records []toolJournalRecord
		for _, line := range strings.Split(string(data), "\n") {
			line = strings.TrimSpace(line)
			if line == "" {
				continue
			}
			var rec toolJournalRecord
			if json.Unmarshal([]byte(line), &rec) != nil || rec.UpdateID != id.UpdateID || rec.ToolName == "" {
				return "", false, false, fmt.Errorf("core: browser dispatch journal contains invalid record")
			}
			records = append(records, rec)
		}
		j.byUpdate[id.UpdateID] = records
	}
	if result, failed, replayed := j.lookupTaskLocked(id, tool, canonicalArgs, occurrence); replayed {
		return result, failed, true, nil
	}
	// One uncertain mutation makes all further mutations in this task
	// unsafe, even when a retry changes arguments or occurrence. Read-
	// only observations remain available for reconciliation.
	for _, rec := range j.byUpdate[id.UpdateID] {
		// Native browser and all Live actions share one task barrier.
		// Switching from click to type must not bypass a pending write.
		if !rec.Pending || !journalRecordMatchesTask(id, rec) {
			continue
		}
		r, ok := j.lookupRecordLocked(id, rec.ToolName, rec.Arguments, rec.Occurrence)
		if ok && r.Pending {
			// The approved handoff only yields to the owner. Keep its
			// own durable intent/replay protection and leave every
			// earlier write pending, including across a restart.
			if permissions.NormalizeToolName(tool) == "mcp__live__handoff" && permissions.NormalizeToolName(rec.ToolName) != "mcp__live__handoff" {
				continue
			}
			return unknownBrowserEffect, true, true, nil
		}
	}
	// union1350: hashed arguments — the pending intent is
	// written pre-dispatch, so verbatim args would persist a
	// code/password even if the process dies before the result.
	rec := toolJournalRecord{UpdateID: id.UpdateID, Occurrence: occurrence, ToolName: tool, Arguments: journalArgsHash1350(canonicalArgs), Pending: true, Failed: true, Result: unknownBrowserEffect, RecordedAt: time.Now()}
	if id.Valid() {
		rec.Surface, rec.ChatID, rec.SenderID = id.Surface, id.ChatID, id.SenderID
	}
	if err := j.appendRecordLocked(rec); err != nil {
		return "", false, false, err
	}
	// Sync the directory entry too, before the first dispatch. This is
	// required when the update journal was newly created.
	d, err := os.Open(j.dir)
	if err != nil {
		return "", false, false, err
	}
	syncErr := d.Sync()
	closeErr := d.Close()
	if syncErr != nil {
		return "", false, false, syncErr
	}
	if closeErr != nil {
		return "", false, false, closeErr
	}
	return "", false, false, nil
}

// Record durably appends one completed tool call to update id's
// file (Sync before returning) and indexes it. The caller must
// pass the same canonical arguments and occurrence index it
// looked up with, so a later Lookup finds exactly this record.
func (j *ToolJournal) Record(updateID int64, tool, canonicalArgs, result string, occurrence int, failed bool) error {
	return j.RecordTask(TaskIdentity{UpdateID: updateID}, tool, canonicalArgs, result, occurrence, failed)
}

// RecordTask is Record stamped with the recording task's identity
// (taskid859), so a later LookupTask can refuse cross-task
// replay. An invalid identity records unstamped, exactly as the
// legacy Record always did.
func (j *ToolJournal) RecordTask(id TaskIdentity, tool, canonicalArgs, result string, occurrence int, failed bool) error {
	if liveObservation(tool) {
		return nil
	}
	updateID := id.UpdateID
	// union1350: hashed arguments + redacted result (see
	// journalArgsHash1350 / journalRedactResult1350).
	rec := toolJournalRecord{
		UpdateID:   updateID,
		Occurrence: occurrence,
		ToolName:   tool,
		Arguments:  journalArgsHash1350(canonicalArgs),
		Result:     journalRedactResult1350(tool, canonicalArgs, result),
		Failed:     failed,
		RecordedAt: time.Now(),
	}
	if id.Valid() {
		rec.Surface, rec.ChatID, rec.SenderID = id.Surface, id.ChatID, id.SenderID
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.appendRecordLocked(rec)
}

func (j *ToolJournal) appendRecordLocked(rec toolJournalRecord) error {
	updateID := rec.UpdateID
	line, err := json.Marshal(rec)
	if err != nil {
		return fmt.Errorf("core: tool journal: encode record: %w", err)
	}
	// jrndir1305 saver leg, union forkjournal1339: guard lives in
	// appendRecordLocked (callers RecordTask/BeginBrowserEffect hold
	// j.mu) so a dir swapped for a symlink redirects neither a
	// completion nor a browser-effect intent append (or the prune
	// below) into the link target. RecordTask stays fail-open at
	// its caller; BeginBrowserEffect fails closed on this error.
	if err := refuseSymlinkJournalDir(j.dir); err != nil {
		return err
	}
	if time.Since(j.lastPrune) > journalPruneInterval {
		j.prune(time.Now())
		j.lastPrune = time.Now()
	}
	path := filepath.Join(j.dir, strconv.FormatInt(updateID, 10)+".jsonl")
	// statecap21 r270: write side matches readJournalFile — a FIFO
	// at <updateID>.jsonl blocked this O_WRONLY open forever under
	// j.mu; a symlink redirected the append. Refuse non-regular.
	f, err := filelock.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND|filelock.Nonblock|filelock.NoFollow, 0o600)
	if err != nil {
		return fmt.Errorf("core: tool journal: open %s: %w", path, err)
	}
	if fi, serr := f.Stat(); serr != nil || !fi.Mode().IsRegular() {
		_ = f.Close()
		if serr != nil {
			return fmt.Errorf("core: tool journal: stat %s: %w", path, serr)
		}
		return fmt.Errorf("core: tool journal %q is not a regular file; refusing to record", path)
	}
	if _, err := f.Write(append(line, '\n')); err != nil {
		_ = f.Close()
		return fmt.Errorf("core: tool journal: write %s: %w", path, err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return fmt.Errorf("core: tool journal: sync %s: %w", path, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("core: tool journal: close %s: %w", path, err)
	}
	j.byUpdate[updateID] = append(j.byUpdate[updateID], rec)
	return nil
}

// Records returns a copy of the recorded calls for update id, in
// record order. It is for tests and diagnostics.
func (j *ToolJournal) Records(updateID int64) []toolJournalRecord {
	j.mu.RLock()
	defer j.mu.RUnlock()
	out := append([]toolJournalRecord(nil), j.byUpdate[updateID]...)
	return out
}

// Dir returns the journal's directory. It is for tests.
func (j *ToolJournal) Dir() string { return j.dir }

// CanonicalToolArguments canonicalises a tool call's JSON
// argument string for journal keying: parsed and re-marshalled
// (encoding/json sorts object keys), so {"b":1,"a":2} and
// {"a":2,"b":1} key identically. Unparseable or non-object
// arguments key on their trimmed raw text — parseToolArguments
// rejects those before the journal is ever consulted, so the
// fallback is unreachable in production, only defensive.
//
// F32: numbers decode with UseNumber and normalise exactly
// (canonicalJSONNumberF32), never through float64 —
// 9007199254740992 and 9007199254740993 are distinct calls
// and must not replay or repeat-match each other, while
// spellings of one value (1, 1.0, 10e-1) stay one call. Only
// a single complete JSON value canonicalises; trailing data
// keys on the raw text, never as the first value alone. This
// is the one canonicaliser behind the journal key
// (agent_tools.go journalArg), the toolbudget fail/dedup keys
// and the semantic-field keys (repeat1182.go), so every
// comparison agrees.
func CanonicalToolArguments(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "{}"
	}
	dec := json.NewDecoder(strings.NewReader(trimmed))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return trimmed
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return trimmed
	}
	m, ok := v.(map[string]any)
	if !ok {
		return trimmed
	}
	b, err := json.Marshal(normalizeJSONNumbersF32(m))
	if err != nil {
		return trimmed
	}
	return string(b)
}

// normalizeJSONNumbersF32 rewrites every json.Number in a
// decoded value to its exact canonical literal, recursively.
func normalizeJSONNumbersF32(v any) any {
	switch t := v.(type) {
	case json.Number:
		return json.RawMessage(canonicalJSONNumberF32(string(t)))
	case map[string]any:
		for k, sub := range t {
			t[k] = normalizeJSONNumbersF32(sub)
		}
		return t
	case []any:
		for i, sub := range t {
			t[i] = normalizeJSONNumbersF32(sub)
		}
		return t
	default:
		return v
	}
}

// canonicalJSONNumberF32 returns the exact canonical literal
// for one JSON number: the value is digits × 10^exp with
// leading/trailing zeros stripped, emitted in plain decimal
// when short and in scientific form otherwise. The emission
// is a deterministic function of the exact value, so equal
// values (1, 1.0, 1e0, -0, 0) share one literal and distinct
// values never collide — at any magnitude, with output length
// bounded by the input length (1e1000000 stays scientific, it
// does not expand). The exponent is a big.Int: a literal like
// 1e99999999999999999999 must stay distinct from its neighbour
// and equal to 10e99999999999999999998.
func canonicalJSONNumberF32(lit string) string {
	s := lit
	neg := false
	if strings.HasPrefix(s, "-") {
		neg, s = true, s[1:]
	}
	exp := new(big.Int)
	if i := strings.IndexAny(s, "eE"); i >= 0 {
		if _, ok := exp.SetString(s[i+1:], 10); !ok {
			return lit // unreachable: decoder validated the literal
		}
		s = s[:i]
	}
	intPart, fracPart := s, ""
	if i := strings.IndexByte(s, '.'); i >= 0 {
		intPart, fracPart = s[:i], s[i+1:]
	}
	digits := strings.TrimLeft(intPart+fracPart, "0")
	if digits == "" {
		return "0"
	}
	// value = digits × 10^exp, with the fraction folded in.
	exp.Sub(exp, big.NewInt(int64(len(fracPart))))
	trimmed := strings.TrimRight(digits, "0")
	exp.Add(exp, big.NewInt(int64(len(digits)-len(trimmed))))
	digits = trimmed
	sign := ""
	if neg {
		sign = "-"
	}
	// pos = digits before the decimal point in plain form.
	if exp.IsInt64() {
		if e := exp.Int64(); e >= -int64(len(digits))-6 && e <= 64 {
			pos := len(digits) + int(e)
			switch {
			case e >= 0:
				return sign + digits + strings.Repeat("0", int(e))
			case pos > 0:
				return sign + digits[:pos] + "." + digits[pos:]
			default:
				return sign + "0." + strings.Repeat("0", -pos) + digits
			}
		}
	}
	// Scientific: d[.ddd]e<pos-1>, exact at any magnitude.
	sciExp := new(big.Int).Add(exp, big.NewInt(int64(len(digits)-1)))
	mant := digits[:1]
	if len(digits) > 1 {
		mant += "." + digits[1:]
	}
	return sign + mant + "e" + sciExp.String()
}

// updateIDKey is the context key for the Telegram update id of
// the turn in flight. It lives in core (not messaging) so the
// agent loop can read it without an import cycle: messaging
// already imports core, core must never import messaging.
type updateIDKey struct{}

// WithUpdateID carries the Telegram update id of the turn in
// flight on ctx. PollStream sets it before invoking the turn
// handler; any other entrypoint leaves it unset (0).
func WithUpdateID(ctx context.Context, id int64) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, updateIDKey{}, id)
}

// UpdateIDFromContext reads the Telegram update id carried by
// ctx, or 0 when ctx carries none (CLI turns, tests, subagent
// child turns — see newSubagentExecutor, which clears it).
func UpdateIDFromContext(ctx context.Context) int64 {
	if ctx == nil {
		return 0
	}
	id, _ := ctx.Value(updateIDKey{}).(int64)
	return id
}
