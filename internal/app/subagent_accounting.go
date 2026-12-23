// Subagent accounting persistence (multitask S3, F-09 class).
//
// The per-chat subagent sweep (sweepFinishedSubagents, F-A5-7) is
// exactly-once within one process through the in-memory
// chatSession.sweptSubagents set. That set did not survive a restart:
// the subagent Manager reloads finished tasks from its own snapshot
// (with their persisted charged flag), the app's swept set came back
// empty, and every reloaded task was charged to the chat's budget
// again on the next turn — the measured multi-count after restarts.
//
// The fix persists the swept set per chat
// (<data_dir>/chats/<chat>/subagent-swept.json, atomic 0600 + dir
// fsync) in INSERTION ORDER (newest kept at the cap, never a random
// map subset — the Manager reloads only its newest 200 finished tasks,
// so the persisted tail must always cover that) and reloads it when the
// chat session is built, so a task the sweep already charged stays
// charged across a daemon restart.
//
// Deliberately NOT used as the sweep guard: the Manager's charged
// flag. A fetch marks the task charged too (MarkCharged), yet the
// chat-budget sweep still owes that task's tokens — the two chargers
// write separate buckets and the mid-turn check reads the fetched
// task as pending (pinned by TestW3MidTurnCheckSeesFetchedSubagentSpend,
// F-A6-P2-6). Honouring the flag in the sweep would silently drop
// fetched spend from the chat budget and break that test.
//
// Every charge that is actually recorded gets ONE ledger line in
// <data_dir>/chats/<chat>/subagent-ledger.jsonl (chat_id, task_id,
// tokens, at) — the auditable "charged once" record.
package app

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

const (
	subagentSweptFile  = "subagent-swept.json"
	subagentLedgerFile = "subagent-ledger.jsonl"
	// subagentSweptCap bounds the persisted id list so the file cannot
	// grow without limit across a long-lived chat.
	subagentSweptCap = 500
)

type sweptSubagentState struct {
	Version int      `json:"version"`
	TaskIDs []string `json:"task_ids"`
}

// subagentLedgerEntry is one charged-once record.
type subagentLedgerEntry struct {
	At     time.Time `json:"at"`
	ChatID int64     `json:"chat_id"`
	TaskID string    `json:"task_id"`
	Tokens int       `json:"tokens"`
}

// checkSubagentDir refuses a symlinked/non-directory chat dir
// (subsave1286): CreateTemp+Rename, the bounded state read and
// the ledger append all followed a planted or post-open-swapped
// symlink, landing subagent-swept.json + subagent-ledger.jsonl
// in the resolved target outside the intended dir (same class
// as sidesave1268..handsave1285). An absent dir is not an error
// unless mustExist. A symlinked ancestor above the chat dir,
// including dataDir itself, is still allowed. Behaviour change:
// a legitimately symlinked chat dir now refuses swept
// persist/load/ledger (all fail-open per existing callers)
// instead of writing through the link; point dataDir at the
// real dir.
func checkSubagentDir(dir string, mustExist bool) error {
	// Clean strips a trailing slash that would make Lstat
	// follow the final symlink instead of reporting it.
	info, err := os.Lstat(filepath.Clean(dir))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) && !mustExist {
			return nil
		}
		return fmt.Errorf("subagent accounting: stat chat dir %q: %w", dir, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("subagent accounting: chat dir %q is not a directory (symlink refused)", dir)
	}
	return nil
}

// loadSweptSubagents reads a chat's persisted swept set, in file order
// (the insertion order it was written in). A missing file is a first
// run (silent); an unreadable or corrupt file is logged by the caller
// and reads as empty (the in-memory guard still applies) — never silent.
func loadSweptSubagents(dir string) (map[string]bool, []string, error) {
	out := map[string]bool{}
	var order []string
	if dir == "" {
		return out, order, nil
	}
	// subsave1286: refuse a symlinked/non-directory chat dir
	// before the bounded read follows it outside the data dir.
	// Absent dir stays first-run empty; refusal returns an
	// error the caller logs loudly (never silent empty).
	if err := checkSubagentDir(dir, false); err != nil {
		return out, order, err
	}
	path := filepath.Join(dir, subagentSweptFile)
	data, err := readAppStateFileBounded(path, maxSweptBytes)
	if err != nil {
		if os.IsNotExist(err) {
			return out, order, nil
		}
		return out, order, fmt.Errorf("read %s: %w", path, err)
	}
	var st sweptSubagentState
	if err := json.Unmarshal(data, &st); err != nil {
		return out, order, fmt.Errorf("corrupt %s: %w", path, err)
	}
	for _, id := range st.TaskIDs {
		if id == "" || out[id] {
			continue
		}
		out[id] = true
		order = append(order, id)
	}
	return out, order, nil
}

