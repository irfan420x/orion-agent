// Per-chat session state for the Telegram command framework.
//
// Conversation memory itself is daemon-global (one memory.json), but
// titles, footer preference, usage totals and undo history are
// per-chat and live here. Sessions persist to a JSON file under the
// app's DataDir (sessions.json, 0600, atomic temp-file + rename): a
// title set with /title and a footer switched off with /footer off
// survive a daemon restart. A missing file means defaults; a corrupt
// file means defaults too (the load error is kept for the caller to
// log) — a bad sessions file must never stop the daemon starting.
// But a corrupt/unsupported file is never overwritten either (locks
// P0 slice 1, contract §2.2): the load error is sticky and every
// save refuses for the store's lifetime, leaving the file
// byte-identical until the operator fixes or deletes it and
// restarts. Starting empty and saving over it would destroy the
// only copy of every chat's title/usage/pause state.
//
// Mutations are operation-rebased under flock (locks contract r58
// S3, slice 7b): each persisted setter takes sessions.json.lock
// via internal/filelock, re-reads fresh disk state, applies only
// its own field delta (AddUsage delta-adds tokens+turns), writes
// atomically, and refreshes the in-memory snapshot from the
// merged result — a stale instance cannot erase a concurrent
// field or undercount usage. Memory-only state (LastUserInput,
// UndoStack, and chats only ever touched in memory) is preserved
// across the refresh and never written. A not-landed persist
// failure rolls back to the fresh disk state and returns the
// error; the op is dropped, never queued (a queued setter or
// usage delta landing silently on a later op would diverge from
// what the caller was told). Reads stay in-memory and may be
// stale until the next mutating op or restart (contract §2).
//
// The pause flag is PER CHAT (P1-O3): /pause in one chat pauses
// only that chat's new work, never another chat's. It is persisted
// per session (Session.Paused). Older sessions files stored a single
// daemon-wide "paused" flag; on load that flag is migrated onto
// every stored session once, then dropped on the next save — a
// daemon that was paused before the upgrade stays paused for the
// chats it had, instead of silently resuming them.
package messaging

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
	"sync"
	"syscall"

	"github.com/irfan/orion/internal/filelock"
)

// Session is one chat's command-framework state.
type Session struct {
	ChatID int64 `json:"chat_id"`
	// Title is the /title name for this session ("" = untitled).
	Title string `json:"title,omitempty"`
	// FooterEnabled controls the runtime footer on final replies.
	// Default true (see NewSessionStore's footerDefault).
	FooterEnabled bool `json:"footer_enabled"`
	// Paused is this chat's pause flag (/pause): while set, new
	// non-command messages from this chat get a paused reply.
	// Per chat (P1-O3) and persisted.
	Paused bool `json:"paused,omitempty"`
	// BusyMode is this chat's busy-input mode (/busy): how a new
	// message is handled while a turn is already running for
	// the chat ("interrupt", "queue", or "steer"). "" means the
	// default (interrupt); an unknown stored value also reads
	// as interrupt, never crashes. Persisted.
	BusyMode string `json:"busy_mode,omitempty"`
	// VoiceReply is this chat's voice-reply preference (/voice,
	// M-J2): while set, a voice-note turn also gets the reply
	// spoken (text_to_speech must ALSO be enabled in config —
	// this toggle alone never enables synthesis). Default
	// false. Persisted.
	VoiceReply bool `json:"voice_reply,omitempty"`
	// TotalTokens and Turns accumulate finished turns for this chat.
	TotalTokens int `json:"total_tokens"`
	Turns       int `json:"turns"`
	// LastUserInput is the last non-command message from this chat,
	// for /retry. It is kept in memory only: replaying a stale
	// input after a restart would be a surprise, and it is not
	// needed for the footer/title persistence contract.
	LastUserInput string `json:"-"`
	// UndoStack holds user texts removed by /undo, most recent last.
	// Memory only, like LastUserInput.
	UndoStack []string `json:"-"`
}

// persistedSessions is the on-disk shape for the session file.
// Paused is the legacy daemon-wide pause flag (pre-P1-O3): it is
// read for migration only (see load) and always written false.
type persistedSessions struct {
	Version  int                `json:"version"`
	Paused   bool               `json:"paused"`
	Sessions map[int64]*Session `json:"sessions"`
}

