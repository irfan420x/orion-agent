// Package memory — FileStore implementation.
//
// FileStore is a Store backed by a single JSON file under a data
// directory. All state lives in memory under a sync.RWMutex and is
// persisted atomically (temp file in the same directory + fsync +
// rename + directory fsync) after every mutation, so a crash mid-write
// never leaves a torn memory.json behind and a completed rename is
// durable. The file is created with mode 0600 and the directory with
// mode 0700.
//
// Mutations are operation-rebased under flock (locks contract r58
// S1, slice 5): each op takes memory.json.lock via internal/filelock,
// re-reads fresh disk state, applies only its own delta, writes
// atomically, and refreshes the in-memory snapshot from the merged
// result. Daemon + CLI processes therefore cannot lose each other's
// facts/messages or resurrect deletes by saving a stale snapshot.
// Reads stay in-memory and may be stale until the next mutating op
// or restart (contract §2, stated).
package memory

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/irfan/orion/internal/filelock"
	"github.com/irfan/orion/internal/model"
)

// MaxMessages is the cap on retained conversation history. Older
// messages are dropped first-in-first-out when the cap is exceeded.
const MaxMessages = 200

// memoryFileName is the single persistence file inside the data dir.
const memoryFileName = "memory.json"

var (
	// ErrClosed is returned by every operation on a store after Close.
	ErrClosed = errors.New("memory: store is closed")
	// ErrEmptyKey is returned when a fact key is empty.
	ErrEmptyKey = errors.New("memory: fact key must not be empty")
	// ErrStateTooLarge is returned when the encoded state would
	// exceed the read cap even after history compaction (F09).
	// The write is refused whole: the previous good file and
	// the in-memory state are preserved.
	ErrStateTooLarge = errors.New("memory: encoded state over byte cap")
)

// persisted is the on-disk JSON shape for a FileStore.
type persisted struct {
	Version  int             `json:"version"`
	Facts    []Fact          `json:"facts"`
	Messages []model.Message `json:"messages"`
}

// FileStore implements Store backed by one JSON file.
type FileStore struct {
	mu       sync.RWMutex
	dataDir  string
	filePath string
	facts    map[string]Fact
	messages []model.Message
	closed   bool
	// pending holds mutation deltas whose persist failed
	// not-landed (contract §2/§3 S1, D6(i)): the op returned an
	// error and in-memory state rolled back to the last disk
	// state, and Save/Close (or the next mutating op, ahead of
	// its own delta) retry only these deltas under flock —
	// never a whole snapshot. With nothing pending, Save/Close
	// are no-ops (locks P0 slice 1, contract §2.5): a read-only
	// open or a refused second instance must never rewrite
	// memory.json from its stale snapshot.
	pending []pendingMemoryOp
}

// pendingMemoryOp is one FileStore mutation delta, rebased onto
// fresh disk state at flush time.
type pendingMemoryOp struct {
	kind  memoryOpKind
	key   string          // AddFact/DeleteFact, trimmed
	value string          // AddFact
	at    time.Time       // AddFact timestamp, fixed at op time
	msg   model.Message   // AddMessage
	msgs  []model.Message // ReplaceMessages, defensive copy
}

type memoryOpKind int

const (
	memoryOpAddFact memoryOpKind = iota
	memoryOpDeleteFact
	memoryOpAddMessage
	memoryOpReplaceMessages
	memoryOpClearMessages
)

// memorySyncDir is the directory-fsync seam for the ambiguous-
// landed pair (contract §5 S1): a dir-fsync error after a
// successful rename means the write landed and must return nil.
// Tests swap it; production is syncDir.
var memorySyncDir = syncDir

// Per-path in-process mutexes, canonicalised and refcounted.
// filelock's registry errors a second Acquire of a held path by
// name (ErrHeldInProcess), assuming planned seams serialize
// same-file same-process contention on the store mu — but
// FileStore's mu is per-instance, so two instances on one path in
// one process queue here instead of erroring. Order everywhere:
// s.mu -> path mu -> flock (contract §2). No callbacks run under
// any of these locks, so no nesting path exists.
type fileStorePathMu struct {
	mu   sync.Mutex
	refs int
}

var fileStorePathMus = struct {
	sync.Mutex
	byPath map[string]*fileStorePathMu
}{byPath: map[string]*fileStorePathMu{}}

