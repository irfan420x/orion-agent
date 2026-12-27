// Package errlog is Orion's dedicated error log (M-F8, P3-9).
//
// Beyond journald/stderr-only: error and warning lines from the app
// logger are tee'd into <dataDir>/errors.log as structured JSON lines
// ({time, level, component, message}) so failures are findable without
// grepping the main log (`orion errors`). The primary stderr/journald
// stream keeps every line unchanged.
//
// Guarantees:
//   - file 0600 in the (0700) data dir; secrets redacted on write via
//     security.RedactSecrets; messages capped.
//   - rotation bounded by size AND count (errors.log, .1, .2, ...).
//   - identical repeats inside the dedupe window are suppressed and
//     counted, so a polling storm cannot flood the file (the count is
//     reported on the next emitted copy).
//   - a write/rotation failure NEVER crashes or blocks the daemon:
//     Write always reports success to the logger; the next line
//     retries the open.
package errlog

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/irfan/orion/internal/security"
)

const (
	DefaultMaxBytes     = 5 << 20 // 5 MiB per file
	DefaultMaxFiles     = 4       // current + 3 rotated
	DefaultDedupeWindow = time.Minute
	maxMessageBytes     = 8 << 10
	maxDedupeEntries    = 256
	fileName            = "errors.log"
	// maxReadTailFileBytes bounds how much of one log file
	// ReadTail scans (r256): rotation caps a legit file at
	// MaxBytes (5 MiB default), so a larger file is planted or
	// hand-grown and only its tail window is searched.
	maxReadTailFileBytes = 16 << 20
)

// Entry is one structured error-log line.
type Entry struct {
	Time       time.Time `json:"time"`
	Level      string    `json:"level"` // "error" or "warn"
	Component  string    `json:"component"`
	Message    string    `json:"message"`
	Suppressed int       `json:"suppressed,omitempty"`
}

// Options tunes Open. Zero values take defaults; a negative
// DedupeWindow disables dedupe (tests).
type Options struct {
	MaxBytes     int64
	MaxFiles     int
	DedupeWindow time.Duration
	Now          func() time.Time
}

// Path returns the error-log path inside a data dir.
func Path(dataDir string) string { return filepath.Join(dataDir, fileName) }

type dedupeState struct {
	at         time.Time
	suppressed int
}

// Log is a concurrency-safe rotating error-log writer.
type Log struct {
	mu     sync.Mutex
	dir    string
	opts   Options
	f      *os.File
	size   int64
	seen   map[string]*dedupeState
	closed bool
}

// checkErrlogDir refuses a symlinked or non-directory FINAL
// component of the data dir (errlog1308): the dir is the data dir
// itself, so a planted symlink there would redirect errors.log
// write/rotate/read into the link target. Symlinked ancestors are
// allowed. allowAbsent treats a missing dir as ok (Open creates
// it, ReadTail reads empty).
func checkErrlogDir(dir string, allowAbsent bool) error {
	// trailclean1312: Clean first — Lstat("link/") and
	// Lstat("link/.") report the target directory, so a
	// trailing-slash/dot spelling of a symlinked data dir
	// (cfg.DataDir is stored verbatim) skipped the refusal.
	dir = filepath.Clean(dir)
	fi, err := os.Lstat(dir)
	if err != nil {
		if allowAbsent && os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		return fmt.Errorf("errlog: data dir %s is a symlink or not a directory", dir)
	}
	return nil
}

// Open creates/opens <dir>/errors.log (0600, dir tightened to 0700
// when created). An error means the caller should run stderr-only;
// it is never fatal to the daemon.
func Open(dir string, opts Options) (*Log, error) {
	if opts.MaxBytes <= 0 {
		opts.MaxBytes = DefaultMaxBytes
	}
	if opts.MaxFiles <= 0 {
		opts.MaxFiles = DefaultMaxFiles
	}
	if opts.DedupeWindow == 0 {
		opts.DedupeWindow = DefaultDedupeWindow
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if err := checkErrlogDir(dir, true); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	if err := checkErrlogDir(dir, false); err != nil {
		return nil, err
	}
	l := &Log{dir: dir, opts: opts, seen: map[string]*dedupeState{}}
	if err := l.openLocked(); err != nil {
		return nil, err
	}
	return l, nil
}

func (l *Log) openLocked() error {
	// errlog1308: re-check the dir on every (re)open so a
	// post-open swap to a symlink cannot redirect the reopen;
	// OpenRoot contains the file op in the checked dir.
	if err := checkErrlogDir(l.dir, false); err != nil {
		return err
	}
	root, err := os.OpenRoot(l.dir)
	if err != nil {
		return err
	}
	defer root.Close()
	// statecap21 r270: O_NONBLOCK so a FIFO at the log path errors
	// (ENXIO, no reader) instead of blocking Open forever before
	// the regular-file check below can refuse it.
	f, err := root.OpenFile(fileName, os.O_CREATE|os.O_APPEND|os.O_WRONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0o600)
	if err != nil {
		return err
	}
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		_ = f.Close()
		if err != nil {
			return err
		}
		return &os.PathError{Op: "open", Path: Path(l.dir), Err: syscall.EINVAL}
	}
	// Tighten a pre-existing loose file; failure is non-fatal (the
	// data dir itself is 0700 in production). After the regular
	// check (statecap32 r281): a FIFO with a reader held opens
	// O_WRONLY|O_NONBLOCK fine and was chmodded before refusal.
	_ = f.Chmod(0o600)
	l.f, l.size = f, fi.Size()
	return nil
}

