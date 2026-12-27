// S9-5 (Atlas helper): durable detached-turn jobs.
//
// A detached turn's update is confirmed once the surface handler
// returns (S9-1), so without a durable record a daemon crash
// mid-turn would lose it silently. Before the detach ack, the
// turn is recorded under <dataDir>/chats/<chat>/turnjobs.json
// (atomic 0600 write, file+dir synced before the ack — F12).
// On PollStream start, leftover jobs are
// recovered: a job with a stored result is redelivered once; a
// still-running job is honestly reported interrupted with its
// last checkpoint. Records are removed after delivery/report,
// so recovery never repeats.
//
// F13: the same record also keeps a turn's final answer until
// its delivery is confirmed — sendable text, media references,
// sent-parts accounting, and the delivery outcome (pending /
// partial / failed / unknown / delivered). A record is removed
// only after confirmed delivery; recovery sends only the
// unconfirmed parts and never reruns the turn. See
// delivery_f13.go.
package messaging

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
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

	"github.com/irfan/orion/internal/core"
	"github.com/irfan/orion/internal/tools"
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
	// F13 delivery accounting, additive so older records load
	// unchanged (a legacy Done record has no Delivery and is
	// recovered as a whole pending final, now with accounting).
	// Result is the exact sendable final text; SentParts of
	// TotalParts splitMessage chunks are confirmed by the
	// server and are never resent; Delivery is pending /
	// partial / failed / unknown / delivered.
	Delivery   string         `json:"delivery,omitempty"`
	SentParts  int            `json:"sent_parts,omitempty"`
	TotalParts int            `json:"total_parts,omitempty"`
	Media      []turnJobMedia `json:"media,omitempty"`
}

// turnJobMedia is one media file reference kept until its
// upload is confirmed. State is pending / sent / failed /
// unknown; a sent or failed file is never resent, an unknown
// one only after an explicit may-be-a-duplicate warning.
type turnJobMedia struct {
	Path   string `json:"path"`
	Method string `json:"method"`
	State  string `json:"state"`
}

const (
	mediaStatePending = "pending"
	mediaStateSent    = "sent"
	mediaStateFailed  = "failed"
	mediaStateUnknown = "unknown"
)

var turnJobMu sync.Mutex

func turnJobPath(dataDir string, chatID int64) string {
	return filepath.Join(dataDir, "chats", strconv.FormatInt(chatID, 10), "turnjobs.json")
}

const maxTurnJobsBytes = 8 << 20

// F11: load failures are distinguished so a mutation never
// mistakes an unreadable file for an empty one. Missing is not
// an error (first run); corrupt JSON and over-cap wrap these
// sentinels; permission and other OS errors pass through
// unwrapped (errors.Is(err, fs.ErrPermission) still holds).
var (
	errTurnJobsCorrupt  = errors.New("turn jobs file is corrupt")
	errTurnJobsTooLarge = errors.New("turn jobs file exceeds size cap")
)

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
		return nil, fmt.Errorf("state file %q over %d byte cap; refusing to load: %w", path, capBytes, errTurnJobsTooLarge)
	}
	return data, nil
}

// loadTurnJobsE is the error-distinguishing load (F11): a
// missing dir/file is (nil, nil); corrupt, oversize,
// no-permission and non-regular/symlink refusals return an
// error and callers must not update or delete the file.
func loadTurnJobsE(path string) ([]turnJob, error) {
	data, err := readTurnJobsFileBounded(path, maxTurnJobsBytes)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var jobs []turnJob
	if err := json.Unmarshal(data, &jobs); err != nil {
		return nil, fmt.Errorf("turn jobs file %q: %w: %v", path, errTurnJobsCorrupt, err)
	}
	return jobs, nil
}

// loadTurnJobs is the read-only convenience wrapper: any load
// problem reads as no jobs. Mutation paths must use
// loadTurnJobsE so they can refuse instead of destroying the
// unreadable bytes.
func loadTurnJobs(path string) []turnJob {
	jobs, _ := loadTurnJobsE(path)
	return jobs
}

// F12: a save is durable only after the temp file is synced,
// renamed, and the containing directories are synced — the
// detached mark/ack may follow only then. Sync failures are
// returned like write failures. The sync funcs are parameters
// so tests can inject failures and pin the ordering.
func saveTurnJobs(path string, jobs []turnJob) error {
	return saveTurnJobsWithSync(path, jobs,
		func(f *os.File) error { return f.Sync() }, syncSessionDir)
}