// lockPath takes the per-path in-process mu for this store's file
// and returns its release func. Callers must hold s.mu (write).
func (s *FileStore) lockPath() func() {
	dir := s.dataDir
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		dir = resolved
	} else if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	key := filepath.Join(dir, memoryFileName)
	fileStorePathMus.Lock()
	entry, ok := fileStorePathMus.byPath[key]
	if !ok {
		entry = &fileStorePathMu{}
		fileStorePathMus.byPath[key] = entry
	}
	entry.refs++
	fileStorePathMus.Unlock()
	entry.mu.Lock()
	return func() {
		entry.mu.Unlock()
		fileStorePathMus.Lock()
		entry.refs--
		if entry.refs == 0 {
			delete(fileStorePathMus.byPath, key)
		}
		fileStorePathMus.Unlock()
	}
}

// Compile-time check that FileStore satisfies Store.
var _ Store = (*FileStore)(nil)

// checkFileStoreDir refuses a symlinked/non-directory data dir
// (filesave1280): MkdirAll is a no-op on a planted symlink dir,
// after which the bounded read, the memory.json.lock flock and
// the temp+rename write all landed in the resolved target,
// outside the intended dir (same CreateTemp+Rename class as
// sidesave1268..typedsave1279; per-chat chats/<id> is
// app-constructed, so a planted link there is a real escape).
// An absent dir is not an error unless mustExist; creation
// re-checks after MkdirAll. A symlinked ancestor above the final
// dir, and a plain shared dir such as $HOME, are still allowed.
// Behaviour change: a legitimately symlinked final data dir now
// refuses at open (callers in app.Build fail closed) instead of
// silently writing through the link.
func checkFileStoreDir(dir string, mustExist bool) error {
	// memclean1315: Clean first — Lstat("link/")/Lstat("link/.")
	// report the target dir, skipping the filesave1280 refusal.
	info, err := os.Lstat(filepath.Clean(dir))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) && !mustExist {
			return nil
		}
		return fmt.Errorf("memory: stat data dir %q: %w", dir, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("memory: data dir %q is not a directory (symlink refused)", dir)
	}
	return nil
}

// NewFileStore opens (or creates) a FileStore rooted at dataDir. It
// creates the directory (0700) when missing and loads memory.json when
// present. A corrupt existing file is an error — it is never silently
// discarded. An empty file is treated as a fresh store.
//
// Only directories this call actually creates get their mode enforced
// (0700). A pre-existing directory is left exactly as it is: the user
// may point data_dir at $HOME or another shared directory, and
// silently chmodding that would be a permissions surprise.
func NewFileStore(dataDir string) (*FileStore, error) {
	if strings.TrimSpace(dataDir) == "" {
		return nil, errors.New("memory: data directory must not be empty")
	}
	if err := checkFileStoreDir(dataDir, false); err != nil {
		return nil, err
	}
	// Record which ancestors do not exist yet, before MkdirAll
	// creates them: only those get chmodded to 0700 below. A Stat
	// failure other than "not exist" stops the walk and lets
	// MkdirAll surface the real error.
	var created []string
	for d := dataDir; ; d = filepath.Dir(d) {
		if _, err := os.Stat(d); err == nil {
			break
		} else if !errors.Is(err, os.ErrNotExist) {
			break
		}
		created = append(created, d)
		if parent := filepath.Dir(d); parent == d {
			break
		}
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, fmt.Errorf("memory: create data dir %q: %w", dataDir, err)
	}
	if err := checkFileStoreDir(dataDir, true); err != nil {
		return nil, err
	}
	// MkdirAll applies the mode subject to umask, so enforce 0700
	// exactly — but only on the directories this call created.
	for _, d := range created {
		if err := chmodDirNoFollow(d, 0o700); err != nil {
			return nil, fmt.Errorf("memory: chmod data dir %q: %w", d, err)
		}
	}

	fs := &FileStore{
		dataDir:  dataDir,
		filePath: filepath.Join(dataDir, memoryFileName),
		facts:    make(map[string]Fact),
		messages: []model.Message{},
	}

	facts, messages, err := fs.readDiskState()
	if errors.Is(err, errStateFileOverCap) {
		// F09: a pre-cap-fix writer could land a memory.json
		// the reader now refuses. Recover it at open (copy
		// kept, history compacted to fit) instead of bricking
		// the store on every restart.
		facts, messages, err = fs.recoverOversizeState()
	}
	if err != nil {
		return nil, err
	}
	fs.facts = facts
	fs.messages = messages
	return fs, nil
}