// SessionStore holds all chat sessions, with JSON persistence. All
// methods are safe for concurrent use. Get returns a copy, so
// callers can read fields without holding the lock; every mutation
// goes through a method that persists.
type SessionStore struct {
	mu            sync.RWMutex
	path          string
	footerDefault bool
	sessions      map[int64]*Session
	loadErr       error
}

// NewSessionStore opens the store rooted at path (e.g.
// <DataDir>/sessions.json). footerDefault is the FooterEnabled value
// for chats with no stored override; it comes from
// config.TelegramFooter (nil = on). A missing file starts empty. A
// corrupt file starts with defaults and records the error — read it
// with LoadError and log it; the store itself never fails to build.
func NewSessionStore(path string, footerDefault bool) *SessionStore {
	// msgclean1317: Clean the caller-spelled path (empty
	// preserved) so ".." after a symlinked component resolves
	// lexically on every leg. Dir(path) already Cleans, so the
	// msgsesssave1296 dir check and the save/key legs saw the
	// lexical dir while readDiskSessions opened s.path
	// verbatim and filesystem-resolved link/.. to the parent
	// of the link target, loading pre-planted sessions (no
	// MAC) from outside the intended dir. Prod
	// Join(DataDir, file) paths are already Clean; real-dir
	// "a/../file" is the same file.
	if path != "" {
		path = filepath.Clean(path)
	}
	s := &SessionStore{
		path:          path,
		footerDefault: footerDefault,
		sessions:      map[int64]*Session{},
	}
	s.loadErr = s.load()
	return s
}

// LoadError returns the error from loading the session file at
// construction, or nil when the file loaded (or was absent).
func (s *SessionStore) LoadError() error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.loadErr
}

// Save rebase-writes the fresh disk state under flock, creating
// the sessions file when it does not exist yet. Every mutation
// already saves immediately, so this exists for clean shutdown,
// where it guarantees the sessions file is present for the next
// start (a daemon that ran with zero turns would otherwise leave
// no file at all). It never writes the in-memory snapshot: a
// stale instance exiting through Save cannot erase a concurrent
// write (locks slice 7b; deviation from contract §2.5 clean
// no-op is deliberate — the file-present guarantee is pinned by
// the daemon restart check). Best-effort at shutdown: callers log
// the error but must not fail the exit. On a store whose file
// failed to load, Save refuses like every setter (sticky loadErr,
// see package doc).
func (s *SessionStore) Save() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.mutateLocked(nil)
}

// load reads the session file into the store. Callers must not hold
// s.mu (it takes the write lock). Missing file = no error.
func (s *SessionStore) load() error {
	sessions, err := s.readDiskSessions()
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sessions = sessions
	return nil
}

const maxSessionsBytes = 4 << 20

