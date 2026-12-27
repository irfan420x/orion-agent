// Package inbox is the per-chat owner-message inbox (multitask S2,
// design muse-notes/hermes/2026-12-14-2330-hermes-multitask-roles-design.md §2.2).
//
// When the chat's main turn is running, an owner message that is not
// related to it is queued here instead of interrupting the run. The
// row is persisted BEFORE the Telegram update offset is confirmed
// past that update — so a crash cannot lose it — and the queue is
// drained in arrival order when the run ends.
//
// Dedupe key is the Telegram update_id: a re-delivered update (crash
// after persist, before offset confirm) finds its own row and is not
// queued twice.
//
// The store is one JSON file per chat, <data_dir>/chats/<chat>/inbox.json,
// read-modify-written under an flock (inbox.lock, bounded wait) and
// replaced atomically (temp 0600 + fsync + rename + dir fsync) —
// the same discipline as session.WriteCurrent and review.Store.
//
// S2 scope: text items carry the message text; media items carry a
// REFERENCE only (kind/file_id/caption/message_id) — the media
// download/handling itself is Nova's lane. A media update is
// queued as a reference, never dropped and never duplicated.
package inbox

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
	"syscall"
	"time"
)

// Status is an item's lifecycle in the queue.
type Status string

const (
	StatusQueued  Status = "queued"
	StatusRunning Status = "running"
	StatusDone    Status = "done"
)

// Kind is what the update carried.
type Kind string

const (
	KindText  Kind = "text"
	KindMedia Kind = "media"
)

// Media is a queued media update kept as a reference (no bytes copied).
type Media struct {
	Kind          string `json:"kind,omitempty"` // photo|document|voice|audio|video|sticker|animation
	FileID        string `json:"file_id,omitempty"`
	FileUniqueID  string `json:"file_unique_id,omitempty"`
	FileName      string `json:"file_name,omitempty"`
	MimeType      string `json:"mime_type,omitempty"`
	Caption       string `json:"caption,omitempty"`
	MessageID     int64  `json:"message_id,omitempty"`
	FileSizeBytes int64  `json:"file_size,omitempty"`
}

// Item is one queued owner update.
type Item struct {
	UpdateID     int64     `json:"update_id"`
	Kind         Kind      `json:"kind"`
	Text         string    `json:"text,omitempty"`
	Media        *Media    `json:"media,omitempty"`
	ReceivedAt   time.Time `json:"received_at"`
	ReplyToMsgID int64     `json:"reply_to_msg_id,omitempty"`
	Status       Status    `json:"status"`
}

// Lock wait: bounded so a wedged holder never hangs the poll loop.
var lockTimeout = 10 * time.Second

// Store is one chat's inbox file.
type Store struct {
	dir string
	// guardParent (inboxsave1270): New roots dir at
	// <dataDir>/chats/<chatID>, so chats/ is part of the
	// containment boundary and is symlink-checked too. NewAt's
	// dir is the root itself; only it is checked.
	guardParent bool
}

// New returns the store for chatID under dataDir. Nothing is created
// on disk until the first Append.
func New(dataDir string, chatID int64) *Store {
	return &Store{dir: filepath.Join(dataDir, "chats", strconv.FormatInt(chatID, 10)), guardParent: true}
}

// NewAt returns a store rooted directly at dir (tests, tools).
func NewAt(dir string) *Store {
	// inboxclean1318: Clean the caller-spelled dir so lock()'s
	// raw Lstat sees the same spelling every Join-derived path
	// uses. Verbatim, "link/" and "link/." Lstat-resolve to the
	// symlink target (guard passes, writes land inside it) and
	// "base/link/../chat" guard/MkdirAll-resolves outside while
	// Join paths stay lexical. Empty stays empty: Clean("")
	// is ".", which would root an unopened store at cwd.
	if dir != "" {
		dir = filepath.Clean(dir)
	}
	return &Store{dir: dir}
}

func (s *Store) path() string { return filepath.Join(s.dir, "inbox.json") }

var errBusy = errors.New("inbox: lock busy or held by a wedged process")