// readDiskState reads and parses memory.json. A missing or empty
// file is an empty base (first run). A corrupt or newer-version
// file is an error — never silently discarded or overwritten
// (contract §2.2, at open and at reload-under-flock alike).
func (s *FileStore) readDiskState() (map[string]Fact, []model.Message, error) {
	if err := checkFileStoreDir(s.dataDir, true); err != nil {
		return nil, nil, err
	}
	facts := make(map[string]Fact)
	messages := []model.Message{}
	data, err := readMemoryFileBounded(s.filePath, maxMemoryFileBytes)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return facts, messages, nil
		}
		return nil, nil, fmt.Errorf("memory: read %q: %w", s.filePath, err)
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return facts, messages, nil
	}
	return parsePersistedState(data, s.filePath)
}

// parsePersistedState parses one memory.json payload (normal
// read and oversize recovery share it).
func parsePersistedState(data []byte, path string) (map[string]Fact, []model.Message, error) {
	facts := make(map[string]Fact)
	messages := []model.Message{}
	var p persisted
	if err := json.Unmarshal(data, &p); err != nil {
		return nil, nil, fmt.Errorf("memory: corrupt file %q: %w", path, err)
	}
	// Only version 1 (and version 0, written before the field existed)
	// is understood. A newer version means the file was written by a
	// newer Orion; refuse rather than silently misreading it.
	if p.Version != 0 && p.Version != 1 {
		return nil, nil, fmt.Errorf("memory: unsupported memory file version %d in %q (supported: 0, 1)", p.Version, path)
	}
	for _, f := range p.Facts {
		// Store the trimmed key: a fact saved as " key " must be
		// the same fact as "key", including for files written
		// before keys were trimmed on write.
		f.Key = strings.TrimSpace(f.Key)
		if f.Key == "" {
			continue
		}
		facts[f.Key] = f
	}
	if p.Messages != nil {
		messages = p.Messages
		// Enforce the cap on load, keeping the most recent messages.
		// Copy on truncate: re-slicing would keep the dropped
		// messages alive via the backing array.
		if len(messages) > MaxMessages {
			trimmed := make([]model.Message, MaxMessages)
			copy(trimmed, messages[len(messages)-MaxMessages:])
			messages = trimmed
		}
	}
	return facts, messages, nil
}

// AddFact inserts a fact or updates an existing one. On update the
// original CreatedAt is preserved and UpdatedAt is refreshed. An empty
// key is an error. The key is stored trimmed, so " key " and "key"
// are the same fact. The change is persisted immediately.
func (s *FileStore) AddFact(key, value string) error {
	key = strings.TrimSpace(key)
	if key == "" {
		return ErrEmptyKey
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.checkOpenLocked(); err != nil {
		return err
	}
	return s.mutateLocked(pendingMemoryOp{
		kind: memoryOpAddFact, key: key, value: value, at: time.Now().UTC(),
	})
}

// GetFact returns the fact for key, and whether it was found. The
// key is trimmed before lookup, matching how AddFact stores it.
func (s *FileStore) GetFact(key string) (Fact, bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.checkOpenLocked(); err != nil {
		return Fact{}, false, err
	}
	fact, ok := s.facts[strings.TrimSpace(key)]
	return fact, ok, nil
}

// DeleteFact removes a fact. Deleting a key that does not exist is a
// no-op and not an error. The key is trimmed before lookup, matching
// how AddFact stores it. The delete is issued against fresh disk
// state even when the key is absent locally (it may have been added
// by another process after load); absent on disk too is a no-op
// success with no write. The change is persisted immediately.
func (s *FileStore) DeleteFact(key string) error {
	key = strings.TrimSpace(key)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.checkOpenLocked(); err != nil {
		return err
	}
	if key == "" {
		return nil
	}
	return s.mutateLocked(pendingMemoryOp{kind: memoryOpDeleteFact, key: key})
}

// SearchFacts returns facts whose key or value contains query as a
// case-insensitive substring, most recently updated first. An empty
// query matches every fact.
func (s *FileStore) SearchFacts(query string) ([]Fact, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.checkOpenLocked(); err != nil {
		return nil, err
	}
	q := strings.ToLower(query)
	out := make([]Fact, 0, len(s.facts))
	for _, f := range s.facts {
		if q == "" ||
			strings.Contains(strings.ToLower(f.Key), q) ||
			strings.Contains(strings.ToLower(f.Value), q) {
			out = append(out, f)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].UpdatedAt.Equal(out[j].UpdatedAt) {
			return out[i].Key < out[j].Key
		}
		return out[i].UpdatedAt.After(out[j].UpdatedAt)
	})
	return out, nil
}