// Bounded state-file read (statecap12 r260): plain os.ReadFile
// blocked forever on a FIFO at the sessions path and loaded an
// arbitrarily large file into memory. O_NONBLOCK open, regular
// file only, cap+1 read, refuse over-cap (never truncate).
// Symlink-to-regular preserved (follow variant, statecap3/6/7
// policy; local helper until internal/statefile promotes).
func readSessionsFileBounded(path string, capBytes int64) ([]byte, error) {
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

// checkSessionsDir refuses a symlinked/non-directory sessions
// data dir (msgsesssave1296): MkdirAll no-ops on a planted symlink
// and CreateTemp+Rename (and the bounded load read) then land in
// the resolved target outside the intended dir — same class as
// sidesave1268..auditsave1290, pollsave1272 in this package. An
// absent dir is not an error unless mustExist. A symlinked
// ancestor above the data dir is still allowed. Behaviour change:
// a legitimately symlinked data dir now refuses session load
// (sticky loadErr) and persist; point DataDir at the real dir.
func checkSessionsDir(dir string, mustExist bool) error {
	info, err := os.Lstat(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) && !mustExist {
			return nil
		}
		return fmt.Errorf("messaging: stat sessions dir %q: %w", dir, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("messaging: sessions dir %q is not a directory (symlink refused)", dir)
	}
	return nil
}

// readDiskSessions reads and parses the sessions file. A missing
// or empty file (or an in-memory-only store) is an empty base. A
// corrupt or unsupported-version file is an error — never
// silently discarded or overwritten (contract §2.2, at open and
// at reload-under-flock alike). The legacy daemon-wide pause flag
// (pre-P1-O3) migrates onto every stored session; writes always
// drop it, so a daemon paused before the upgrade stays paused
// for the chats it had instead of silently resuming them.
func (s *SessionStore) readDiskSessions() (map[int64]*Session, error) {
	sessions := map[int64]*Session{}
	if s.path == "" {
		return sessions, nil
	}
	// msgsesssave1296: refuse a symlinked/non-directory data dir
	// before the bounded read follows it outside the intended
	// dir. Absent dir stays "empty" (missing file = defaults).
	if err := checkSessionsDir(filepath.Dir(s.path), false); err != nil {
		return nil, err
	}
	data, err := readSessionsFileBounded(s.path, maxSessionsBytes)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return sessions, nil
		}
		return nil, fmt.Errorf("messaging: read sessions %q: %w", s.path, err)
	}
	if len(data) == 0 {
		return sessions, nil
	}
	var p persistedSessions
	if err := json.Unmarshal(data, &p); err != nil {
		return nil, fmt.Errorf("messaging: corrupt sessions %q: %w", s.path, err)
	}
	if p.Version != 0 && p.Version != 1 {
		return nil, fmt.Errorf("messaging: unsupported sessions version %d in %q", p.Version, s.path)
	}
	if p.Sessions != nil {
		sessions = p.Sessions
	}
	// Normalise: every stored session gets its ChatID from the key
	// and a defined footer flag; the legacy global pause migrates
	// per chat.
	for id, sess := range sessions {
		if sess == nil {
			sess = &Session{ChatID: id, FooterEnabled: s.footerDefault}
			sessions[id] = sess
		}
		sess.ChatID = id
		if p.Paused {
			sess.Paused = true
		}
	}
	return sessions, nil
}

// sessionsSyncDir is the directory-fsync seam for the
// ambiguous-landed pair (contract §5 S3): a dir-fsync error
// after a successful rename means the write landed and must
// return nil. Tests swap it; production is syncSessionDir.
var sessionsSyncDir = syncSessionDir

// Per-path in-process mutexes, canonicalised and refcounted.
// filelock's registry errors a second Acquire of a held path by
// name (ErrHeldInProcess), assuming planned seams serialize
// same-file same-process contention on the store mu — but
// SessionStore's mu is per-instance, so two instances on one
// path in one process queue here instead of erroring. Order
// everywhere: s.mu -> path mu -> flock (contract §2). No
// callbacks run under any of these locks, so no nesting path
// exists.
type sessionStorePathMu struct {
	mu   sync.Mutex
	refs int
}

var sessionStorePathMus = struct {
	sync.Mutex
	byPath map[string]*sessionStorePathMu
}{byPath: map[string]*sessionStorePathMu{}}

// lockPath takes the per-path in-process mu for this store's
// file and returns its release func. Callers must hold s.mu
// (write).
func (s *SessionStore) lockPath() func() {
	dir := filepath.Dir(s.path)
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		dir = resolved
	} else if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	key := filepath.Join(dir, filepath.Base(s.path))
	sessionStorePathMus.Lock()
	entry, ok := sessionStorePathMus.byPath[key]
	if !ok {
		entry = &sessionStorePathMu{}
		sessionStorePathMus.byPath[key] = entry
	}
	entry.refs++
	sessionStorePathMus.Unlock()
	entry.mu.Lock()
	return func() {
		entry.mu.Unlock()
		sessionStorePathMus.Lock()
		entry.refs--
		if entry.refs == 0 {
			delete(sessionStorePathMus.byPath, key)
		}
		sessionStorePathMus.Unlock()
	}
}

// sessionOp is one persisted SessionStore mutation delta,
// rebased onto fresh disk state at flush time. A nil op is Save:
// write the fresh state unchanged (creating the file if absent).
type sessionOp struct {
	chatID int64
	apply  func(*Session)
}