// lock takes the cross-process inbox lock (flock on inbox.lock,
// bounded wait). The lock file is never removed.
func (s *Store) lock() (func(), error) {
	if s == nil || s.dir == "" {
		return nil, errors.New("inbox: store not open")
	}
	// inboxsave1270: a planted symlink at chats/ or chats/<chatID>
	// made MkdirAll no-op (or create inside the target) and the
	// lock file, temp and inbox.json land outside the intended
	// dir. Refuse a symlinked or non-directory guarded dir
	// (callers already surface this error and run the message
	// anyway — fail-open; dataDir itself may stay a legit
	// symlink, containment starts at chats/).
	guarded := []string{s.dir}
	if s.guardParent {
		guarded = []string{filepath.Dir(s.dir), s.dir}
	}
	for _, d := range guarded {
		if info, err := os.Lstat(d); err == nil && !info.IsDir() {
			return nil, fmt.Errorf("inbox: dir %q is not a directory; refusing", d)
		}
	}
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return nil, fmt.Errorf("inbox: create %s: %w", s.dir, err)
	}
	for _, d := range guarded {
		if info, err := os.Lstat(d); err != nil || !info.IsDir() {
			return nil, fmt.Errorf("inbox: dir %q is not a directory; refusing", d)
		}
	}
	path := filepath.Join(s.dir, "inbox.lock")
	// statecap22 r271: O_NOFOLLOW + regular-only (see filelock).
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, fmt.Errorf("inbox: open lock %s: %w", path, err)
	}
	if info, serr := f.Stat(); serr != nil || !info.Mode().IsRegular() {
		_ = f.Close()
		return nil, fmt.Errorf("inbox: lock %s is not a regular file; refusing", path)
	}
	deadline := time.Now().Add(lockTimeout)
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			break
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			_ = f.Close()
			return nil, fmt.Errorf("inbox: lock %s: %w", path, err)
		}
		if !time.Now().Before(deadline) {
			_ = f.Close()
			return nil, errBusy
		}
		time.Sleep(10 * time.Millisecond)
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	}, nil
}

const maxInboxBytes = 8 << 20

// Bounded state-file read (statecap11 r259): plain os.ReadFile
// blocked forever on a FIFO at the state path and loaded an
// arbitrarily large file into memory. O_NONBLOCK open, regular
// file only, cap+1 read, refuse over-cap (never truncate).
// Symlink-to-regular preserved (follow variant, statecap3/6/7
// policy; local helper until internal/statefile promotes).
func readInboxFileBounded(path string, capBytes int64) ([]byte, error) {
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

func (s *Store) readLocked() ([]Item, error) {
	data, err := readInboxFileBounded(s.path(), maxInboxBytes)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("inbox: read %s: %w", s.path(), err)
	}
	if len(data) == 0 {
		return nil, nil
	}
	var items []Item
	if err := json.Unmarshal(data, &items); err != nil {
		// Fail closed: a corrupt inbox must not be silently dropped
		// or overwritten with an empty list — the caller reports it
		// and the stored bytes stay for recovery.
		return nil, fmt.Errorf("inbox: corrupt %s: %w", s.path(), err)
	}
	return items, nil
}