// Close releases the file. Safe on nil / double close.
func (l *Log) Close() error {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.closed = true
	if l.f == nil {
		return nil
	}
	err := l.f.Close()
	l.f = nil
	return err
}

// Log writes one structured entry directly. Level is "error"/"warn"
// (anything else is stored as "error"). Never panics, never errors.
func (l *Log) Log(level, component, message string) {
	if l == nil {
		return
	}
	if level != "warn" {
		level = "error"
	}
	if component == "" {
		component = "app"
	}
	l.emit(level, component, message)
}

var (
	// "orion: 2026/12/12 03:00:00 msg" / "orion/core: 2026/.. msg"
	lineRe      = regexp.MustCompile(`^orion(?:/([a-z0-9_-]+))?: (?:\d{4}/\d{2}/\d{2} \d{2}:\d{2}:\d{2} )?(.*)$`)
	componentRe = regexp.MustCompile(`^([a-z][a-z0-9_-]*)(?: [a-z]+)*: (.*)$`)
	// turnRecordRe matches the M-A1/M-G1 per-turn stats lines
	// ("app: chat N: turn usage ..." / "turn refused ...", with
	// the "app: " prefix already stripped or not). They are
	// records for `orion stats failures`, never errors: the
	// usage line carries first_error=/tool_errors=/gate_denied=
	// and outcome=error, and "refused" is an error word, so
	// without this skip EVERY finished turn filed into
	// errors.log — flooding/rotating it and double-counting
	// turns in the stats error table (M-G1 fix round 1, P1-1).
	turnRecordRe = regexp.MustCompile(`^(?:app: )?chat -?\d+: turn (?:usage|refused)\b`)
)

var errorWords = []string{
	"fail", "error", "disabled", "unavailable", "corrupt", "died",
	"cannot", "could not", "incomplete", "unreadable", "unsupported",
	"panic", "fatal", "denied", "refused", "timed out", "timeout",
	"not seeding", "without sandbox", "without syscall",
}

var warnWords = []string{
	"warn", "skipped", "fallback", "capped", "evicted", "legacy",
	"not configured", "in-memory only", "continues with",
}

// classify extracts (level, component, message) from one app-logger
// line; ok=false for info lines, which stay stderr/journald-only.
func classify(line string) (level, component, message string, ok bool) {
	line = strings.TrimRight(line, "\n")
	component, message = "app", line
	if m := lineRe.FindStringSubmatch(line); m != nil {
		if m[1] != "" {
			component = m[1]
		}
		message = m[2]
	}
	if component == "app" {
		// "mcp: ..." / "context window: ..." — component is the
		// first word of a short colon-terminated prefix.
		if i := strings.Index(message, ": "); i > 0 && i <= 24 {
			if m := componentRe.FindStringSubmatch(message[:i] + ": x"); m != nil {
				component, message = m[1], message[i+2:]
			}
		}
	}
	if turnRecordRe.MatchString(message) {
		return "", component, message, false
	}
	lower := strings.ToLower(message)
	for _, w := range errorWords {
		if strings.Contains(lower, w) {
			return "error", component, message, true
		}
	}
	for _, w := range warnWords {
		if strings.Contains(lower, w) {
			return "warn", component, message, true
		}
	}
	return "", component, message, false
}