// mutateLocked rebases op onto fresh disk state under flock
// (contract §2): per-path mu, then sessions.json.lock (10s
// bound), re-read, apply only this op's delta, atomic write,
// refresh in-memory from the merged result with memory-only
// state overlaid. A corrupt/unsupported reload refuses with the
// file byte-identical and in-memory state kept. A not-landed
// persist error rolls in-memory back to the fresh disk state
// and returns the error (the op is dropped, never queued — see
// the package comment); a landed write (post-rename dir-fsync
// error) returns nil with a warning log. Callers hold s.mu
// (write).
func (s *SessionStore) mutateLocked(op *sessionOp) error {
	if s.path == "" {
		if op != nil {
			op.apply(s.sessionLocked(op.chatID))
		}
		return nil
	}
	if s.loadErr != nil {
		return fmt.Errorf("messaging: save refused, sessions file did not load cleanly (fix or delete it and restart): %w", s.loadErr)
	}
	dir := filepath.Dir(s.path)
	// msgsesssave1296: refuse a symlinked/non-directory data dir
	// before MkdirAll (which no-ops on a symlink), the lock file,
	// or the write can land in the resolved target.
	if err := checkSessionsDir(dir, false); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("messaging: create sessions dir: %w", err)
	}
	if err := checkSessionsDir(dir, true); err != nil {
		return err
	}
	unlockPath := s.lockPath()
	defer unlockPath()
	lock, err := filelock.Acquire(context.Background(), s.path)
	if err != nil {
		return err
	}
	defer lock.Release()
	fresh, err := s.readDiskSessions()
	if err != nil {
		return err
	}
	// Rollback snapshot: fresh disk state, before the delta.
	orig := cloneSessions(fresh)
	if op != nil {
		sess, ok := fresh[op.chatID]
		if !ok || sess == nil {
			sess = &Session{ChatID: op.chatID, FooterEnabled: s.footerDefault}
			fresh[op.chatID] = sess
		}
		op.apply(sess)
	}
	landed, err := s.writeStateLocked(fresh)
	if err != nil && !landed {
		s.sessions = s.overlayMemoryOnlyLocked(orig)
		return err
	}
	if err != nil {
		// Landed: rename succeeded, only the dir fsync failed.
		// Returning the error would invite a retry/rollback
		// against state already on disk (contract §2) — for
		// AddUsage that retry would double-count.
		log.Printf("messaging: %q write landed but dir fsync failed: %v", s.path, err)
	}
	s.sessions = s.overlayMemoryOnlyLocked(fresh)
	return nil
}

// cloneSessions deep-copies the session map (values included) so
// a delta applied to one copy never leaks into the other.
func cloneSessions(in map[int64]*Session) map[int64]*Session {
	out := make(map[int64]*Session, len(in))
	for id, sess := range in {
		if sess == nil {
			continue
		}
		cp := *sess
		cp.UndoStack = append([]string(nil), sess.UndoStack...)
		out[id] = &cp
	}
	return out
}

// overlayMemoryOnlyLocked merges fresh persisted state with this
// instance's memory-only state: LastUserInput/UndoStack ride
// onto the fresh entry for the same chat, and chats that exist
// only in memory (Get/SetLastInput/PushUndo defaults) are kept
// in memory — they were never written and a refresh must not
// drop /retry or /undo state. Callers hold s.mu (write); fresh
// is consumed.
func (s *SessionStore) overlayMemoryOnlyLocked(fresh map[int64]*Session) map[int64]*Session {
	for id, cur := range s.sessions {
		if cur == nil {
			continue
		}
		if entry, ok := fresh[id]; ok && entry != nil {
			entry.LastUserInput = cur.LastUserInput
			entry.UndoStack = append([]string(nil), cur.UndoStack...)
		} else {
			fresh[id] = cur
		}
	}
	return fresh
}

