package room

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
)

// Store is the durable room store: one metadata file (<id>.json)
// and one transcript file (<id>.jsonl) per room, both 0600 in a
// 0700 directory. Every write is atomic — temp file in the same
// directory, fsync, rename, dir fsync — including transcript
// appends, which rewrite the whole JSONL (rooms are small and
// budget-bounded, so the rewrite is bounded too; in exchange a
// crash can never leave a torn final line).
type Store struct {
	dir string
	mu  sync.Mutex
}

// NewStore returns a store rooted at dir (created lazily, 0700, on
// first write; reads of a missing directory report no rooms).
func NewStore(dir string) *Store { return &Store{dir: dir} }

// Dir returns the store directory.
func (s *Store) Dir() string { return s.dir }

func (s *Store) metaPath(id string) string { return filepath.Join(s.dir, id+".json") }
func (s *Store) logPath(id string) string  { return filepath.Join(s.dir, id+".jsonl") }
func (s *Store) lockPath(id string) string { return filepath.Join(s.dir, id+".lock") }

// checkRoomDir refuses a symlinked/non-directory store dir
// (roomsave1288): the read legs followed a planted symlinked
// rooms dir and loaded planted metadata/transcript from
// outside, and path-based writeAtomic after ensureDir landed
// room files outside if the dir was swapped post-check
// (ensureDir's chmodDirNoFollow already refused the planted
// write leg, statecap29). An absent dir is not an error
// unless mustExist. A symlinked ancestor above the store
// dir, including dataDir itself, is still allowed. Behaviour
// change: a legitimately symlinked rooms dir now refuses
// load too (write already refused); point dataDir at the
// real dir (consistent filesave1280..provsave1287).
func checkRoomDir(dir string, mustExist bool) error {
	// Clean strips a trailing slash that would make Lstat
	// follow the final symlink instead of reporting it.
	info, err := os.Lstat(filepath.Clean(dir))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) && !mustExist {
			return nil
		}
		return fmt.Errorf("room: stat store dir %q: %w", dir, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("room: store dir %q is not a directory (symlink refused)", dir)
	}
	return nil
}

