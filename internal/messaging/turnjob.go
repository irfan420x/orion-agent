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
// Symlink-to-regular preserved (follow variant, statecap3/6/7
// policy; local helper until internal/statefile promotes).
func readTurnJobsFileBounded(path string, capBytes int64) ([]byte, error) {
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
		err := os.Remove(path)
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.Marshal(jobs)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".turnjobs-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(name)
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		os.Remove(name)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(name)
		return err
	}
	return os.Rename(name, path)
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

// recoverTurnJobs runs at PollStream start: leftover detached
// jobs from a previous process are delivered/reported once.
func (g *TelegramGateway) recoverTurnJobs(ctx context.Context) {
	if g == nil || g.inboxDir == "" || !g.turnJobsRecovered.CompareAndSwap(false, true) {
		return
	}
	entries, err := os.ReadDir(filepath.Join(g.inboxDir, "chats"))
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
