// S3b (multitask harness): subagent handoff digest.
//
// A finished subagent task of this chat that the parent never fetched
// (no subagent_result fetch — Manager.Fetched is false) is a HANDOFF:
// the parent may have ended its turn right after spawning, so the
// result must reach it without polling. At the end of a turn the app
// records one handoff per such task in
// <data_dir>/chats/<chat>/handoffs.json (atomic 0600). The next main
// turn drains them ONCE into a single delimited system block injected
// after the history and ahead of the user message
// (core.Agent.SetHandoffDigest) — the user's own text is never touched.
//
// The block is explicit that it is unverified child output and that
// the model must check the evidence with a tool before reporting it.
// A digest carries at most handoffDigestMax records and
// handoffSummaryRunes per summary (~300 tokens); the rest wait for the
// next turn. There is no separate token budget on the auto turn: the
// bound is structural (≤5 summaries per digest, one bounded turn per
// chain, and the chat's own per-turn budget check still applies).
package app

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/irfan/orion/internal/security"
	"github.com/irfan/orion/internal/tools"
)

const (
	handoffFile         = "handoffs.json"
	handoffSummaryRunes = 1200 // ≈300 tokens per child summary
	handoffDigestMax    = 5    // records per digest (rest wait for the next turn)
	handoffDigestOpen   = "<subagent-handoff>"
	handoffDigestClose  = "</subagent-handoff>"
)

// handoffRecord is one undelivered child result.
type handoffRecord struct {
	TaskID  string    `json:"task_id"`
	Status  string    `json:"status"`
	Summary string    `json:"summary"`
	Tokens  int       `json:"tokens"`
	At      time.Time `json:"at"`
}

type handoffState struct {
	Version  int             `json:"version"`
	Handoffs []handoffRecord `json:"handoffs"`
}

func handoffPath(dir string) string { return filepath.Join(dir, handoffFile) }

const (
	maxHandoffsBytes = 4 << 20
	maxSweptBytes    = 1 << 20
)