// Create persists a new room with an empty transcript. It fails if
// the id already exists — rooms are never silently overwritten.
func (s *Store) Create(r Room) error {
	// Validate inside the store: a caller-supplied ID must never
	// reach a filesystem path unchecked (path traversal).
	if err := r.validate(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureDir(); err != nil {
		return err
	}
	if _, err := os.Stat(s.metaPath(r.ID)); err == nil {
		return fmt.Errorf("room: %q already exists", r.ID)
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("room: stat %s: %w", r.ID, err)
	}
	if err := s.writeTranscript(r.ID, nil); err != nil {
		return err
	}
	return s.writeMeta(r)
}

// Get loads a room and its full transcript. The metadata is
// re-validated on read: a hand-edited file cannot smuggle in a
// second lead, a model-backed router or a deeper depth.
func (s *Store) Get(id string) (Room, []Message, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.getLocked(id)
}

func (s *Store) getLocked(id string) (Room, []Message, error) {
	r, err := s.readMeta(id)
	if err != nil {
		return Room{}, nil, err
	}
	msgs, err := s.readTranscript(id)
	if err != nil {
		return Room{}, nil, err
	}
	// Crash-consistent accounting: transcript and metadata are two
	// atomic renames (transcript first), so a crash between them
	// leaves metadata behind the transcript. Reconcile from the
	// transcript sum — spent budget is never re-spendable — and
	// derive exhausted status when the reconciled total reaches
	// the budget. (Status stays exhausted if already recorded:
	// an estimate-refusal stop is terminal below budget.)
	sum := 0
	for _, m := range msgs {
		if m.TotalTokens > 0 {
			sum += m.TotalTokens
		}
	}
	if sum > r.TokensUsed {
		r.TokensUsed = sum
	}
	if r.TokensUsed >= r.TokenBudget {
		r.Status = StatusBudgetExhausted
	}
	return r, msgs, nil
}

// maxRoomMetaBytes caps <id>.json metadata (statecap15 r263):
// validate() bounds members (<=8) and personas (<=2000 runes),
// but provider/model strings are uncapped there, so 1MiB is
// generous while still bounded. Plain os.ReadFile blocked
// forever on a FIFO at this path and loaded an arbitrarily
// large file; over-cap/non-regular maps onto the existing
// read-error leg (missing stays ErrNotFound). Symlink-to-
// regular preserved (follow variant; local helper until
// internal/statefile promotes to main).
const maxRoomMetaBytes = 1 << 20

func readRoomMetaBounded(path string) ([]byte, error) {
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
		return nil, fmt.Errorf("room metadata %q is not a regular file; refusing to load", path)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxRoomMetaBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxRoomMetaBytes {
		return nil, fmt.Errorf("room metadata %q over the %d byte cap; refusing to load", path, maxRoomMetaBytes)
	}
	return data, nil
}

// readMeta loads and re-validates one room's metadata only.
func (s *Store) readMeta(id string) (Room, error) {
	if !nameRe.MatchString(id) {
		return Room{}, fmt.Errorf("room: id %q must match %s", id, nameRe)
	}
	// roomsave1288: refuse a symlinked/non-directory store
	// dir before the bounded read follows it outside.
	// Absent dir stays ErrNotFound via the read below.
	if err := checkRoomDir(s.dir, false); err != nil {
		return Room{}, err
	}
	data, err := readRoomMetaBounded(s.metaPath(id))
	if os.IsNotExist(err) {
		return Room{}, fmt.Errorf("%w: %q", ErrNotFound, id)
	}
	if err != nil {
		return Room{}, fmt.Errorf("room: read %s metadata: %w", id, err)
	}
	var r Room
	if err := json.Unmarshal(data, &r); err != nil {
		return Room{}, fmt.Errorf("room: parse %s metadata: %w", id, err)
	}
	if r.ID != id {
		return Room{}, fmt.Errorf("room: metadata id %q does not match file %q", r.ID, id)
	}
	if err := r.validate(); err != nil {
		return Room{}, err
	}
	return r, nil
}

// ListEntry is one room in a listing: either its metadata, or the
// error that makes it unreadable (Err != nil, Room zero). One
// corrupt room never breaks the whole list.
type ListEntry struct {
	ID   string
	Room Room
	Err  error
}

// ListEntries returns every room sorted by id, reading metadata
// only (no transcript scan). Corrupt rooms are reported inline as
// entries with Err set. A missing store directory is an empty
// list, not an error. Note TokensUsed here is the metadata value;
// Get reconciles it against the transcript.
func (s *Store) ListEntries() ([]ListEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	// roomsave1288: refuse a symlinked/non-directory store
	// dir; absent stays the empty list below.
	if err := checkRoomDir(s.dir, false); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(s.dir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("room: list %s: %w", s.dir, err)
	}
	var out []ListEntry
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".json") {
			continue
		}
		id := strings.TrimSuffix(name, ".json")
		r, err := s.readMeta(id)
		out = append(out, ListEntry{ID: id, Room: r, Err: err})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// List returns the readable rooms' metadata, sorted by id,
// skipping corrupt rooms (see ListEntries to see them).
func (s *Store) List() ([]Room, error) {
	entries, err := s.ListEntries()
	if err != nil {
		return nil, err
	}
	var rooms []Room
	for _, e := range entries {
		if e.Err == nil {
			rooms = append(rooms, e.Room)
		}
	}
	return rooms, nil
}

// Save persists updated metadata + transcript atomically. The
// engine calls it after every step, so the durable transcript is
// never behind the conversation.
func (s *Store) Save(r Room, msgs []Message) error {
	// Validate inside the store (ID traversal, negative
	// TokensUsed, role smuggling) — never trust the caller.
	if err := r.validate(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureDir(); err != nil {
		return err
	}
	if err := s.writeTranscript(r.ID, msgs); err != nil {
		return err
	}
	return s.writeMeta(r)
}

// Lock takes the room's cross-process lock (non-blocking flock) so
// two CLI invocations cannot interleave rounds in one room. The
// returned func releases it. A busy room is a clear error, never a
// queue: the operator retries when the other round finishes.
func (s *Store) Lock(id string) (func(), error) {
	if !nameRe.MatchString(id) {
		return nil, fmt.Errorf("room: id %q must match %s", id, nameRe)
	}
	s.mu.Lock()
	err := s.ensureDir()
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	// statecap23 r272: O_NOFOLLOW + regular-only (see review).
	// A plant is refused here, never reported as busy.
	f, err := os.OpenFile(s.lockPath(id), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, fmt.Errorf("room: open lock for %q: %w", id, err)
	}
	if info, serr := f.Stat(); serr != nil || !info.Mode().IsRegular() {
		_ = f.Close()
		return nil, fmt.Errorf("room: lock for %q is not a regular file; refusing", id)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, fmt.Errorf("room: %q is busy (another round is running)", id)
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	}, nil
}

func (s *Store) ensureDir() error {
	// roomsave1288: refuse a planted symlinked/non-directory
	// store dir BEFORE MkdirAll (which silently accepts a
	// symlink to a directory), then re-check after creation.
	// Absent dir is created as before; a symlinked ancestor
	// above the store dir still works.
	if err := checkRoomDir(s.dir, false); err != nil {
		return err
	}
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return fmt.Errorf("room: create store dir: %w", err)
	}
	if err := checkRoomDir(s.dir, true); err != nil {
		return err
	}
	// MkdirAll does not tighten an existing directory; the store
	// holds transcripts, so enforce 0700 like the memory store.
	if err := chmodDirNoFollow(s.dir, 0o700); err != nil {
		return fmt.Errorf("room: chmod store dir: %w", err)
	}
	return nil
}

func (s *Store) writeMeta(r Room) error {
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return fmt.Errorf("room: encode metadata: %w", err)
	}
	return writeAtomic(s.metaPath(r.ID), append(data, '\n'))
}

