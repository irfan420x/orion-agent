// S9-5 (Atlas helper): durable detached-turn jobs.
//
// A detached turn's update is confirmed once the surface handler
// returns (S9-1), so without a durable record a daemon crash
// mid-turn would lose it silently. Before the detach ack, the
// turn is recorded under <dataDir>/chats/<chat>/turnjobs.json
// (atomic 0600 write). On PollStream start, leftover jobs are
// recovered: a job with a stored result is redelivered once; a
// still-running job is honestly reported interrupted with its
// last checkpoint. Records are removed after delivery/report,
// so recovery never repeats.
package messaging

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

type turnJob struct {
	UpdateID  int64     `json:"update_id"`
	ChatID    int64     `json:"chat_id"`
	Text      string    `json:"text"`
	StartedAt time.Time `json:"started_at"`
	Step      int       `json:"step,omitempty"`
	Tool      string    `json:"tool,omitempty"`
	Result    string    `json:"result,omitempty"`
	Done      bool      `json:"done,omitempty"`
}

var turnJobMu sync.Mutex

func turnJobPath(dataDir string, chatID int64) string {
	return filepath.Join(dataDir, "chats", strconv.FormatInt(chatID, 10), "turnjobs.json")
}

const maxTurnJobsBytes = 8 << 20