// saveSweptSubagents persists the chat's swept set (atomic temp-0600 +
// rename + dir fsync). Best-effort: a write failure is logged, never
// fails the turn — the in-memory guard still prevents a double charge
// in this process.
func (a *App) saveSweptSubagents(cs *chatSession, chatID int64) {
	if a == nil || cs == nil || cs.dir == "" {
		return
	}
	// The whole snapshot → write → rename sequence is serialised under
	// this chat's save mutex (S3a fix round 2): the snapshot is taken
	// INSIDE the lock, so the last rename always carries the newest
	// swept list — a slower sweep can no longer overwrite a newer one
	// with an older snapshot.
	cs.sweepSaveMu.Lock()
	defer cs.sweepSaveMu.Unlock()
	a.chatsMu.Lock()
	ids := append([]string(nil), cs.sweptOrder...)
	a.chatsMu.Unlock()
	if len(ids) > subagentSweptCap {
		// Keep the NEWEST ids (insertion order), so the persisted tail
		// always covers the Manager's reloadable snapshot (its newest
		// 200 finished tasks) with margin.
		ids = ids[len(ids)-subagentSweptCap:]
	}
	data, err := json.MarshalIndent(sweptSubagentState{Version: 1, TaskIDs: ids}, "", "  ")
	if err != nil {
		return
	}
	data = append(data, '\n')
	if err := checkSubagentDir(cs.dir, true); err != nil {
		if a.Logger != nil {
			a.Logger.Printf("app: chat %d: persist swept subagents: %v", chatID, err)
		}
		return
	}
	// subsave1286: write through os.OpenRoot so a dir swapped
	// for a symlink after the Lstat check cannot make the
	// temp+rename land outside the intended dir. Rename
	// replaces a symlinked target file itself, never follows it.
	root, err := os.OpenRoot(cs.dir)
	if err != nil {
		if a.Logger != nil {
			a.Logger.Printf("app: chat %d: persist swept subagents: %v", chatID, err)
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
		tmpName = ".swept-" + hex.EncodeToString(suffix[:]) + ".tmp"
		tmp, err = root.OpenFile(tmpName, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err == nil {
			break
		}
		if !errors.Is(err, os.ErrExist) {
			if a.Logger != nil {
				a.Logger.Printf("app: chat %d: persist swept subagents: %v", chatID, err)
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
	if err := root.Rename(tmpName, subagentSweptFile); err != nil {
		if a.Logger != nil {
			a.Logger.Printf("app: chat %d: persist swept subagents: %v", chatID, err)
		}
		return
	}
	// Dir fsync through the anchored root (subsave1286; the
	// statecap26 FIFO-at-dir-path leg is subsumed: a non-dir
	// cs.dir is refused by checkSubagentDir above). The rename
	// is durable only once the directory entry is. Best-effort.
	if d, err := root.Open("."); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
}

// appendSubagentLedger writes ONE charge record for a task whose sweep
// charge was just recorded (F-09: a ledger entry (run_id/task, tokens,
// chat) is written once). Append-only JSONL; best-effort (a failure is
// logged, the charge already happened).
func (a *App) appendSubagentLedger(cs *chatSession, chatID int64, taskID string, tokens int) {
	if a == nil || cs == nil || cs.dir == "" {
		return
	}
	line, err := json.Marshal(subagentLedgerEntry{At: time.Now().UTC(), ChatID: chatID, TaskID: taskID, Tokens: tokens})
	if err != nil {
		return
	}
	line = append(line, '\n')
	// subsave1286: refuse a symlinked/non-directory chat dir
	// and append through os.OpenRoot so a post-check swap
	// cannot redirect the ledger outside the intended dir.
	// Absent dir keeps today's logged open-failure leg.
	if err := checkSubagentDir(cs.dir, true); err != nil {
		if a.Logger != nil {
			a.Logger.Printf("app: chat %d: subagent ledger: %v", chatID, err)
		}
		return
	}
	root, err := os.OpenRoot(cs.dir)
	if err != nil {
		if a.Logger != nil {
			a.Logger.Printf("app: chat %d: subagent ledger: %v", chatID, err)
		}
		return
	}
	defer root.Close()
	// statecap21 r270: O_NONBLOCK|O_NOFOLLOW + regular-only refuse —
	// a FIFO at the ledger path blocked this O_WRONLY open forever
	// (no reader), a symlink redirected the append. Refusal lands
	// in the same logged best-effort leg as an open failure.
	f, err := root.OpenFile(subagentLedgerFile, os.O_CREATE|os.O_WRONLY|os.O_APPEND|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0o600)
	if err == nil {
		if fi, serr := f.Stat(); serr != nil || !fi.Mode().IsRegular() {
			_ = f.Close()
			if serr != nil {
				err = serr
			} else {
				err = fmt.Errorf("ledger is not a regular file; refusing to append")
			}
		}
	}
	if err != nil {
		if a.Logger != nil {
			a.Logger.Printf("app: chat %d: subagent ledger: %v", chatID, err)
		}
		return
	}
	defer f.Close()
	if _, err := f.Write(line); err != nil && a.Logger != nil {
		a.Logger.Printf("app: chat %d: subagent ledger write: %v", chatID, err)
	}
}