// maxRoomTranscriptBytes caps the whole <id>.jsonl transcript
// (statecap34 r283): the per-line caps alone left total size
// and message count unbounded, so a planted/hand-grown
// transcript loaded unbounded into memory on every Get.
// 64 MiB aligns the audit/tooljournal/review-transcript caps
// and is generous vs the budget-bounded writer (1024 replies
// at MaxReplyBytes); over-cap is refused, never truncated.
const maxRoomTranscriptBytes = 64 << 20

func (s *Store) writeTranscript(id string, msgs []Message) error {
	var buf bytes.Buffer
	for _, m := range msgs {
		if m.PromptTokens < 0 || m.CompletionTokens < 0 || m.TotalTokens < 0 {
			return fmt.Errorf("room: transcript seq %d has negative token counts", m.Seq)
		}
		line, err := json.Marshal(m)
		if err != nil {
			return fmt.Errorf("room: encode transcript: %w", err)
		}
		// Cap line size on save (well under the reader's scanner
		// cap) so one huge message can never brick the room:
		// reject before writing anything, prior transcript intact.
		if len(line)+1 > MaxTranscriptLineBytes {
			return fmt.Errorf("room: transcript seq %d line is %d bytes, max %d", m.Seq, len(line)+1, MaxTranscriptLineBytes)
		}
		// Same total cap the reader enforces (statecap34):
		// Save must never create a transcript Get refuses.
		// Reject before writing anything, prior intact.
		if buf.Len()+len(line)+1 > maxRoomTranscriptBytes {
			return fmt.Errorf("room: transcript over the %d byte cap; refusing to save", maxRoomTranscriptBytes)
		}
		buf.Write(line)
		buf.WriteByte('\n')
	}
	return writeAtomic(s.logPath(id), buf.Bytes())
}