// ListFacts returns all facts sorted by key.
func (s *FileStore) ListFacts() ([]Fact, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.checkOpenLocked(); err != nil {
		return nil, err
	}
	out := make([]Fact, 0, len(s.facts))
	for _, f := range s.facts {
		out = append(out, f)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out, nil
}

// AddMessage appends a message to conversation history, dropping the
// oldest messages so history never exceeds MaxMessages. The change
// is persisted immediately.
func (s *FileStore) AddMessage(msg model.Message) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.checkOpenLocked(); err != nil {
		return err
	}
	return s.mutateLocked(pendingMemoryOp{kind: memoryOpAddMessage, msg: msg})
}

// RecentMessages returns the last n messages in chronological order.
// n <= 0 returns the whole retained history (at most MaxMessages).
func (s *FileStore) RecentMessages(n int) ([]model.Message, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.checkOpenLocked(); err != nil {
		return nil, err
	}
	if n <= 0 || n >= len(s.messages) {
		out := make([]model.Message, len(s.messages))
		copy(out, s.messages)
		return out, nil
	}
	out := make([]model.Message, n)
	copy(out, s.messages[len(s.messages)-n:])
	return out, nil
}

// ReplaceMessages replaces the whole retained conversation history
// with a copy of msgs, enforcing the MaxMessages cap (oldest dropped
// first, same as AddMessage). A nil msgs clears the history. Per
// contract D3(i) the replacement applies to fresh disk state as-is
// (concurrent appends since load are dropped; facts are preserved
// from fresh state). The change is persisted immediately.
func (s *FileStore) ReplaceMessages(msgs []model.Message) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.checkOpenLocked(); err != nil {
		return err
	}
	cp := make([]model.Message, len(msgs))
	copy(cp, msgs)
	return s.mutateLocked(pendingMemoryOp{kind: memoryOpReplaceMessages, msgs: cp})
}

// ClearMessages empties conversation history. The change is persisted
// immediately.
func (s *FileStore) ClearMessages() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.checkOpenLocked(); err != nil {
		return err
	}
	return s.mutateLocked(pendingMemoryOp{kind: memoryOpClearMessages})
}

// Save persists any mutation whose immediate save failed. With
// nothing pending it is a no-op and never rewrites the file
// (locks P0 slice 1): a read-only CLI command or a refused second
// poller exiting through Save/Close must leave memory.json
// byte-identical instead of overwriting live state with its
// Build-time snapshot.
func (s *FileStore) Save() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.checkOpenLocked(); err != nil {
		return err
	}
	if len(s.pending) == 0 {
		return nil
	}
	return s.flushLocked(s.pending)
}

// Close persists any pending mutation (see Save: clean = no-op,
// file untouched) and marks the store closed. Every subsequent
// operation returns ErrClosed. Close is idempotent.
//
// If the final save fails, Close returns the error and the store stays
// open, so the save can be retried (call Save or Close again) instead
// of silently losing the in-memory state. One consequence callers must
// know about: a caller that calls Save and then Close (as
// Agent.Shutdown does) sees the same save failure reported twice —
// once from each call — because each call genuinely re-attempts the
// save. The store cannot dedupe that: it has no way to know the error
// was already reported to the caller, and swallowing the error in
// Close would hide a failed persist from callers that only call
// Close. Deduping the double report belongs to the caller.
func (s *FileStore) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	if len(s.pending) > 0 {
		if err := s.flushLocked(s.pending); err != nil {
			return err
		}
	}
	s.closed = true
	return nil
}