// writeStateLocked writes sessions to disk atomically: encode to
// a temp file in the same directory (0600), fsync it, then
// rename over the sessions file. It reports whether the write
// landed (rename succeeded): pre-rename errors are not-landed, a
// post-rename dir-fsync error is landed (contract §2). Callers
// must hold s.mu (write) and the flock.
func (s *SessionStore) writeStateLocked(sessions map[int64]*Session) (bool, error) {
	dir := filepath.Dir(s.path)
	p := persistedSessions{
		Version:  1,
		Paused:   false, // legacy daemon-wide flag: migration-only, never written true
		Sessions: sessions,
	}
	data, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return false, fmt.Errorf("messaging: encode sessions: %w", err)
	}
	data = append(data, '\n')
	if err := checkSessionsDir(dir, true); err != nil {
		return false, err
	}
	// msgsesssave1296: write through os.OpenRoot so a dir swapped
	// for a symlink after the Lstat check cannot make the
	// temp+rename land outside the intended dir. Rename replaces
	// a symlinked sessions.json itself, never follows it.
	root, err := os.OpenRoot(dir)
	if err != nil {
		return false, fmt.Errorf("messaging: open sessions dir %q: %w", dir, err)
	}
	defer root.Close()
	var tmp *os.File
	var tmpName string
	for i := 0; i < 8; i++ {
		var suffix [8]byte
		if _, err := rand.Read(suffix[:]); err != nil {
			return false, fmt.Errorf("messaging: temp sessions suffix: %w", err)
		}
		tmpName = ".sessions-" + hex.EncodeToString(suffix[:]) + ".tmp"
		tmp, err = root.OpenFile(tmpName, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err == nil {
			break
		}
		if !errors.Is(err, os.ErrExist) {
			return false, fmt.Errorf("messaging: create temp sessions file: %w", err)
		}
	}
	if tmp == nil {
		return false, errors.New("messaging: temp sessions file: too many collisions")
	}
	defer root.Remove(tmpName) // no-op after a successful rename
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return false, fmt.Errorf("messaging: chmod temp sessions file: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return false, fmt.Errorf("messaging: write temp sessions file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return false, fmt.Errorf("messaging: sync temp sessions file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return false, fmt.Errorf("messaging: close temp sessions file: %w", err)
	}
	if err := root.Rename(tmpName, filepath.Base(s.path)); err != nil {
		return false, fmt.Errorf("messaging: rename temp sessions file: %w", err)
	}
	// Fsync the directory so the rename itself is durable: without
	// this a crash (or kill -9 followed by a power loss) could roll
	// sessions.json back to its previous contents even though the
	// rename returned success. Same pattern as the memory and config
	// stores.
	if err := sessionsSyncDir(dir); err != nil {
		return true, fmt.Errorf("messaging: sync sessions dir %q: %w", dir, err)
	}
	return true, nil
}

// syncSessionDir fsyncs a directory so renames into it survive a crash.
func syncSessionDir(dir string) error {
	// statecap26: O_NONBLOCK+IsDir — plain os.Open blocks forever
	// on a FIFO at the dir path (planted or swap-raced).
	d, err := os.OpenFile(dir, os.O_RDONLY|syscall.O_NONBLOCK, 0)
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

// Get returns a copy of the session for chatID, creating it with
// defaults (FooterEnabled = footerDefault) when new. The copy is
// safe to read without the lock; mutate through the store's methods.
func (s *SessionStore) Get(chatID int64) *Session {
	s.mu.Lock()
	defer s.mu.Unlock()
	if sess, ok := s.sessions[chatID]; ok && sess != nil {
		cp := *sess
		cp.UndoStack = append([]string(nil), sess.UndoStack...)
		return &cp
	}
	sess := &Session{ChatID: chatID, FooterEnabled: s.footerDefault}
	s.sessions[chatID] = sess
	return &Session{ChatID: chatID, FooterEnabled: s.footerDefault}
}

// SetTitle sets the session title and persists it.
func (s *SessionStore) SetTitle(chatID int64, title string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.mutateLocked(&sessionOp{chatID: chatID, apply: func(sess *Session) { sess.Title = title }})
}

// SetFooter sets the per-chat footer preference and persists it.
func (s *SessionStore) SetFooter(chatID int64, on bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.mutateLocked(&sessionOp{chatID: chatID, apply: func(sess *Session) { sess.FooterEnabled = on }})
}

// AddUsage adds tokens to the chat's totals and counts one turn, then
// persists. It is best-effort from the caller's view: the error is
// returned so the caller can log it, but a failed usage write must
// never fail the turn that just completed.
func (s *SessionStore) AddUsage(chatID int64, tokens int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.mutateLocked(&sessionOp{chatID: chatID, apply: func(sess *Session) {
		sess.TotalTokens += tokens
		sess.Turns++
	}})
}

// SetLastInput records the last non-command user message (memory
// only, not persisted).
func (s *SessionStore) SetLastInput(chatID int64, text string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sessionLocked(chatID).LastUserInput = text
}

// PushUndo appends undone user texts to the session's undo stack
// (memory only, not persisted).
func (s *SessionStore) PushUndo(chatID int64, texts ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess := s.sessionLocked(chatID)
	sess.UndoStack = append(sess.UndoStack, texts...)
}

// Reset clears the memory-only turn state (last input, undo stack)
// after /new. The title and footer preference are kept: starting a
// new conversation does not erase how the chat likes its replies.
func (s *SessionStore) Reset(chatID int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess := s.sessionLocked(chatID)
	sess.LastUserInput = ""
	sess.UndoStack = nil
}

// SetPaused sets the pause flag for ONE chat (P1-O3) and persists
// it. Other chats are unaffected.
func (s *SessionStore) SetPaused(chatID int64, on bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.mutateLocked(&sessionOp{chatID: chatID, apply: func(sess *Session) { sess.Paused = on }})
}

// IsPaused reports whether the chat is paused.
func (s *SessionStore) IsPaused(chatID int64) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if sess, ok := s.sessions[chatID]; ok && sess != nil {
		return sess.Paused
	}
	return false
}

// BusyMode reports a chat's busy-input mode: how a new message is
// handled while a turn is already running for the chat. A chat
// with no stored session, an empty value, or an unknown value
// reads as the default (queue since S2; a related message still
// steers — see telegram_stream.go) — a corrupt or hand-edited
// sessions file must never crash the gateway or pick a surprising
// mode.
func (s *SessionStore) BusyMode(chatID int64) BusyMode {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if sess, ok := s.sessions[chatID]; ok && sess != nil {
		if mode, err := ParseBusyMode(sess.BusyMode); err == nil {
			return mode
		}
	}
	return BusyModeQueue
}

// SetBusyMode sets a chat's busy-input mode and persists it.
func (s *SessionStore) SetBusyMode(chatID int64, mode BusyMode) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.mutateLocked(&sessionOp{chatID: chatID, apply: func(sess *Session) { sess.BusyMode = mode.String() }})
}