func (s *Store) writeLocked(items []Item) error {
	data, err := json.MarshalIndent(items, "", " ")
	if err != nil {
		return fmt.Errorf("inbox: encode: %w", err)
	}
	data = append(data, '\n')
	// F10: the write cap matches the read cap, JSON envelope
	// included. Reject before the rename so the previous rows
	// stay readable and the count is unchanged.
	if len(data) > maxInboxBytes {
		return fmt.Errorf("inbox: encoded inbox %d bytes over %d byte cap; refusing to write (previous rows preserved)", len(data), maxInboxBytes)
	}
	// inboxsave1270: write through os.OpenRoot so a post-check
	// dir swap cannot escape either. Rename replaces a symlinked
	// inbox.json itself, never follows it.
	root, err := os.OpenRoot(s.dir)
	if err != nil {
		return fmt.Errorf("inbox: open dir: %w", err)
	}
	defer root.Close()
	var tmp *os.File
	var tmpName string
	for i := 0; i < 8; i++ {
		var suffix [8]byte
		if _, err := rand.Read(suffix[:]); err != nil {
			return fmt.Errorf("inbox: temp suffix: %w", err)
		}
		tmpName = ".inbox-" + hex.EncodeToString(suffix[:]) + ".tmp"
		tmp, err = root.OpenFile(tmpName, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err == nil {
			break
		}
		if !os.IsExist(err) {
			return fmt.Errorf("inbox: create temp: %w", err)
		}
	}
	if tmp == nil {
		return errors.New("inbox: temp file: too many collisions")
	}
	defer root.Remove(tmpName) // no-op after a successful rename
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("inbox: chmod temp: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("inbox: write temp: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("inbox: sync temp: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("inbox: close temp: %w", err)
	}
	if err := root.Rename(tmpName, "inbox.json"); err != nil {
		return fmt.Errorf("inbox: rename: %w", err)
	}
	// statecap26: O_NONBLOCK+IsDir — plain os.Open blocks forever
	// on a FIFO at the dir path (planted or swap-raced); best-effort
	// leg unchanged (skip sync, as on open error).
	if d, err := os.OpenFile(s.dir, os.O_RDONLY|syscall.O_NONBLOCK, 0); err == nil {
		if info, serr := d.Stat(); serr == nil && info.IsDir() {
			_ = d.Sync()
		}
		_ = d.Close()
	}
	return nil
}

// Exists reports whether the inbox file is present on disk. It takes
// no lock and creates nothing — a create-free probe for callers that
// should only touch the store when a row may already exist.
func (s *Store) Exists() bool {
	if s == nil || s.dir == "" {
		return false
	}
	_, err := os.Stat(s.path())
	return err == nil
}

// Load returns the current inbox rows in arrival order.
func (s *Store) Load() ([]Item, error) {
	unlock, err := s.lock()
	if err != nil {
		return nil, err
	}
	defer unlock()
	return s.readLocked()
}

// Append queues item unless an item with the same UpdateID is already
// present (dedupe — re-delivered update). It returns false for a
// duplicate. The row is durable on return: the caller may then
// confirm the update offset past it.
func (s *Store) Append(item Item) (bool, error) {
	if item.UpdateID == 0 {
		return false, errors.New("inbox: item has no update_id")
	}
	if item.Status == "" {
		item.Status = StatusQueued
	}
	if item.Kind == "" {
		item.Kind = KindText
	}
	if item.ReceivedAt.IsZero() {
		item.ReceivedAt = time.Now()
	}
	unlock, err := s.lock()
	if err != nil {
		return false, err
	}
	defer unlock()
	items, err := s.readLocked()
	if err != nil {
		return false, err
	}
	for _, it := range items {
		if it.UpdateID == item.UpdateID {
			return false, nil
		}
	}
	items = append(items, item)
	if err := s.writeLocked(items); err != nil {
		return false, err
	}
	return true, nil
}

// SetStatus transitions one row. Unknown update id is a no-op
// (returns false). Setting done drops the row only when it carries no
// payload the owner may still need — S2 keeps done rows until a
// prune; they are history, not queue.
func (s *Store) SetStatus(updateID int64, st Status) (bool, error) {
	unlock, err := s.lock()
	if err != nil {
		return false, err
	}
	defer unlock()
	items, err := s.readLocked()
	if err != nil {
		return false, err
	}
	for i := range items {
		if items[i].UpdateID == updateID {
			if items[i].Status == st {
				return true, nil
			}
			items[i].Status = st
			return true, s.writeLocked(items)
		}
	}
	return false, nil
}

// Next returns the first queued row (arrival order = update order in
// the file; rows are appended in that order).
func (s *Store) Next() (Item, bool, error) {
	unlock, err := s.lock()
	if err != nil {
		return Item{}, false, err
	}
	defer unlock()
	items, err := s.readLocked()
	if err != nil {
		return Item{}, false, err
	}
	for _, it := range items {
		if it.Status == StatusQueued {
			return it, true, nil
		}
	}
	return Item{}, false, nil
}

// Queued counts rows still WAITING for a turn (status queued only) —
// the queue position a new arrival is told ("Queued #N"). A running
// row (a formerly-queued message whose turn is running now) is not
// ahead of a new arrival (S2 fix round 1, P3).
func (s *Store) Queued() (int, error) {
	unlock, err := s.lock()
	if err != nil {
		return 0, err
	}
	defer unlock()
	items, err := s.readLocked()
	if err != nil {
		return 0, err
	}
	n := 0
	for _, it := range items {
		if it.Status == StatusQueued {
			n++
		}
	}
	return n, nil
}

// Pending counts queued + running rows (what the owner still has to
// wait for).
func (s *Store) Pending() (int, error) {
	unlock, err := s.lock()
	if err != nil {
		return 0, err
	}
	defer unlock()
	items, err := s.readLocked()
	if err != nil {
		return 0, err
	}
	n := 0
	for _, it := range items {
		if it.Status == StatusQueued || it.Status == StatusRunning {
			n++
		}
	}
	return n, nil
}

// Prune drops FINISHED rows only (S2 fix round 1, P3): a live row
// (queued or running) is never dropped — a queued message still waiting
// for its turn is exactly the crash-recovery data the inbox exists for.
// max <= 0 drops every done row; max > 0 keeps at most the newest max
// done rows (finished history is bounded, the live queue is not).
// Returns how many rows were removed.
func (s *Store) Prune(max int) (int, error) {
	unlock, err := s.lock()
	if err != nil {
		return 0, err
	}
	defer unlock()
	items, err := s.readLocked()
	if err != nil {
		return 0, err
	}
	live := make([]Item, 0, len(items))
	var done []Item
	for _, it := range items {
		if it.Status == StatusDone {
			done = append(done, it)
			continue
		}
		live = append(live, it)
	}
	if max > 0 && len(done) > max {
		done = done[len(done)-max:]
	} else if max <= 0 {
		done = nil
	}
	kept := make([]Item, 0, len(live)+len(done))
	kept = append(kept, live...)
	kept = append(kept, done...)
	removed := len(items) - len(kept)
	if removed == 0 {
		return 0, nil
	}
	if err := s.writeLocked(kept); err != nil {
		return 0, err
	}
	return removed, nil
}