// checkOpenLocked reports ErrClosed when the store is closed.
// Callers must hold s.mu (read or write).
func (s *FileStore) checkOpenLocked() error {
	if s.closed {
		return ErrClosed
	}
	return nil
}

// mutateLocked queues op behind any pending deltas and flushes
// the whole queue in order, so a later op never lands ahead of an
// earlier failed one. On a not-landed failure the queue stays
// pending for Save/Close/next-op retry. Callers hold s.mu (write).
func (s *FileStore) mutateLocked(op pendingMemoryOp) error {
	ops := make([]pendingMemoryOp, 0, len(s.pending)+1)
	ops = append(ops, s.pending...)
	ops = append(ops, op)
	if err := s.flushLocked(ops); err != nil {
		s.pending = ops
		return err
	}
	return nil
}

// flushLocked rebases ops onto fresh disk state under flock
// (contract §2): per-path mu, then memory.json.lock (10s bound),
// re-read, apply only the ops' deltas, atomic write, refresh
// in-memory from the merged result. No net change (e.g. delete
// absent everywhere) writes nothing. A corrupt/newer-version
// reload refuses with the file byte-identical and in-memory state
// kept. A not-landed persist error rolls in-memory back to the
// last disk state and returns the error (ops stay pending at the
// caller); a landed write (post-rename dir-fsync error) returns
// nil with a warning log and clears pending. Callers hold s.mu.
func (s *FileStore) flushLocked(ops []pendingMemoryOp) error {
	// Refuse a dir swapped for a symlink after open before the
	// flock creates memory.json.lock in the resolved target.
	if err := checkFileStoreDir(s.dataDir, true); err != nil {
		return err
	}
	unlockPath := s.lockPath()
	defer unlockPath()
	lock, err := filelock.Acquire(context.Background(), s.filePath)
	if err != nil {
		return err
	}
	defer lock.Release()
	facts, messages, err := s.readDiskState()
	if err != nil {
		return err
	}
	// Rollback snapshot: last disk state, before deltas apply.
	origFacts := make(map[string]Fact, len(facts))
	for k, f := range facts {
		origFacts[k] = f
	}
	origMessages := messages
	changed := false
	for _, op := range ops {
		var opChanged bool
		facts, messages, opChanged = applyMemoryOp(facts, messages, op)
		changed = changed || opChanged
	}
	if !changed {
		s.facts = facts
		s.messages = messages
		s.pending = nil
		return nil
	}
	landed, finalMessages, err := s.writeStateLocked(facts, messages)
	if err != nil && !landed {
		s.facts = origFacts
		s.messages = origMessages
		return err
	}
	// F09 compaction may have dropped oldest messages to fit
	// the read cap; in-memory state must match what landed.
	messages = finalMessages
	if err != nil {
		// Landed: rename succeeded, only the dir fsync failed.
		// Returning the error would invite a retry/rollback
		// against state already on disk (contract §2).
		log.Printf("memory: %q write landed but dir fsync failed: %v", s.filePath, err)
	}
	s.facts = facts
	s.messages = messages
	s.pending = nil
	return nil
}

// applyMemoryOp applies one delta to fresh state, returning the
// new state and whether it changed. Facts and messages halves are
// independent: a fact op never rewrites messages from a snapshot,
// and vice versa (contract §3 S1).
func applyMemoryOp(facts map[string]Fact, messages []model.Message, op pendingMemoryOp) (map[string]Fact, []model.Message, bool) {
	switch op.kind {
	case memoryOpAddFact:
		fact, exists := facts[op.key]
		if exists {
			// Preserve the disk CreatedAt; refresh value/UpdatedAt.
			fact.Value = op.value
			fact.UpdatedAt = op.at
		} else {
			fact = Fact{Key: op.key, Value: op.value, CreatedAt: op.at, UpdatedAt: op.at}
		}
		facts[op.key] = fact
		return facts, messages, true
	case memoryOpDeleteFact:
		if _, ok := facts[op.key]; !ok {
			return facts, messages, false
		}
		delete(facts, op.key)
		return facts, messages, true
	case memoryOpAddMessage:
		messages = append(messages, op.msg)
		if len(messages) > MaxMessages {
			// Copy on truncate: re-slicing would keep the dropped
			// messages (and their tool-call data) alive via the
			// backing array.
			trimmed := make([]model.Message, MaxMessages)
			copy(trimmed, messages[len(messages)-MaxMessages:])
			messages = trimmed
		}
		return facts, messages, true
	case memoryOpReplaceMessages:
		cp := make([]model.Message, len(op.msgs))
		copy(cp, op.msgs)
		if len(cp) > MaxMessages {
			trimmed := make([]model.Message, MaxMessages)
			copy(trimmed, cp[len(cp)-MaxMessages:])
			cp = trimmed
		}
		return facts, cp, !reflect.DeepEqual(messages, cp)
	case memoryOpClearMessages:
		return facts, []model.Message{}, len(messages) > 0
	}
	return facts, messages, false
}