// VoiceReply reports whether the chat opted into spoken
// replies to voice notes (/voice). Default false.
func (s *SessionStore) VoiceReply(chatID int64) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if sess, ok := s.sessions[chatID]; ok && sess != nil {
		return sess.VoiceReply
	}
	return false
}

// SetVoiceReply sets the chat's voice-reply preference and
// persists it. A save failure rolls the in-memory value back
// (M-J2 fix round 1, P2-4): memory, disk and the /voice reply
// message must never diverge — a toggle reported as failed
// must not silently take effect until restart.
func (s *SessionStore) SetVoiceReply(chatID int64, on bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.mutateLocked(&sessionOp{chatID: chatID, apply: func(sess *Session) { sess.VoiceReply = on }})
}

// Totals sums TotalTokens and Turns across all chats (daemon-wide
// usage for /usage).
func (s *SessionStore) Totals() (tokens, turns int) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, sess := range s.sessions {
		if sess == nil {
			continue
		}
		tokens += sess.TotalTokens
		turns += sess.Turns
	}
	return tokens, turns
}

// sessionLocked returns the stored session for chatID, creating it
// with defaults when new. Callers must hold s.mu (write).
func (s *SessionStore) sessionLocked(chatID int64) *Session {
	sess, ok := s.sessions[chatID]
	if !ok || sess == nil {
		sess = &Session{ChatID: chatID, FooterEnabled: s.footerDefault}
		s.sessions[chatID] = sess
	}
	return sess
}