// Bounded state-file read (statecap11 r259): plain os.ReadFile
// blocked forever on a FIFO at the state path and loaded an
// arbitrarily large file into memory. O_NONBLOCK open, regular
// file only, cap+1 read, refuse over-cap (never truncate).
// turnjobload1319: the load leg now matches the turnjob1269
// save leg — a planted symlink at chats/, the chat dir, or
// turnjobs.json itself loaded outside state that recovery
// redelivers to the chat. Lstat-refuse symlinked/non-directory
// chats//chat dir and symlinked/non-regular final file
// (supersedes the statecap symlink-to-regular follow policy
// for this file; dataDir ancestor symlink preserved), then
// open contained via os.OpenRoot so a post-check swap cannot
// escape either. Absent dir/file keeps the old error, which
// loadTurnJobs maps to nil.
func readTurnJobsFileBounded(path string, capBytes int64) ([]byte, error) {
	dir := filepath.Dir(path)
	for _, d := range []string{filepath.Dir(dir), dir} {
		info, err := os.Lstat(d)
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			return nil, fmt.Errorf("turn job dir %q is not a directory; refusing to load", d)
		}
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("state file %q is not a regular file; refusing to load", path)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	f, err := root.OpenFile(filepath.Base(path), os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err = f.Stat()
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

func loadTurnJobs(path string) []turnJob {
	data, err := readTurnJobsFileBounded(path, maxTurnJobsBytes)
	if err != nil {
		return nil
	}
	var jobs []turnJob
	if json.Unmarshal(data, &jobs) != nil {
		return nil
	}
	return jobs
}

func saveTurnJobs(path string, jobs []turnJob) error {
	if len(jobs) == 0 {
		// turnjobload1319: plain os.Remove followed a planted
		// symlinked chats//chat dir and deleted turnjobs.json
		// inside the outside target. Refuse symlinked/non-dir
		// dirs loudly (callers ignore it — fail-open, record
		// stays), remove contained via os.OpenRoot. A symlinked
		// final file is unlinked itself, never followed.
		// Absent dir/file stays nil.
		dir := filepath.Dir(path)
		for _, d := range []string{filepath.Dir(dir), dir} {
			info, err := os.Lstat(d)
			if err != nil {
				if os.IsNotExist(err) {
					return nil
				}
				return err
			}
			if !info.IsDir() {
				return fmt.Errorf("turn job dir %q is not a directory; refusing to remove", d)
			}
		}
		root, err := os.OpenRoot(dir)
		if err != nil {
			return err
		}
		defer root.Close()
		err = root.Remove(filepath.Base(path))
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	dir := filepath.Dir(path)
	// turnjob1269: a planted symlink at chats/ or chats/<chatID>
	// made MkdirAll no-op (or create inside the target) and
	// CreateTemp+rename land turnjobs.json outside the intended
	// dir. Refuse a symlinked or non-directory chats/ or chat dir
	// (callers already ignore this error — fail-open; dataDir
	// itself may stay a legit symlink, containment starts at
	// chats/), then write through os.OpenRoot so a post-check
	// swap cannot escape either. Rename replaces a symlinked
	// target file itself, never follows it.
	for _, d := range []string{filepath.Dir(dir), dir} {
		if info, err := os.Lstat(d); err == nil && !info.IsDir() {
			return fmt.Errorf("turn job dir %q is not a directory; refusing to save", d)
		}
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	for _, d := range []string{filepath.Dir(dir), dir} {
		if info, err := os.Lstat(d); err != nil || !info.IsDir() {
			return fmt.Errorf("turn job dir %q is not a directory; refusing to save", d)
		}
	}
	data, err := json.Marshal(jobs)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	var tmp *os.File
	var name string
	for i := 0; i < 8; i++ {
		var suffix [8]byte
		if _, err := rand.Read(suffix[:]); err != nil {
			return err
		}
		name = ".turnjobs-" + hex.EncodeToString(suffix[:]) + ".tmp"
		tmp, err = root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err == nil {
			break
		}
		if !os.IsExist(err) {
			return err
		}
	}
	if tmp == nil {
		return fmt.Errorf("turn job temp file: too many collisions")
	}
	defer root.Remove(name)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return root.Rename(name, filepath.Base(path))
}

// recordTurnJob persists a detached turn before its ack.
func (g *TelegramGateway) recordTurnJob(job turnJob) {
	if g == nil || g.inboxDir == "" || job.UpdateID == 0 {
		return
	}
	turnJobMu.Lock()
	defer turnJobMu.Unlock()
	path := turnJobPath(g.inboxDir, job.ChatID)
	jobs := loadTurnJobs(path)
	for i := range jobs {
		if jobs[i].UpdateID == job.UpdateID {
			jobs[i] = job
			_ = saveTurnJobs(path, jobs)
			return
		}
	}
	_ = saveTurnJobs(path, append(jobs, job))
}

// finishTurnJob stores the result before delivery (crash between
// result-ready and delivery redelivers it), or removes the record
// when result is empty and remove is true (delivered normally).
func (g *TelegramGateway) updateTurnJob(chatID, updateID int64, fn func(*turnJob) bool) {
	if g == nil || g.inboxDir == "" || updateID == 0 {
		return
	}
	turnJobMu.Lock()
	defer turnJobMu.Unlock()
	path := turnJobPath(g.inboxDir, chatID)
	jobs := loadTurnJobs(path)
	out := jobs[:0]
	for i := range jobs {
		j := jobs[i]
		if j.UpdateID == updateID && !fn(&j) {
			continue // fn returned false: drop record
		}
		out = append(out, j)
	}
	_ = saveTurnJobs(path, out)
}

// refuseSymlinkTurnJobChatsDir Lstat-refuses a planted symlink
// or non-directory at <inboxDir>/chats (turnjobrecover1320).
// Absent chats/ is nil (first-run semantics preserved); the
// inboxDir ancestor itself may stay a legit symlink —
// containment starts at chats/, same call as the turnjob1269
// save and turnjobload1319 load/remove legs.
func refuseSymlinkTurnJobChatsDir(inboxDir string) error {
	chatsDir := filepath.Join(inboxDir, "chats")
	info, err := os.Lstat(chatsDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("turn job chats dir %q is not a directory; refusing recovery", chatsDir)
	}
	return nil
}

// recoverTurnJobs runs at PollStream start: leftover detached
// jobs from a previous process are delivered/reported once.
func (g *TelegramGateway) recoverTurnJobs(ctx context.Context) {
	if g == nil || g.inboxDir == "" || !g.turnJobsRecovered.CompareAndSwap(false, true) {
		return
	}
	// turnjobrecover1320: plain os.ReadDir followed a planted
	// symlink at chats/, adopting outside turnjobs.json
	// records — attacker Result/Text delivered to the parsed
	// chat, outside file then deleted/rewritten by
	// updateTurnJob. Refuse symlinked/non-dir chats/ loudly
	// but fail-open (PollStream still starts, as on any
	// ReadDir error before), and enumerate contained via
	// os.OpenRoot so a post-check swap cannot escape either.
	if err := refuseSymlinkTurnJobChatsDir(g.inboxDir); err != nil {
		g.logf("telegram poll: turnjob recovery refused: %v", err)
		return
	}
	root, err := os.OpenRoot(g.inboxDir)
	if err != nil {
		return
	}
	defer root.Close()
	chatsFile, err := root.Open("chats")
	if err != nil {
		return
	}
	entries, err := chatsFile.ReadDir(-1)
	chatsFile.Close()
	if err != nil {
		return
	}
	var chats []int64
	for _, e := range entries {
		if id, err := strconv.ParseInt(e.Name(), 10, 64); err == nil && e.IsDir() {
			chats = append(chats, id)
		}
	}
	sort.Slice(chats, func(i, j int) bool { return chats[i] < chats[j] })
	for _, chatID := range chats {
		path := turnJobPath(g.inboxDir, chatID)
		turnJobMu.Lock()
		jobs := loadTurnJobs(path)
		turnJobMu.Unlock()
		for _, j := range jobs {
			var msg string
			if j.Done && strings.TrimSpace(j.Result) != "" {
				msg = j.Result
			} else {
				what := strings.Join(strings.Fields(j.Text), " ")
				if r := []rune(what); len(r) > 60 {
					what = string(r[:60]) + "…"
				}
				msg = fmt.Sprintf("⚠️ Interrupted by a restart: %s\nLast checkpoint: step %d", what, j.Step)
				if j.Tool != "" {
					msg += ", running " + j.Tool
				}
				msg += ". Send it again if you still want it done."
			}
			// SendMessage needs a real context; recovery is
			// best-effort at startup.
			if err := g.SendMessage(ctx, chatID, msg); err != nil {
				g.logf("telegram poll: turnjob recovery to chat %d failed: %v", chatID, err)
				continue
			}
			g.updateTurnJob(chatID, j.UpdateID, func(*turnJob) bool { return false })
		}
	}
}