// encodeStateWithinCap encodes state as memory.json bytes that
// the bounded reader will accept (F09): the JSON size is checked
// against maxMemoryFileBytes BEFORE any write. Over cap, history
// is compacted first — oldest messages dropped, the newest
// always kept — and the encode retried. If facts plus the newest
// message alone exceed the cap, the write is refused whole
// (ErrStateTooLarge) rather than silently dropping the newest
// turn or a fact. Returns the bytes and the message slice they
// encode, so in-memory state matches what lands.
func encodeStateWithinCap(factMap map[string]Fact, messages []model.Message) ([]byte, []model.Message, error) {
	facts := make([]Fact, 0, len(factMap))
	for _, f := range factMap {
		facts = append(facts, f)
	}
	sort.Slice(facts, func(i, j int) bool { return facts[i].Key < facts[j].Key })
	msgs := make([]model.Message, len(messages))
	copy(msgs, messages)
	for {
		p := persisted{Version: 1, Facts: facts, Messages: msgs}
		data, err := json.MarshalIndent(p, "", "  ")
		if err != nil {
			return nil, nil, fmt.Errorf("memory: encode state: %w", err)
		}
		data = append(data, '\n')
		if len(data) <= maxMemoryFileBytes {
			return data, msgs, nil
		}
		if len(msgs) <= 1 {
			return nil, nil, fmt.Errorf("%w: encoded state %d bytes over %d byte cap; refusing to write (previous state preserved)", ErrStateTooLarge, len(data), maxMemoryFileBytes)
		}
		// Drop enough oldest messages to cover the excess.
		// Compact per-message sizes underestimate the indented
		// saving, so one pass normally suffices; the loop
		// re-encodes and verifies either way.
		excess := len(data) - maxMemoryFileBytes
		drop, freed := 0, 0
		for drop < len(msgs)-1 && freed < excess {
			b, merr := json.Marshal(msgs[drop])
			if merr != nil {
				return nil, nil, fmt.Errorf("memory: encode state: %w", merr)
			}
			freed += len(b)
			drop++
		}
		if drop == 0 {
			drop = 1
		}
		log.Printf("memory: encoded state %d bytes over %d byte cap; compacting history: dropping %d oldest message(s)", len(data), maxMemoryFileBytes, drop)
		kept := make([]model.Message, len(msgs)-drop)
		copy(kept, msgs[drop:])
		msgs = kept
	}
}

// maxMemoryRecoveryBytes bounds the one-time oversize recovery
// read at open (F09): an old file up to 4x the read cap is
// parsed and compacted back under the cap; anything larger is
// refused with the original and a recovery copy preserved.
const maxMemoryRecoveryBytes = 4 * maxMemoryFileBytes

