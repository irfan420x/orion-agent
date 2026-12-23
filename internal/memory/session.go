// Package memory — session memory file (Memory v2).
//
// Session memory is the append-only log at <dataDir>/session-memory.md
// that workstream B's background extractor writes to and workstream
// C's /compress reads from, so the important bits of a conversation
// (decisions, corrections, facts worth keeping) survive context
// compression. Entries are timestamped markdown sections:
//
//	## 2026-11-13 11:45:02 UTC
//	<entry>
//
// Writes are atomic (temp file + fsync + rename + dir fsync, 0600)
// and the file is capped at MaxSessionMemoryBytes: when an append
// would exceed the cap, the oldest entries are trimmed first, so the
// file stays bounded without losing the newest entries.
//
// Append and Clear hold the shared filelock flock
// (session-memory.md.lock) around the whole read-modify-write /
// remove (locks contract r58 S8): daemon + CLI processes each read
// fresh under the flock, so concurrent appends cannot lose each
// other's entries and Clear is ordered against appends instead of
// resurrecting cleared entries. Atomic rename alone prevented torn
// files, not lost updates.
package memory

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/irfan/orion/internal/filelock"
)

// MaxSessionMemoryBytes is the cap on the session-memory file (64 KiB).
const MaxSessionMemoryBytes = 64 * 1024

// sessionMemoryFileName is the session-memory file inside the data dir.
const sessionMemoryFileName = "session-memory.md"

// sessionEntryHeaderPrefix marks the start of one entry.
const sessionEntryHeaderPrefix = "## "

// SessionLog is the append-only session-memory log for one data
// directory. It is safe for concurrent use.
type SessionLog struct {
	mu   sync.Mutex
	path string
}

// checkSessionDir refuses a symlinked/non-directory session data
// dir (sesssave1278): MkdirAll is a no-op on a planted symlink dir,
// after which the flock, the bounded read and the temp+rename write
// all landed in the resolved target, outside the intended dir —
// planted session-memory.md text entered extraction/compress
// context and Append/Clear wrote/removed the target's file (same
// CreateTemp+Rename class as sidesave1268..rulessave1277). Callers
// fail open (session extraction disabled). An absent dir is not an
// error here; creation re-checks after MkdirAll. A symlinked
// ancestor above the final dir is still allowed.
func checkSessionDir(dir string) error {
	// memclean1315: Clean first — Lstat("link/")/Lstat("link/.")
	// report the target dir, skipping the sesssave1278 refusal.
	info, err := os.Lstat(filepath.Clean(dir))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("memory: stat session data dir %q: %w", dir, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("memory: session data dir %q is not a directory (symlink refused)", dir)
	}
	return nil
}

// NewSessionLog opens the session-memory log rooted at dataDir. It
// creates the data directory (0700) when missing; it does not create
// the file until the first append.
func NewSessionLog(dataDir string) (*SessionLog, error) {
	if strings.TrimSpace(dataDir) == "" {
		return nil, errors.New("memory: data directory must not be empty")
	}
	if err := checkSessionDir(dataDir); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, fmt.Errorf("memory: create data dir %q: %w", dataDir, err)
	}
	if err := checkSessionDir(dataDir); err != nil {
		return nil, err
	}
	if info, err := os.Lstat(filepath.Clean(dataDir)); err != nil || !info.IsDir() {
		return nil, fmt.Errorf("memory: session data dir %q is not a directory (symlink refused)", dataDir)
	}
	return &SessionLog{path: filepath.Join(dataDir, sessionMemoryFileName)}, nil
}

// Path returns the session-memory file path.
func (l *SessionLog) Path() string { return l.path }

// sessionPathMu serialises same-process SessionLog instances on one
// file. filelock errors a second same-process Acquire of a held
// path by name (ErrHeldInProcess), assuming seams queue same-file
// contention on the store mu first; SessionLog's mu is per-instance,
// so this process-wide per-path mu is that queue. Cross-process
// contention queues on the flock retry instead. Order everywhere:
// instance mu, then per-path mu, then flock (contract §2); no
// callback runs under any of them, so Append/Clear cannot nest.
type sessionPathMu struct {
	mu   sync.Mutex
	refs int
}

var sessionPathMus = struct {
	sync.Mutex
	m map[string]*sessionPathMu
}{m: map[string]*sessionPathMu{}}

// lockWrite takes the per-path mu then the flock for l.path and
// returns the release func. The key is canonicalised (absolute,
// symlinked dir resolved) so two instances reaching one file via
// different spellings still queue on one mu and one lock file.
func (l *SessionLog) lockWrite() (func(), error) {
	key := l.path
	if abs, err := filepath.Abs(l.path); err == nil {
		key = abs
		if dir, err := filepath.EvalSymlinks(filepath.Dir(abs)); err == nil {
			key = filepath.Join(dir, filepath.Base(abs))
		}
	}
	sessionPathMus.Lock()
	entry, ok := sessionPathMus.m[key]
	if !ok {
		entry = &sessionPathMu{}
		sessionPathMus.m[key] = entry
	}
	entry.refs++
	sessionPathMus.Unlock()

	entry.mu.Lock()
	unlock := func() {
		entry.mu.Unlock()
		sessionPathMus.Lock()
		entry.refs--
		if entry.refs == 0 {
			delete(sessionPathMus.m, key)
		}
		sessionPathMus.Unlock()
	}
	flock, err := filelock.Acquire(context.Background(), key)
	if err != nil {
		unlock()
		return nil, fmt.Errorf("memory: lock session-memory %q: %w", l.path, err)
	}
	return func() {
		flock.Release()
		unlock()
	}, nil
}