func saveTurnJobsWithSync(path string, jobs []turnJob, syncFile func(*os.File) error, syncDir func(string) error) error {
	if len(jobs) == 0 {
		// turnjobload1319: plain os.Remove followed a planted
		// symlinked chats//chat dir and deleted turnjobs.json
		// inside the outside target. Refuse symlinked/non-dir
		// dirs loudly (error returned to the caller, record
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
		if err != nil {
			return err
		}
		// F12: sync the dir so the removal itself is durable;
		// otherwise a crash could resurrect a delivered job.
		if err := syncDir(dir); err != nil {
			return fmt.Errorf("turn jobs dir sync %q: %w", dir, err)
		}
		return nil
	}
	// F11: marshal and cap-check before touching the
	// filesystem, so a refused over-cap write preserves the
	// existing file byte-exact and never leaves a new file the
	// 8 MiB loader would refuse as unreadable.
	data, err := json.Marshal(jobs)
	if err != nil {
		return err
	}
	if int64(len(data)) > maxTurnJobsBytes {
		return fmt.Errorf("turn jobs file %q would be %d bytes, over %d byte cap; refusing to save: %w", path, len(data), maxTurnJobsBytes, errTurnJobsTooLarge)
	}
	dir := filepath.Dir(path)
	// turnjob1269: a planted symlink at chats/ or chats/<chatID>
	// made MkdirAll no-op (or create inside the target) and
	// CreateTemp+rename land turnjobs.json outside the intended
	// dir. Refuse a symlinked or non-directory chats/ or chat dir
	// (error returned to the caller; dataDir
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
	// F12: file sync before rename, directory syncs after —
	// success here is what lets the caller mark detached/ack.
	if err := syncFile(tmp); err != nil {
		tmp.Close()
		return fmt.Errorf("turn jobs file sync: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := root.Rename(name, filepath.Base(path)); err != nil {
		return err
	}
	// Sync the chat dir (the rename), then chats/ and the data
	// dir (entries MkdirAll may have just created), so a crash
	// cannot roll the record back after the ack confirmed it.
	for _, d := range []string{dir, filepath.Dir(dir), filepath.Dir(filepath.Dir(dir))} {
		if err := syncDir(d); err != nil {
			return fmt.Errorf("turn jobs dir sync %q: %w", d, err)
		}
	}
	return nil
}

// recordTurnJob persists a detached turn before its ack. F11:
// a load problem (corrupt/oversize/no-permission) refuses the
// record instead of overwriting the unreadable file, and
// save/rename errors are returned to the caller.
func (g *TelegramGateway) recordTurnJob(job turnJob) error {
	if g == nil || g.inboxDir == "" || job.UpdateID == 0 {
		return nil
	}
	turnJobMu.Lock()
	defer turnJobMu.Unlock()
	path := turnJobPath(g.inboxDir, job.ChatID)
	jobs, err := loadTurnJobsE(path)
	if err != nil {
		return err
	}
	for i := range jobs {
		if jobs[i].UpdateID == job.UpdateID {
			jobs[i] = job
			return saveTurnJobs(path, jobs)
		}
	}
	return saveTurnJobs(path, append(jobs, job))
}

// upsertTurnJob updates the record for updateID in place, or
// creates it from create when none exists (F13: a foreground
// turn has no detach record, but its final is still kept until
// delivery is confirmed). F11 load refusal applies as in
// updateTurnJob: an unreadable file is never overwritten.
func (g *TelegramGateway) upsertTurnJob(chatID, updateID int64, create turnJob, fn func(*turnJob)) error {
	if g == nil || g.inboxDir == "" || updateID == 0 {
		return nil
	}
	turnJobMu.Lock()
	defer turnJobMu.Unlock()
	path := turnJobPath(g.inboxDir, chatID)
	jobs, err := loadTurnJobsE(path)
	if err != nil {
		return err
	}
	for i := range jobs {
		if jobs[i].UpdateID == updateID {
			fn(&jobs[i])
			return saveTurnJobs(path, jobs)
		}
	}
	j := create
	fn(&j)
	return saveTurnJobs(path, append(jobs, j))
}

// updateTurnJob mutates the record for updateID; fn returning
// false drops the record. A missing record is a true no-op
// (F14: checkpoint writes land before detach and after removal,
// and neither may rewrite or resurrect the file). F11 load
// refusal and save errors are returned.
func (g *TelegramGateway) updateTurnJob(chatID, updateID int64, fn func(*turnJob) bool) error {
	_, err := g.updateTurnJobMatched(chatID, updateID, fn)
	return err
}

// updateTurnJobMatched is updateTurnJob also reporting whether a
// record matched (F14 checkpoint coalescer retries until one
// does; a load/save error reports no match so it retries too,
// bounded by the checkpoint interval, bytes preserved per F11).
func (g *TelegramGateway) updateTurnJobMatched(chatID, updateID int64, fn func(*turnJob) bool) (bool, error) {
	if g == nil || g.inboxDir == "" || updateID == 0 {
		return false, nil
	}
	turnJobMu.Lock()
	defer turnJobMu.Unlock()
	path := turnJobPath(g.inboxDir, chatID)
	// F11: on a load problem stop — the empty-list save below
	// would delete a corrupt/oversize/unreadable file that may
	// still hold another update's record.
	jobs, err := loadTurnJobsE(path)
	if err != nil {
		return false, err
	}
	matched := false
	out := jobs[:0]
	for i := range jobs {
		j := jobs[i]
		if j.UpdateID == updateID {
			matched = true
			if !fn(&j) {
				continue // fn returned false: drop record
			}
		}
		out = append(out, j)
	}
	if !matched {
		return false, nil
	}
	if err := saveTurnJobs(path, out); err != nil {
		return true, err
	}
	return true, nil
}

// checkpointTurnJob durably records the running step/tool on the
// detached job (F14). It reports whether a live record took the
// checkpoint: false before detach (no record yet — the detach
// seed covers that window) and after removal; a Done record is
// left untouched and counts as handled, so the coalescer stops
// retrying a finished turn.
func (g *TelegramGateway) checkpointTurnJob(chatID, updateID int64, step int, tool string) bool {
	matched, err := g.updateTurnJobMatched(chatID, updateID, func(j *turnJob) bool {
		if !j.Done {
			if step > j.Step {
				j.Step = step
			}
			j.Tool = tool
		}
		return true
	})
	if err != nil {
		// F11: unreadable file preserved; report no match so
		// the coalescer retries at its bounded rate.
		g.logf("telegram poll: turnjob checkpoint chat %d update %d failed: %v", chatID, updateID, err)
		return false
	}
	return matched
}

// boundCheckpointTool bounds a tool name before it is persisted
// in a checkpoint (same echo bound the runs registry uses).
func boundCheckpointTool(name string) string {
	return tools.BoundEchoedName(name)
}

// turnJobCheckpointInterval bounds durable checkpoint writes to
// at most one per interval per turn (F14), matching the terminal
// card's edit throttle.
const turnJobCheckpointInterval = time.Second

// turnJobCheckpoint coalesces a running turn's step/tool events
// into bounded-rate durable writes (F14). The first change writes
// at once; further changes inside the interval collapse into one
// timer flush of the latest state, so a turn hanging in a tool at
// step 4 still lands "step 4, running <tool>" within the interval
// even though no further event arrives. A write that finds no
// record (turn not detached yet) stays pending and retries on
// the next flush instead of being marked written.
type turnJobCheckpoint struct {
	mu       sync.Mutex
	interval time.Duration
	write    func(step int, tool string) bool

	latestStep  int
	latestTool  string
	writtenStep int
	writtenTool string
	lastWrite   time.Time
	timer       *time.Timer
	stopped     bool
}

func newTurnJobCheckpoint(interval time.Duration, write func(step int, tool string) bool) *turnJobCheckpoint {
	if interval <= 0 {
		interval = turnJobCheckpointInterval
	}
	return &turnJobCheckpoint{interval: interval, write: write}
}

// noteEvent folds one progress event into the checkpoint, mirroring
// busyState.noteEvent. Child (subagent) events are ignored: the
// checkpoint names the main turn's own step/tool.
func (c *turnJobCheckpoint) noteEvent(ev core.ProgressEvent) {
	if c == nil || ev.Child {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	switch ev.Kind {
	case core.EventStepStarted:
		if ev.Step > c.latestStep {
			c.latestStep = ev.Step
		}
	case core.EventToolCallStarted:
		c.latestTool = boundCheckpointTool(ev.ToolName)
		if ev.Step > c.latestStep {
			c.latestStep = ev.Step
		}
	case core.EventToolCallFinished:
		if ev.ToolName != "" && boundCheckpointTool(ev.ToolName) == c.latestTool {
			c.latestTool = ""
		}
	default:
		return
	}
	c.scheduleLocked()
}

// scheduleLocked writes now if the interval has elapsed, else arms
// the one coalescing timer. Caller holds mu; the write itself is
// a small atomic file replace, bounded to once per interval.
func (c *turnJobCheckpoint) scheduleLocked() {
	if c.stopped || (c.latestStep == c.writtenStep && c.latestTool == c.writtenTool) {
		return
	}
	if wait := c.interval - time.Since(c.lastWrite); wait > 0 && !c.lastWrite.IsZero() {
		if c.timer == nil {
			c.timer = time.AfterFunc(wait, c.flush)
		}
		return
	}
	c.writeLocked()
}

func (c *turnJobCheckpoint) writeLocked() {
	if c.write(c.latestStep, c.latestTool) {
		c.writtenStep, c.writtenTool = c.latestStep, c.latestTool
	} else if c.timer == nil && !c.stopped {
		// No record yet (pre-detach): retry after the interval;
		// the detach seed may land the same state meanwhile.
		c.timer = time.AfterFunc(c.interval, c.flush)
	}
	c.lastWrite = time.Now()
}

func (c *turnJobCheckpoint) flush() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.timer = nil
	c.scheduleLocked()
}

// stop ends checkpointing at turn end: no timer outlives the turn,
// and a late event can never write past the job's removal.
func (c *turnJobCheckpoint) stop() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.stopped = true
	if c.timer != nil {
		c.timer.Stop()
		c.timer = nil
	}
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
		jobs, err := loadTurnJobsE(path)
		turnJobMu.Unlock()
		if err != nil {
			// F11: preserve the unreadable file for manual
			// recovery; never update/delete it here.
			g.logf("telegram poll: turnjob recovery skipped chat %d: %v", chatID, err)
			continue
		}
		for _, j := range jobs {
			// F13: a delivered record whose removal did not
			// land is cleaned up without resending anything.
			if j.Delivery == deliveryDelivered.String() {
				if err := g.updateTurnJob(chatID, j.UpdateID, func(*turnJob) bool { return false }); err != nil {
					g.logf("telegram poll: turnjob recovery cleanup chat %d update %d failed: %v", chatID, j.UpdateID, err)
				}
				continue
			}
			// A stored final (sendable text and/or media refs)
			// is delivered from its accounting: confirmed
			// parts are never resent, unknown parts warn
			// first, and the turn never reruns.
			if j.Done && (strings.TrimSpace(j.Result) != "" || len(j.Media) > 0) {
				g.deliverRecoveredJob(ctx, j)
				continue
			}
			what := strings.Join(strings.Fields(j.Text), " ")
			if r := []rune(what); len(r) > 60 {
				what = string(r[:60]) + "…"
			}
			msg := fmt.Sprintf("⚠️ Interrupted by a restart: %s\nLast checkpoint: step %d", what, j.Step)
			if j.Tool != "" {
				msg += ", running " + j.Tool
			}
			msg += ". Send it again if you still want it done."
			// The interrupted report is itself a final: keep
			// its accounting until confirmed instead of
			// re-reporting (or losing) it next restart.
			res := g.sendTextParts(ctx, chatID, msg, 0, nil)
			if res.confirmed() {
				if err := g.updateTurnJob(chatID, j.UpdateID, func(*turnJob) bool { return false }); err != nil {
					g.logf("telegram poll: turnjob recovery cleanup chat %d update %d failed: %v", chatID, j.UpdateID, err)
				}
				continue
			}
			j.Done = true
			j.Result = msg
			j.SentParts = res.SentParts
			j.TotalParts = res.TotalParts
			j.Delivery = res.Outcome.String()
			g.persistRecoveredJob(j)
			g.logf("telegram poll: turnjob recovery report chat %d update %d %s; keeping the record: %v",
				chatID, j.UpdateID, res.Outcome, res.Err)
		}
	}
}