// recoverOversizeState handles a memory.json over the read cap
// at open (written before the F09 write cap existed). Under the
// same locks a mutation takes, it keeps an exact recovery copy
// (memory.json.oversize-*.bak, 0600) BEFORE touching the
// original, then rewrites the state compacted to fit. Any
// failure — unparseable, over the recovery bound, or facts plus
// the newest message still over cap — leaves the original
// byte-identical and returns a byte-cap refusal naming the copy.
func (s *FileStore) recoverOversizeState() (map[string]Fact, []model.Message, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := checkFileStoreDir(s.dataDir, true); err != nil {
		return nil, nil, err
	}
	unlockPath := s.lockPath()
	defer unlockPath()
	lock, err := filelock.Acquire(context.Background(), s.filePath)
	if err != nil {
		return nil, nil, err
	}
	defer lock.Release()
	// Another process may have recovered (or replaced) the file
	// since the first read: a within-cap file is a plain open.
	data, err := readMemoryFileBounded(s.filePath, maxMemoryFileBytes)
	if err == nil {
		if len(strings.TrimSpace(string(data))) == 0 {
			return make(map[string]Fact), []model.Message{}, nil
		}
		return parsePersistedState(data, s.filePath)
	}
	if errors.Is(err, os.ErrNotExist) {
		return make(map[string]Fact), []model.Message{}, nil
	}
	if !errors.Is(err, errStateFileOverCap) {
		return nil, nil, fmt.Errorf("memory: read %q: %w", s.filePath, err)
	}
	copyName, err := s.copyOversizeRecoveryLocked()
	if err != nil {
		return nil, nil, err
	}
	data, err = readMemoryFileBounded(s.filePath, maxMemoryRecoveryBytes)
	if err != nil {
		return nil, nil, fmt.Errorf("memory: %q over %d byte cap and over the %d byte recovery bound; original preserved, recovery copy %q: %w", s.filePath, maxMemoryFileBytes, maxMemoryRecoveryBytes, copyName, err)
	}
	facts, messages, err := parsePersistedState(data, s.filePath)
	if err != nil {
		return nil, nil, fmt.Errorf("memory: %q over %d byte cap and unrecoverable (%v); original preserved, recovery copy %q", s.filePath, maxMemoryFileBytes, err, copyName)
	}
	landed, finalMessages, err := s.writeStateLocked(facts, messages)
	if err != nil && !landed {
		return nil, nil, fmt.Errorf("memory: recover oversize %q: %w (original preserved, recovery copy %q)", s.filePath, err, copyName)
	}
	if err != nil {
		log.Printf("memory: %q recovery write landed but dir fsync failed: %v", s.filePath, err)
	}
	log.Printf("memory: recovered oversize %q (%d bytes) compacted to %d message(s); recovery copy %q", s.filePath, len(data), len(finalMessages), copyName)
	return facts, finalMessages, nil
}

// copyOversizeRecoveryLocked streams the current memory.json to
// a fresh memory.json.oversize-<rand>.bak (0600, fsynced, dir
// fsynced) inside the data dir. Callers hold s.mu, the path mu
// and the flock. The original is only read.
func (s *FileStore) copyOversizeRecoveryLocked() (string, error) {
	src, err := filelock.OpenFile(s.filePath, os.O_RDONLY|filelock.Nonblock, 0)
	if err != nil {
		return "", fmt.Errorf("memory: open oversize %q for recovery copy: %w", s.filePath, err)
	}
	defer src.Close()
	if info, serr := src.Stat(); serr != nil || !info.Mode().IsRegular() {
		return "", fmt.Errorf("memory: oversize %q is not a regular file; refusing recovery", s.filePath)
	}
	root, err := os.OpenRoot(s.dataDir)
	if err != nil {
		return "", fmt.Errorf("memory: open data dir %q: %w", s.dataDir, err)
	}
	defer root.Close()
	var dst *os.File
	var name string
	for i := 0; i < 8; i++ {
		var suffix [8]byte
		if _, err := rand.Read(suffix[:]); err != nil {
			return "", fmt.Errorf("memory: recovery copy suffix: %w", err)
		}
		name = memoryFileName + ".oversize-" + hex.EncodeToString(suffix[:]) + ".bak"
		dst, err = root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err == nil {
			break
		}
		if !errors.Is(err, os.ErrExist) {
			return "", fmt.Errorf("memory: create recovery copy: %w", err)
		}
	}
	if dst == nil {
		return "", errors.New("memory: create recovery copy: too many collisions")
	}
	if err := dst.Chmod(0o600); err != nil {
		dst.Close()
		root.Remove(name)
		return "", fmt.Errorf("memory: chmod recovery copy: %w", err)
	}
	if _, err := io.Copy(dst, src); err != nil {
		dst.Close()
		root.Remove(name)
		return "", fmt.Errorf("memory: write recovery copy: %w", err)
	}
	if err := dst.Sync(); err != nil {
		dst.Close()
		root.Remove(name)
		return "", fmt.Errorf("memory: sync recovery copy: %w", err)
	}
	if err := dst.Close(); err != nil {
		root.Remove(name)
		return "", fmt.Errorf("memory: close recovery copy: %w", err)
	}
	if err := memorySyncDir(s.dataDir); err != nil {
		return "", fmt.Errorf("memory: sync data dir %q after recovery copy: %w", s.dataDir, err)
	}
	return name, nil
}