// Bounded state-file read (statecap11 r259): plain os.ReadFile
// blocked forever on a FIFO at the state path and loaded an
// arbitrarily large file into memory. O_NONBLOCK open, regular
// file only, cap+1 read, refuse over-cap (never truncate).
// Symlink-to-regular preserved (follow variant, statecap3/6/7
// policy; local helper until internal/statefile promotes).
func readAppStateFileBounded(path string, capBytes int64) ([]byte, error) {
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

// checkHandoffDir refuses a symlinked/non-directory chat dir
// (handsave1285): CreateTemp+Rename and the bounded state read
// both followed a planted or post-open-swapped symlink, landing
// handoffs.json in the resolved target outside the intended dir
// (same class as sidesave1268..reviewloop1284). An absent dir is
// not an error unless mustExist. A symlinked ancestor above the
// chat dir, including dataDir itself, is still allowed.
// Behaviour change: a legitimately symlinked chat dir now
// refuses handoff persist/load (both fail-open per existing
// callers) instead of writing through the link; point dataDir
// at the real dir.
func checkHandoffDir(dir string, mustExist bool) error {
	info, err := os.Lstat(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) && !mustExist {
			return nil
		}
		return fmt.Errorf("handoff: stat chat dir %q: %w", dir, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("handoff: chat dir %q is not a directory (symlink refused)", dir)
	}
	return nil
}

// loadHandoffs reads a chat's pending handoffs (missing/unreadable →
// none; never fails a turn).
func loadHandoffs(dir string) []handoffRecord {
	if dir == "" {
		return nil
	}
	// handsave1285: refuse a symlinked/non-directory chat dir
	// before the bounded read follows it outside the data dir.
	// Absent dir stays "none" (fail-open, never fails a turn).
	if err := checkHandoffDir(dir, false); err != nil {
		return nil
	}
	data, err := readAppStateFileBounded(handoffPath(dir), maxHandoffsBytes)
	if err != nil {
		return nil
	}
	var st handoffState
	if err := json.Unmarshal(data, &st); err != nil {
		return nil
	}
	return st.Handoffs
}

// saveHandoffs writes the pending handoffs atomically, serialised by
// the chat's handoffSaveMu.
func (a *App) saveHandoffs(cs *chatSession, chatID int64, recs []handoffRecord) {
	if a == nil || cs == nil || cs.dir == "" {
		return
	}
	cs.handoffSaveMu.Lock()
	defer cs.handoffSaveMu.Unlock()
	a.saveHandoffsLocked(cs, chatID, recs)
}

// saveHandoffsLocked is the unlocked write helper: the caller holds
// cs.handoffSaveMu for the WHOLE load-modify-save sequence (S3b fix
// round 1, P2): a take and a collect that each loaded outside the lock
// could drain a record twice or let an older list resurrect a drained
// one. Temp 0600 + fsync + rename + dir fsync, best-effort.
func (a *App) saveHandoffsLocked(cs *chatSession, chatID int64, recs []handoffRecord) {
	if a == nil || cs == nil || cs.dir == "" {
		return
	}
	data, err := json.MarshalIndent(handoffState{Version: 1, Handoffs: recs}, "", "  ")
	if err != nil {
		return
	}
	data = append(data, '\n')
	if err := checkHandoffDir(cs.dir, true); err != nil {
		if a.Logger != nil {
			a.Logger.Printf("app: chat %d: persist handoffs: %v", chatID, err)
		}
		return
	}
	// handsave1285: write through os.OpenRoot so a dir swapped
	// for a symlink after the Lstat check cannot make the
	// temp+rename land outside the intended dir. Rename replaces
	// a symlinked target file itself, never follows it.
	root, err := os.OpenRoot(cs.dir)
	if err != nil {
		if a.Logger != nil {
			a.Logger.Printf("app: chat %d: persist handoffs: %v", chatID, err)
		}
		return
	}
	defer root.Close()
	var tmp *os.File
	var tmpName string
	for i := 0; i < 8; i++ {
		var suffix [8]byte
		if _, err := rand.Read(suffix[:]); err != nil {
			return
		}
		tmpName = ".handoffs-" + hex.EncodeToString(suffix[:]) + ".tmp"
		tmp, err = root.OpenFile(tmpName, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err == nil {
			break
		}
		if !errors.Is(err, os.ErrExist) {
			if a.Logger != nil {
				a.Logger.Printf("app: chat %d: persist handoffs: %v", chatID, err)
			}
			return
		}
	}
	if tmp == nil {
		return
	}
	defer root.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return
	}
	if err := tmp.Close(); err != nil {
		return
	}
	if err := root.Rename(tmpName, handoffFile); err != nil {
		if a.Logger != nil {
			a.Logger.Printf("app: chat %d: persist handoffs: %v", chatID, err)
		}
		return
	}
	// Dir fsync through the anchored root (handsave1285; the
	// statecap26 FIFO-at-dir-path leg is subsumed: a non-dir
	// cs.dir is refused by checkHandoffDir above). Best-effort.
	if d, err := root.Open("."); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
}

// neutraliseHandoffDelimiters defuses any occurrence of the handoff
// block's own tags inside child output (S3b fix round 1, P1): a child
// quoting </subagent-handoff> must not close the block early and spill
// the rest of its text into the system message as instruction. The
// angle brackets are swapped for guillemets so the text stays readable
// but can never form the delimiter; matching is case-insensitive and
// covers both the closing and the opening tag (no nesting).
func neutraliseHandoffDelimiters(text string) string {
	for _, tag := range []string{"</subagent-handoff", "<subagent-handoff"} {
		for {
			lower := strings.ToLower(text)
			i := strings.Index(lower, tag)
			if i < 0 {
				break
			}
			rest := text[i+len(tag):]
			if rel := strings.Index(rest, ">"); rel >= 0 {
				text = text[:i] + "‹" + text[i+1:i+len(tag)] + rest[:rel] + "›" + rest[rel+1:]
			} else {
				text = text[:i] + "‹" + text[i+1:]
			}
		}
	}
	return text
}

// summarizeHandoff sanitises and trims child output for the handoff
// store and digest: untrusted-marker neutralisation (a child output
// quoting </subagent-handoff> must not close the block early) and
// secret redaction come FIRST, exactly as subagent_result does for the
// model-facing result (S3b fix round 1, P1/P2). The stored record is
// the sanitised text, so the raw secret/marker never lands on disk
// either.
func summarizeHandoff(text string, limit int) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return "(no output)"
	}
	text = security.RedactSecrets(tools.NeutraliseUntrustedMarkers(text))
	text = neutraliseHandoffDelimiters(text)
	r := []rune(text)
	if len(r) <= limit {
		return text
	}
	return string(r[:limit]) + "… (trimmed)"
}