func (s *Store) readTranscript(id string) ([]Message, error) {
	// roomsave1288: refuse a symlinked/non-directory store
	// dir (incl. swapped after readMeta) before following it.
	if err := checkRoomDir(s.dir, false); err != nil {
		return nil, err
	}
	// statecap25 r274: O_NONBLOCK + regular-only — plain os.Open
	// blocked forever on a writer-less FIFO at <id>.jsonl, before
	// the scanner line cap could run. Symlink-to-regular preserved
	// (metadata follow-variant precedent); refusal takes the
	// existing read-error leg, missing stays the tamper error.
	f, err := os.OpenFile(s.logPath(id), os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err == nil {
		if info, serr := f.Stat(); serr != nil || !info.Mode().IsRegular() {
			_ = f.Close()
			if serr != nil {
				return nil, fmt.Errorf("room: read %s transcript: %w", id, serr)
			}
			return nil, fmt.Errorf("room: read %s transcript: not a regular file; refusing to load", id)
		}
	}
	if os.IsNotExist(err) {
		// Create writes transcript before metadata, so meta
		// without transcript means deletion/tamper — an error,
		// never silently empty history with seq restarting at 1.
		return nil, fmt.Errorf("room: %q transcript is missing (metadata present, history gone)", id)
	}
	if err != nil {
		return nil, fmt.Errorf("room: read %s transcript: %w", id, err)
	}
	defer f.Close()
	// statecap34 r283: bound the TOTAL transcript, not only
	// each line — cap+1 read, over-cap refused into the
	// existing read-error leg, never truncated or repaired.
	data, err := io.ReadAll(io.LimitReader(f, maxRoomTranscriptBytes+1))
	if err != nil {
		return nil, fmt.Errorf("room: read %s transcript: %w", id, err)
	}
	if int64(len(data)) > maxRoomTranscriptBytes {
		return nil, fmt.Errorf("room: read %s transcript: over the %d byte cap; refusing to load", id, maxRoomTranscriptBytes)
	}
	var msgs []Message
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 0, 64*1024), 4<<20)
	line := 0
	for sc.Scan() {
		line++
		if strings.TrimSpace(sc.Text()) == "" {
			continue
		}
		var m Message
		if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
			return nil, fmt.Errorf("room: parse %s transcript line %d: %w", id, line, err)
		}
		msgs = append(msgs, m)
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("room: read %s transcript: %w", id, err)
	}
	return msgs, nil
}

// writeAtomic writes data to path via a 0600 temp file in the same
// directory + fsync + rename + dir fsync (the subagent/memory
// store pattern). roomsave1288: the temp+rename runs through
// os.OpenRoot after checkRoomDir, so a store dir swapped for a
// symlink after ensureDir cannot land the file outside the
// intended dir; rename replaces a symlinked target file itself,
// never follows it.
func writeAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := checkRoomDir(dir, true); err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return fmt.Errorf("room: open store dir %q: %w", dir, err)
	}
	defer root.Close()
	var tmp *os.File
	var tmpName string
	for i := 0; i < 8; i++ {
		var suffix [8]byte
		if _, err := rand.Read(suffix[:]); err != nil {
			return fmt.Errorf("room: create temp file: %w", err)
		}
		tmpName = ".room-" + hex.EncodeToString(suffix[:]) + ".tmp"
		tmp, err = root.OpenFile(tmpName, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err == nil {
			break
		}
		if !errors.Is(err, os.ErrExist) {
			return fmt.Errorf("room: create temp file: %w", err)
		}
	}
	if tmp == nil {
		return fmt.Errorf("room: create temp file: %w", os.ErrExist)
	}
	defer root.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return fmt.Errorf("room: chmod temp file: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return fmt.Errorf("room: write temp file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return fmt.Errorf("room: sync temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("room: close temp file: %w", err)
	}
	if err := root.Rename(tmpName, filepath.Base(path)); err != nil {
		return fmt.Errorf("room: rename temp file: %w", err)
	}
	// Dir fsync through the anchored root (roomsave1288; the
	// statecap26 FIFO-at-dir-path leg is subsumed: a non-dir
	// dir is refused by checkRoomDir above). Best-effort, as
	// before.
	if d, err := root.Open("."); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}

// chmodDirNoFollow chmods a plain directory via a NOFOLLOW
// non-blocking fd (statecap29 r278): a symlinked/non-dir plant at
// the final component is refused, never followed, and the inode
// checked is the inode chmodded. Symlinked ancestors still work.
func chmodDirNoFollow(dir string, perm os.FileMode) error {
	d, err := os.OpenFile(dir, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer d.Close()
	if info, err := d.Stat(); err != nil {
		return err
	} else if !info.IsDir() {
		return fmt.Errorf("%q is not a directory; refusing to chmod", dir)
	}
	return d.Chmod(perm)
}