// Write implements io.Writer for log.Logger output: error/warn lines
// are stored structured; info lines are dropped here (the Tee keeps
// them on the primary stream). Always reports full success so a
// broken error log can never break logging itself.
//
// F38: a multiline record arrives as one buffer whose first line
// carries the orion prefix and whose continuation lines carry
// none. Lines are grouped from that first-line prefix: following
// unprefixed lines belong to the same event (kept in its message,
// subject to the same redaction and length cap in emit), and the
// next prefixed line starts a separate event. An info group's
// continuations are not reclassified on their own — a turn record
// or info line with an error word in its detail stays unfiled.
// Unprefixed lines with no preceding group keep the old per-line
// classification.
func (l *Log) Write(p []byte) (int, error) {
	if l != nil {
		type group struct {
			level, component, message string
			ok                        bool
		}
		var cur *group
		flush := func() {
			if cur != nil && cur.ok {
				l.emit(cur.level, cur.component, cur.message)
			}
			cur = nil
		}
		lines := strings.Split(string(p), "\n")
		for i, line := range lines {
			if line == "" && i == len(lines)-1 {
				continue // trailing newline of the final record
			}
			if lineRe.MatchString(line) {
				flush()
				level, comp, msg, ok := classify(line)
				cur = &group{level: level, component: comp, message: msg, ok: ok}
				continue
			}
			if cur != nil {
				cur.message += "\n" + line
				continue
			}
			if strings.TrimSpace(line) == "" {
				continue
			}
			if level, comp, msg, ok := classify(line); ok {
				l.emit(level, comp, msg)
			}
		}
		flush()
	}
	return len(p), nil
}

type teeWriter struct {
	primary io.Writer
	log     *Log
}

// Tee returns a writer that always writes to primary (stderr →
// journald, unchanged) and additionally feeds error/warn lines to
// the error log. Error-log failure never affects the primary write
// or the returned error.
func Tee(primary io.Writer, l *Log) io.Writer {
	if l == nil {
		return primary
	}
	return teeWriter{primary: primary, log: l}
}

func (t teeWriter) Write(p []byte) (int, error) {
	n, err := t.primary.Write(p)
	_, _ = t.log.Write(p)
	return n, err
}

func (l *Log) emit(level, component, message string) {
	message = security.RedactSecrets(message)
	if len(message) > maxMessageBytes {
		message = message[:maxMessageBytes] + "...(truncated)"
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return
	}
	now := l.opts.Now()
	suppressed := 0
	if l.opts.DedupeWindow > 0 {
		key := level + "\x00" + component + "\x00" + message
		if st, hit := l.seen[key]; hit && now.Sub(st.at) < l.opts.DedupeWindow {
			st.suppressed++
			return
		} else if hit {
			suppressed = st.suppressed
		}
		if len(l.seen) >= maxDedupeEntries {
			l.seen = map[string]*dedupeState{} // bounded; storm keys re-register
		}
		l.seen[key] = &dedupeState{at: now}
	}
	raw, err := json.Marshal(Entry{Time: now.UTC(), Level: level, Component: component, Message: message, Suppressed: suppressed})
	if err != nil {
		return
	}
	raw = append(raw, '\n')
	if l.f == nil {
		if err := l.openLocked(); err != nil {
			return // retry on the next line; never crash the daemon
		}
	}
	if l.size > 0 && l.size+int64(len(raw)) > l.opts.MaxBytes {
		l.rotateLocked()
	}
	if l.f == nil {
		if err := l.openLocked(); err != nil {
			return
		}
	}
	n, err := l.f.Write(raw)
	l.size += int64(n)
	if err != nil {
		_ = l.f.Close()
		l.f = nil // next line reopens (e.g. disk freed, file restored)
	}
}

// rotateLocked shifts errors.log -> .1 -> .2 ... dropping beyond
// MaxFiles total. Any failure falls back to truncating the current
// file so size stays bounded no matter what.
func (l *Log) rotateLocked() {
	if l.f != nil {
		_ = l.f.Close()
		l.f = nil
	}
	l.size = 0
	// errlog1308: a dir swapped for a symlink after Open must not
	// move rotation Remove/Rename into the link target. Refusal
	// leaves f nil; emit's reopen re-checks and also refuses, so
	// writes stop instead of escaping (fail-open, never crash).
	if err := checkErrlogDir(l.dir, false); err != nil {
		return
	}
	root, err := os.OpenRoot(l.dir)
	if err != nil {
		return
	}
	defer root.Close()
	if l.opts.MaxFiles <= 1 {
		_ = root.Remove(fileName)
	} else {
		_ = root.Remove(fileName + "." + strconv.Itoa(l.opts.MaxFiles-1))
		for i := l.opts.MaxFiles - 2; i >= 1; i-- {
			_ = root.Rename(fileName+"."+strconv.Itoa(i), fileName+"."+strconv.Itoa(i+1))
		}
		if err := root.Rename(fileName, fileName+".1"); err != nil {
			// statecap28 r277: path Truncate/Chmod follow a
			// symlink swapped onto the log path, truncating/
			// chmodding the target. Bind both to a NOFOLLOW
			// regular-only fd; refusal keeps the best-effort leg.
			_ = truncateRegularNoFollow(root, fileName)
		} else {
			_ = chmodRegularNoFollow(root, fileName+".1", 0o600)
		}
	}
	_ = l.openLocked() // failure: emit retries; bounded either way
}