// writeStateLocked writes state to disk atomically: encode to a temp
// file in the same directory (0600), fsync it, then rename over
// memory.json. It reports whether the write landed (rename
// succeeded): pre-rename errors are not-landed, a post-rename
// dir-fsync error is landed (contract §2). The encoded size is
// checked against the read cap before the temp file exists
// (F09, encodeStateWithinCap); the returned messages are the
// ones the landed bytes encode. Callers must hold s.mu (write)
// and the flock.
func (s *FileStore) writeStateLocked(factMap map[string]Fact, messages []model.Message) (bool, []model.Message, error) {
	data, msgs, err := encodeStateWithinCap(factMap, messages)
	if err != nil {
		return false, nil, err
	}

	if err := checkFileStoreDir(s.dataDir, true); err != nil {
		return false, nil, err
	}
	// filesave1280: write through os.OpenRoot so a dir swapped
	// for a symlink after the Lstat check cannot make the
	// temp+rename land outside the intended dir. Rename replaces
	// a symlinked target file itself, never follows it.
	root, err := os.OpenRoot(s.dataDir)
	if err != nil {
		return false, nil, fmt.Errorf("memory: open data dir %q: %w", s.dataDir, err)
	}
	defer root.Close()
	var tmp *os.File
	var tmpName string
	for i := 0; i < 8; i++ {
		var suffix [8]byte
		if _, err := rand.Read(suffix[:]); err != nil {
			return false, nil, fmt.Errorf("memory: temp file suffix: %w", err)
		}
		tmpName = ".memory-" + hex.EncodeToString(suffix[:]) + ".tmp"
		tmp, err = root.OpenFile(tmpName, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err == nil {
			break
		}
		if !errors.Is(err, os.ErrExist) {
			return false, nil, fmt.Errorf("memory: create temp file: %w", err)
		}
	}
	if tmp == nil {
		return false, nil, errors.New("memory: create temp file: too many collisions")
	}
	// Best-effort cleanup on any failure path; after a successful
	// rename the temp path no longer exists and Remove is a no-op.
	defer root.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return false, nil, fmt.Errorf("memory: chmod temp file: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return false, nil, fmt.Errorf("memory: write temp file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return false, nil, fmt.Errorf("memory: sync temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return false, nil, fmt.Errorf("memory: close temp file: %w", err)
	}
	if err := root.Rename(tmpName, memoryFileName); err != nil {
		return false, nil, fmt.Errorf("memory: rename temp file to %q: %w", s.filePath, err)
	}
	// Fsync the directory so the rename itself is durable: without
	// this a crash (or kill -9 followed by a power loss) could roll
	// memory.json back to its previous contents even though the
	// rename returned success.
	if err := memorySyncDir(s.dataDir); err != nil {
		return true, msgs, fmt.Errorf("memory: sync data dir %q: %w", s.dataDir, err)
	}
	return true, msgs, nil
}

// syncDir fsyncs a directory so renames into it survive a crash.
func syncDir(dir string) error {
	// statecap26: O_NONBLOCK+IsDir — plain os.Open blocks forever
	// on a FIFO at the dir path (planted or swap-raced).
	d, err := filelock.OpenFile(dir, os.O_RDONLY|filelock.Nonblock, 0)
	if err != nil {
		return err
	}
	defer d.Close()
	if info, err := d.Stat(); err != nil {
		return err
	} else if !info.IsDir() {
		return fmt.Errorf("dir-sync: %q is not a directory; refusing to sync", dir)
	}
	return d.Sync()
}

// chmodDirNoFollow chmods a plain directory via a NOFOLLOW
// non-blocking fd (statecap29 r278): a symlinked/non-dir plant at
// the final component is refused, never followed, and the inode
// checked is the inode chmodded. Symlinked ancestors still work.
func chmodDirNoFollow(dir string, perm os.FileMode) error {
	d, err := filelock.OpenFile(dir, os.O_RDONLY|filelock.NoFollow|filelock.Nonblock, 0)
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