// Append adds one entry to the log with a UTC timestamp header. An
// empty entry is an error. If the file would exceed
// MaxSessionMemoryBytes, the oldest entries are trimmed first (the
// newest entries are always kept); a single entry larger than the cap
// is truncated to fit, keeping its header.
func (l *SessionLog) Append(entry string) error {
	entry = strings.TrimSpace(entry)
	if entry == "" {
		return errors.New("memory: session-memory entry must not be empty")
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := checkSessionDir(filepath.Dir(l.path)); err != nil {
		return err
	}
	release, err := l.lockWrite()
	if err != nil {
		return err
	}
	defer release()

	var existing string
	data, err := readMemoryFileBounded(l.path, maxSessionMemoryReadBytes)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("memory: read session-memory %q: %w", l.path, err)
	}
	if err == nil {
		existing = string(data)
	}
	header := sessionEntryHeaderPrefix + time.Now().UTC().Format("2006-01-02 15:04:05 UTC") + "\n"
	block := header + entry + "\n"
	if existing != "" && !strings.HasSuffix(existing, "\n") {
		existing += "\n"
	}
	combined := existing + "\n" + block
	combined = strings.TrimLeft(combined, "\n")
	combined = trimSessionLog(combined, MaxSessionMemoryBytes)
	return l.writeLocked([]byte(combined))
}

// Read returns the whole session-memory log, or "" when the file does
// not exist yet.
func (l *SessionLog) Read() (string, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := checkSessionDir(filepath.Dir(l.path)); err != nil {
		return "", err
	}
	data, err := readMemoryFileBounded(l.path, maxSessionMemoryReadBytes)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", nil
		}
		return "", fmt.Errorf("memory: read session-memory %q: %w", l.path, err)
	}
	return string(data), nil
}

// Clear removes all entries from the log. The file itself is removed;
// the next append recreates it.
func (l *SessionLog) Clear() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := checkSessionDir(filepath.Dir(l.path)); err != nil {
		return err
	}
	release, err := l.lockWrite()
	if err != nil {
		return err
	}
	defer release()
	if err := os.Remove(l.path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("memory: clear session-memory %q: %w", l.path, err)
	}
	return nil
}

// writeLocked atomically writes data to the session-memory file.
// Callers must hold l.mu.
func (l *SessionLog) writeLocked(data []byte) error {
	dir := filepath.Dir(l.path)
	// sesssave1278: write through os.OpenRoot so a dir swapped for
	// a symlink after Append's Lstat check cannot make the
	// temp+rename land outside the intended dir. Rename replaces
	// a symlinked target file itself, never follows it.
	root, err := os.OpenRoot(dir)
	if err != nil {
		return fmt.Errorf("memory: open session data dir %q: %w", dir, err)
	}
	defer root.Close()
	var tmp *os.File
	var tmpName string
	for i := 0; i < 8; i++ {
		var suffix [8]byte
		if _, err := rand.Read(suffix[:]); err != nil {
			return fmt.Errorf("memory: temp file suffix: %w", err)
		}
		tmpName = ".session-memory-" + hex.EncodeToString(suffix[:]) + ".tmp"
		tmp, err = root.OpenFile(tmpName, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err == nil {
			break
		}
		if !errors.Is(err, os.ErrExist) {
			return fmt.Errorf("memory: create temp file: %w", err)
		}
	}
	if tmp == nil {
		return errors.New("memory: create temp file: too many collisions")
	}
	defer root.Remove(tmpName) // no-op after a successful rename
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return fmt.Errorf("memory: chmod temp file: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return fmt.Errorf("memory: write temp file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return fmt.Errorf("memory: sync temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("memory: close temp file: %w", err)
	}
	if err := root.Rename(tmpName, filepath.Base(l.path)); err != nil {
		return fmt.Errorf("memory: rename temp file to %q: %w", l.path, err)
	}
	if err := syncDir(dir); err != nil {
		return fmt.Errorf("memory: sync data dir %q: %w", dir, err)
	}
	return nil
}

// trimSessionLog drops the oldest whole entries from content until it
// fits within maxBytes. Entries are "## <timestamp>" sections. A
// single entry larger than maxBytes is truncated to fit, keeping its
// header line and as much of its body as fits.
func trimSessionLog(content string, maxBytes int) string {
	if len(content) <= maxBytes {
		return content
	}
	entries := splitSessionEntries(content)
	for len(entries) > 1 && totalLen(entries) > maxBytes {
		entries = entries[1:]
	}
	if len(entries) == 1 && len(entries[0]) > maxBytes {
		// Truncate the single remaining entry, keeping its header.
		lines := strings.SplitN(entries[0], "\n", 2)
		header := lines[0] + "\n"
		rest := ""
		if len(lines) > 1 {
			rest = lines[1]
		}
		room := maxBytes - len(header)
		if room < 0 {
			room = 0
		}
		if len(rest) > room {
			rest = rest[:room]
		}
		return header + rest
	}
	return strings.Join(entries, "")
}

// splitSessionEntries splits content into its "## " sections. Text
// before the first header (if any) is kept attached to the first
// entry, so nothing is silently dropped.
func splitSessionEntries(content string) []string {
	lines := strings.SplitAfter(content, "\n")
	var entries []string
	var cur strings.Builder
	for _, line := range lines {
		if strings.HasPrefix(line, sessionEntryHeaderPrefix) && cur.Len() > 0 {
			entries = append(entries, cur.String())
			cur.Reset()
		}
		cur.WriteString(line)
	}
	if cur.Len() > 0 {
		entries = append(entries, cur.String())
	}
	if len(entries) == 0 {
		return []string{content}
	}
	return entries
}

func totalLen(entries []string) int {
	n := 0
	for _, e := range entries {
		n += len(e)
	}
	return n
}