// chmodRegularNoFollow chmods a regular file via a NOFOLLOW
// non-blocking fd (statecap28 r277); a symlink/FIFO plant is
// refused, never followed.
func chmodRegularNoFollow(root *os.Root, name string, perm os.FileMode) error {
	f, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	if fi, err := f.Stat(); err != nil {
		return err
	} else if !fi.Mode().IsRegular() {
		return &os.PathError{Op: "chmod", Path: name, Err: syscall.EINVAL}
	}
	return f.Chmod(perm)
}

// truncateRegularNoFollow truncates a regular file to zero via
// a NOFOLLOW non-blocking fd (statecap28 r277).
func truncateRegularNoFollow(root *os.Root, name string) error {
	f, err := root.OpenFile(name, os.O_WRONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	if fi, err := f.Stat(); err != nil {
		return err
	} else if !fi.Mode().IsRegular() {
		return &os.PathError{Op: "truncate", Path: name, Err: syscall.EINVAL}
	}
	return f.Truncate(0)
}

// Filter selects entries in ReadTail; empty fields match everything.
// Contains is a case-insensitive substring of the message.
type Filter struct {
	Level     string
	Component string
	Contains  string
}

// ReadTail returns the last n matching entries across the rotated
// files (oldest first). A missing log is empty, not an error;
// malformed lines are skipped.
func ReadTail(dir string, n int, filter Filter) ([]Entry, error) {
	if n <= 0 {
		n = 50
	}
	// errlog1308: a symlinked data dir must not redirect reads
	// into the link target. Absent dir stays empty, not an error.
	if err := checkErrlogDir(dir, true); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	defer root.Close()
	// Discover rotated siblings without assuming the configured count.
	var rotated []string
	for i := 1; ; i++ {
		name := fileName + "." + strconv.Itoa(i)
		if _, err := root.Stat(name); err != nil {
			break
		}
		rotated = append(rotated, name)
		if i > 64 {
			break
		}
	}
	files := make([]string, 0, len(rotated)+1)
	for i := len(rotated) - 1; i >= 0; i-- {
		files = append(files, rotated[i])
	}
	files = append(files, fileName)

	var out []Entry
	contains := strings.ToLower(filter.Contains)
	for _, name := range files {
		// Match the writer's policy (r256): O_NOFOLLOW +
		// regular-file only, O_NONBLOCK so a FIFO planted at
		// the log path cannot block the reader forever on
		// open. Refused files skip like a missing file.
		f, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
		if err != nil {
			continue // missing current file = no errors yet
		}
		fi, err := f.Stat()
		if err != nil || !fi.Mode().IsRegular() {
			_ = f.Close()
			continue
		}
		br := bufio.NewReaderSize(f, 64<<10)
		if fi.Size() > maxReadTailFileBytes {
			// Oversized: scan only the tail window so the
			// newest entries still return with bounded work.
			if _, err := f.Seek(fi.Size()-maxReadTailFileBytes, io.SeekStart); err != nil {
				_ = f.Close()
				continue
			}
			// Discard the partial first line in fragments
			// (it may exceed the scanner's line cap).
			for {
				_, rerr := br.ReadSlice('\n')
				if rerr != bufio.ErrBufferFull {
					break
				}
			}
		}
		sc := bufio.NewScanner(br)
		sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
		for sc.Scan() {
			var e Entry
			if json.Unmarshal(sc.Bytes(), &e) != nil {
				continue
			}
			if filter.Level != "" && e.Level != filter.Level {
				continue
			}
			if filter.Component != "" && e.Component != filter.Component {
				continue
			}
			if contains != "" && !strings.Contains(strings.ToLower(e.Message), contains) {
				continue
			}
			out = append(out, e)
			if len(out) > 4*n { // keep memory bounded on huge logs
				out = append([]Entry{}, out[len(out)-2*n:]...)
			}
		}
		_ = f.Close()
	}
	if len(out) > n {
		out = out[len(out)-n:]
	}
	return out, nil
}