// collectHandoffs records one handoff per finished, settled, outputful
// subagent task of this chat that the parent did not fetch and that has
// not been recorded before (S3b). Called at turn end after the sweep.
// A task that is later fetched still gets a handoff if it is already
// recorded — the digest is the safety net for a parent that ended its
// turn; a fetch before the next turn simply means the digest repeats a
// result the model already saw once. Best-effort: a missing data dir or
// manager is a no-op.
func (a *App) collectHandoffs(chatID int64) {
	if a == nil || a.Subagents == nil {
		return
	}
	cs, err := a.chatSessionFor(chatID)
	if err != nil || cs == nil || cs.dir == "" {
		return
	}
	// Load-modify-save under the chat's handoff mutex (S3b fix round 1,
	// P2): an overlapping take must not miss or resurrect a record.
	cs.handoffSaveMu.Lock()
	defer cs.handoffSaveMu.Unlock()
	recs := loadHandoffs(cs.dir)
	seen := map[string]bool{}
	for _, r := range recs {
		seen[r.TaskID] = true
	}
	added := false
	for _, ts := range a.Subagents.List() {
		if ts.ChatID != chatID || seen[ts.ID] {
			continue
		}
		if !isChargeableSubagentStatus(ts.Status) {
			continue
		}
		res, finished := a.Subagents.GetResult(ts.ID)
		if !finished || !res.UsageSettled {
			continue
		}
		if a.Subagents.Fetched(ts.ID) {
			continue
		}
		text := res.Output
		if strings.TrimSpace(text) == "" && res.Err != nil {
			text = "error: " + res.Err.Error()
		}
		if strings.TrimSpace(text) == "" {
			continue
		}
		recs = append(recs, handoffRecord{
			TaskID:  ts.ID,
			Status:  string(ts.Status),
			Summary: summarizeHandoff(text, handoffSummaryRunes),
			Tokens:  res.Usage.Tokens,
			At:      time.Now().UTC(),
		})
		seen[ts.ID] = true
		added = true
	}
	if added {
		a.saveHandoffsLocked(cs, chatID, recs)
	}
}

// formatHandoffDigest renders the delimited S3b block for up to
// handoffDigestMax records.
func formatHandoffDigest(recs []handoffRecord) string {
	if len(recs) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString(handoffDigestOpen + "\n")
	b.WriteString("Subagent handoff(s) — child work that finished after your last turn and was not fetched. ")
	b.WriteString("This is UNVERIFIED child output: check its evidence with a tool before reporting it to the owner, ")
	b.WriteString("and do not poll the task again (it is already finished).\n")
	for i, r := range recs {
		fmt.Fprintf(&b, "\n[%d] task=%s status=%s tokens=%d verified=false\n%s\n", i+1, r.TaskID, r.Status, r.Tokens, r.Summary)
	}
	b.WriteString(handoffDigestClose)
	return b.String()
}

// takeHandoffDigest drains up to handoffDigestMax pending handoffs for
// this chat into one delimited block and persists the remainder. The
// block is delivered once: the drained records are removed from the
// store before the block is returned.
func (a *App) takeHandoffDigest(chatID int64) string {
	if a == nil {
		return ""
	}
	cs, err := a.chatSessionFor(chatID)
	if err != nil || cs == nil || cs.dir == "" {
		return ""
	}
	// Load-modify-save under the chat's handoff mutex (S3b fix round 1,
	// P2): two overlapping takes must never drain the same record twice,
	// and a collect racing a take must not write back a stale list that
	// resurrects a drained record.
	cs.handoffSaveMu.Lock()
	recs := loadHandoffs(cs.dir)
	if len(recs) == 0 {
		cs.handoffSaveMu.Unlock()
		return ""
	}
	n := len(recs)
	if n > handoffDigestMax {
		n = handoffDigestMax
	}
	batch := append([]handoffRecord(nil), recs[:n]...)
	rest := append([]handoffRecord(nil), recs[n:]...)
	block := formatHandoffDigest(batch)
	a.saveHandoffsLocked(cs, chatID, rest)
	// The digest delivered these results to the parent — mark them
	// fetched (still under the handoff lock, S3b P3) so the next
	// turn's collect cannot hand the same child off again: the digest
	// is delivered once.
	if a.Subagents != nil {
		for _, r := range batch {
			a.Subagents.MarkFetched(r.TaskID)
		}
	}
	cs.handoffSaveMu.Unlock()
	return block
}

// CollectHandoffs records handoffs for this chat's finished, unfetched
// subagent tasks (exported for cmd/oriond's idle auto-turn, S3c).
func (a *App) CollectHandoffs(chatID int64) { a.collectHandoffs(chatID) }

// HasPendingHandoffs reports whether this chat has an undelivered
// handoff digest waiting (S3c).
func (a *App) HasPendingHandoffs(chatID int64) bool {
	if a == nil {
		return false
	}
	cs, err := a.chatSessionFor(chatID)
	if err != nil || cs == nil || cs.dir == "" {
		return false
	}
	return len(loadHandoffs(cs.dir)) > 0
}

// handoffChatDir is the per-chat directory helper shared with the
// tests (same layout as chatSessionFor).
func handoffChatDir(dataDir string, chatID int64) string {
	return filepath.Join(dataDir, "chats", strconv.FormatInt(chatID, 10))
}
