package permissions

// Pending approval/question cards, persisted across restart (M-F9,
// P3-10). Before this, pending approvals and questions lived only
// in memory: a daemon restart voided every live card, and a tap on
// one got "no longer pending". Now the card metadata is written to
// an atomic 0600 store under the data dir when the card is sent,
// removed when it is answered/expired/cancelled, and restored on
// startup: a tap on the pre-restart card still resolves (exactly
// once, requester-or-owner only, until the card's original
// expiry).
//
// What a restored resolve can and cannot do, stated plainly: the
// turn that was waiting died with the old process, so approving a
// restored card does NOT run the tool — it records the decision
// (and persists an Always/Never rule when tapped), and the card
// edit says so. The user re-sends the request to run it. The same
// holds for a restored question answer: recorded, not delivered
// to a dead asker.
//
// No raw arguments are stored: approval cards keep only the
// redacted RequestSummary (tool+class only when the tool has no
// summary argument, so an unpatterned secret in the arguments
// cannot persist), question cards keep the pattern-redacted
// question/options (the same redactor the Telegram card itself
// uses). Each record is
// HMAC-SHA256 signed under a 0600 key file beside the store, so a
// tampered record (e.g. a swapped sender_id) is dropped on load
// instead of being restored as someone else's card. IDs are
// 128-bit random (see newRequestID).

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/irfan/orion/internal/filelock"
)

// PendingCard is one persisted approval or question card.
type PendingCard struct {
	Kind      string    `json:"kind"` // "approval" or "question"
	ID        string    `json:"id"`
	ChatID    int64     `json:"chat_id"`
	SenderID  int64     `json:"sender_id"`
	Tool      string    `json:"tool,omitempty"`
	Summary   string    `json:"summary,omitempty"` // redacted, never raw args
	Question  string    `json:"question,omitempty"`
	Options   []string  `json:"options,omitempty"`
	MsgID     int64     `json:"msg_id,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
	MAC       string    `json:"mac,omitempty"`
}

type persistedPendingCards struct {
	Version int           `json:"version"`
	Cards   []PendingCard `json:"cards"`
}

// Load caps (r237): a planted huge store/key file must not load
// whole into memory at startup before any MAC check can drop
// records — the bound neighbouring state files already have
// (planning 32 MiB, telegram offset 256 KiB). 4 MiB is orders
// above any legitimate pending set (one redacted summary or
// question per card); the legit key is 64 hex chars + newline.
const (
	maxPendingCardsBytes   = 4 << 20
	maxPendingCardKeyBytes = 4 << 10
)

// PendingCardStore is the atomic 0600 card store. An empty path is
// in-memory only (tests, hand-built apps): cards still restore
// within the process lifetime of the store object, nothing hits
// disk. Safe for concurrent use.
type PendingCardStore struct {
	mu    sync.Mutex
	path  string
	key   []byte
	cards map[string]PendingCard
	audit func(action, detail string)
	now   func() time.Time
	// dirty is set when a save fails: the on-disk file no longer
	// matches memory (an answered card could resurrect after
	// restart), so the next Put/Remove rewrites the whole file
	// and flushes the pending deletion.
	dirty bool
}

// NewPendingCardStore opens the store at path, loading and
// verifying any persisted cards: expired or MAC-invalid records
// are dropped (and the cleaned set rewritten). A missing or
// corrupt file means no cards — never a startup failure, never a
// silently granted approval.
func NewPendingCardStore(path string) *PendingCardStore {
	return newPendingCardStore(path, time.Now)
}

// newPendingCardStore is NewPendingCardStore with an injectable
// clock, so tests can freeze the load/List expiry filter at card
// creation instead of racing real setup latency (fsync-bound Put
// plus reload) against a short card expiry — the gate-recorder
// expiry flake. Production always passes time.Now.
func newPendingCardStore(path string, now func() time.Time) *PendingCardStore {
	// permclean1316: Clean the caller-spelled path (empty
	// preserved) so ".." after a symlinked component resolves
	// lexically on every leg. Dir(path) already Cleans, so the
	// cardsave1275/keysave1276 dir checks saw the lexical dir
	// while load() opened s.path verbatim and filesystem-
	// resolved link/.. to the parent of the link target — a
	// card Put via that spelling did not survive reload via
	// the same spelling. Prod Join(DataDir, file) paths are
	// already Clean; real-dir "a/../file" is the same file.
	if path != "" {
		path = filepath.Clean(path)
	}
	s := &PendingCardStore{path: path, cards: map[string]PendingCard{}, now: now}
	s.key = s.loadOrCreateKey()
	s.load()
	return s
}

func (s *PendingCardStore) keyPath() string {
	if s.path == "" {
		return ""
	}
	return s.path + ".key"
}

// loadOrCreateKey loads the HMAC key, creating it 0600 when
// absent. Review fix round 1 (M-F9 P3): the key path is never
// followed through a symlink (O_NOFOLLOW; a planted symlink is
// removed, not written through), a pre-existing regular file has
// its mode enforced to 0600 on every load (a loose/corrupt key
// file does not keep loose permissions), and creation is O_EXCL
// so a concurrent creator's key is re-read, not overwritten. A
// corrupt key is replaced in place through the same fd (cards
// signed under it fail MAC and are dropped — the existing
// semantics). On any I/O failure an ephemeral key is used and
// the failure logged: cards then simply do not survive restart,
// never a silently granted approval.
// openPendingCardKey opens an existing key file for read/replace.
// statecap32 r281: the Lstat-remove in loadOrCreateKey is not the
// check — a regular->FIFO swap between Lstat and open gave an
// O_RDWR FIFO fd that was chmodded, then ReadAll blocked forever
// (self is writer, no EOF; O_NONBLOCK alone does not help, Go's
// poller waits on the read). Refuse non-regular on the fd, before
// any chmod/read/truncate; the caller's create leg then removes
// the plant via its Lstat on recursion.
func openPendingCardKey(kp string) (*os.File, error) {
	f, err := filelock.OpenFile(kp, os.O_RDWR|filelock.NoFollow|filelock.Nonblock, 0)
	return checkPendingCardKeyFile(f, err, kp)
}

// keysave1276: same open through a contained root, so the dir leg
// cannot be swapped for a symlink between the Lstat check and the
// open.
func openPendingCardKeyRoot(root *os.Root, name string) (*os.File, error) {
	f, err := filelock.OpenRootFile(root, name, os.O_RDWR|filelock.NoFollow|filelock.Nonblock, 0)
	return checkPendingCardKeyFile(f, err, name)
}

func checkPendingCardKeyFile(f *os.File, err error, label string) (*os.File, error) {
	if err != nil {
		return nil, err
	}
	if info, serr := f.Stat(); serr != nil || !info.Mode().IsRegular() {
		_ = f.Close()
		if serr != nil {
			return nil, serr
		}
		return nil, fmt.Errorf("permissions: pending-card key %s is not a regular file; refusing", label)
	}
	return f, nil
}

func (s *PendingCardStore) loadOrCreateKey() []byte {
	fresh := func() []byte {
		key := make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			panic(fmt.Sprintf("permissions: pending-card key: crypto/rand failed: %v", err))
		}
		return key
	}
	kp := s.keyPath()
	if kp == "" {
		return fresh()
	}
	// keysave1276: the key file leg was guarded (Lstat-remove,
	// O_NOFOLLOW, O_EXCL) but the dir leg was not — a planted
	// symlink at the store dir made MkdirAll a no-op and created
	// the key in the resolved target, and the existing-key leg
	// below read/chmodded/truncated-rewrote (or Remove()d a
	// non-regular entry) through the same link. Same class as
	// cardsave1275 (saveLocked). Refuse a symlinked/non-dir dir
	// with the existing fail-open leg: ephemeral key, cards do
	// not survive restart, never a granted approval (a
	// legitimately symlinked store dir stops persisting cards,
	// consistent with cardsave1275; a symlinked ancestor above
	// the final dir is still allowed). All key I/O then goes
	// through os.OpenRoot so a post-check dir swap cannot escape.
	dir, name := filepath.Dir(kp), filepath.Base(kp)
	var root *os.Root
	if info, err := os.Lstat(dir); err == nil {
		if !info.IsDir() {
			fmt.Fprintf(os.Stderr, "orion/permissions: pending-card key dir %q is not a directory; refusing (cards will not survive restart)\n", dir)
			return fresh()
		}
		r, rerr := os.OpenRoot(dir)
		if rerr != nil {
			fmt.Fprintf(os.Stderr, "orion/permissions: open pending-card key dir: %v (cards will not survive restart)\n", rerr)
			return fresh()
		}
		root = r
		defer root.Close()
	}
	if root != nil {
		if fi, err := root.Lstat(name); err == nil && !fi.Mode().IsRegular() {
			// Symlink or special file: never follow it.
			_ = root.Remove(name)
		}
	}
	var existing *os.File
	var existingErr error
	if root != nil {
		existing, existingErr = openPendingCardKeyRoot(root, name)
	}
	if f, err := existing, existingErr; err == nil && f != nil {
		defer f.Close()
		_ = f.Chmod(0o600)
		data, rerr := io.ReadAll(io.LimitReader(f, maxPendingCardKeyBytes+1))
		if rerr == nil && len(data) <= maxPendingCardKeyBytes {
			if key, derr := hex.DecodeString(strings.TrimSpace(string(data))); derr == nil && len(key) >= 32 {
				return key
			}
		}
		// Corrupt key: replace it through the same fd.
		key := fresh()
		if _, err := f.Seek(0, io.SeekStart); err == nil {
			_ = f.Truncate(0)
			if _, err := f.WriteString(hex.EncodeToString(key) + "\n"); err == nil {
				_ = f.Sync()
				return key
			}
		}
		return key
	}
	key := fresh()
	if root == nil {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			fmt.Fprintf(os.Stderr, "orion/permissions: pending-card key dir: %v (cards will not survive restart)\n", err)
			return key
		}
		if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
			fmt.Fprintf(os.Stderr, "orion/permissions: pending-card key dir %q is not a directory; refusing (cards will not survive restart)\n", dir)
			return key
		}
		r, rerr := os.OpenRoot(dir)
		if rerr != nil {
			fmt.Fprintf(os.Stderr, "orion/permissions: open pending-card key dir: %v (cards will not survive restart)\n", rerr)
			return key
		}
		root = r
		defer root.Close()
	}
	f, err := filelock.OpenRootFile(root, name, os.O_WRONLY|os.O_CREATE|os.O_EXCL|filelock.NoFollow, 0o600)
	if err != nil {
		if os.IsExist(err) {
			return s.loadOrCreateKey() // lost the creation race: read the winner's key
		}
		fmt.Fprintf(os.Stderr, "orion/permissions: create pending-card key: %v (cards will not survive restart)\n", err)
		return key
	}
	defer f.Close()
	_ = f.Chmod(0o600)
	if _, err := f.WriteString(hex.EncodeToString(key) + "\n"); err != nil {
		fmt.Fprintf(os.Stderr, "orion/permissions: write pending-card key: %v (cards will not survive restart)\n", err)
		return key
	}
	_ = f.Sync()
	return key
}

func (s *PendingCardStore) sign(c PendingCard) string {
	c.MAC = ""
	data, _ := json.Marshal(c)
	m := hmac.New(sha256.New, s.key)
	m.Write(data)
	return hex.EncodeToString(m.Sum(nil))
}

func (s *PendingCardStore) load() {
	if s.path == "" {
		return
	}
	// Refuse a symlinked/non-regular store and cap the read
	// (r237, planning readStateFile precedent): plain os.ReadFile
	// followed a planted link and loaded a planted huge file
	// whole into memory before any MAC check. Refusal is the
	// existing corrupt-file semantics: no cards, never a startup
	// failure, never a granted approval. The next save's rename
	// replaces the planted file itself, never writes through it.
	info, err := os.Lstat(s.path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxPendingCardsBytes {
		return
	}
	// O_NONBLOCK + post-open regular check (statecap18 r266)
	// close the Lstat->Open race: a FIFO swapped in after the
	// Lstat must refuse, not block the open.
	f, err := filelock.OpenFile(s.path, os.O_RDONLY|filelock.NoFollow|filelock.Nonblock, 0)
	if err != nil {
		return
	}
	if info, serr := f.Stat(); serr != nil || !info.Mode().IsRegular() {
		_ = f.Close()
		return
	}
	data, err := io.ReadAll(io.LimitReader(f, maxPendingCardsBytes+1))
	_ = f.Close()
	if err != nil || len(data) > maxPendingCardsBytes || len(strings.TrimSpace(string(data))) == 0 {
		return
	}
	var p persistedPendingCards
	if err := json.Unmarshal(data, &p); err != nil {
		return
	}
	now := s.now()
	dropped := false
	for _, c := range p.Cards {
		if c.ID == "" || (c.Kind != "approval" && c.Kind != "question") ||
			!hmac.Equal([]byte(c.MAC), []byte(s.sign(c))) || !c.ExpiresAt.After(now) {
			dropped = true
			continue
		}
		s.cards[c.ID] = c
	}
	if dropped {
		s.mu.Lock()
		_ = s.saveLockedRetry()
		s.mu.Unlock()
	}
}

// SetAudit installs the audit sink called on card restore/resolve
// (the app wires it to the hash-chained audit log). Nil disables.
func (s *PendingCardStore) SetAudit(fn func(action, detail string)) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.audit = fn
}

// Audit records one restore/resolve entry through the sink, if any.
func (s *PendingCardStore) Audit(action, detail string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	fn := s.audit
	s.mu.Unlock()
	if fn != nil {
		fn(action, detail)
	}
}

// Put inserts or replaces a card and persists the store.
func (s *PendingCardStore) Put(c PendingCard) error {
	if s == nil || c.ID == "" {
		return fmt.Errorf("permissions: pending card needs an ID")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	c.MAC = s.sign(c)
	s.cards[c.ID] = c
	return s.saveLockedRetry()
}

// Remove deletes a card (answered/expired/cancelled) and
// persists. Removing an unknown ID is a no-op success
// (double-tap safe) unless a previous save failed, in which case
// the save is retried to flush the pending deletion. A save
// failure is returned to the caller (which logs it): the card
// stays deleted in memory, and the next successful save rewrites
// the file without it, so it cannot resurrect after restart once
// any later save succeeds (review fix round 1, M-F9 P3).
func (s *PendingCardStore) Remove(id string) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.cards[id]; !ok && !s.dirty {
		return nil
	}
	delete(s.cards, id)
	return s.saveLockedRetry()
}

// saveLockedRetry saves, retrying once on failure (a transient
// I/O error must not resurrect an answered card), and tracks the
// dirty flag for the next save to flush.
func (s *PendingCardStore) saveLockedRetry() error {
	err := s.saveLocked()
	if err != nil {
		err = s.saveLocked()
	}
	s.dirty = err != nil
	return err
}

// Get returns the card with id, if it is still live (unexpired).
func (s *PendingCardStore) Get(id string) (PendingCard, bool) {
	if s == nil {
		return PendingCard{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.cards[id]
	if !ok || !c.ExpiresAt.After(s.now()) {
		return PendingCard{}, false
	}
	return c, true
}

// List returns live cards of one kind ("approval"/"question"),
// oldest first. Used at startup to restore pending state.
func (s *PendingCardStore) List(kind string) []PendingCard {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	var out []PendingCard
	for _, c := range s.cards {
		if c.Kind == kind && c.ExpiresAt.After(now) {
			out = append(out, c)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out
}

func (s *PendingCardStore) saveLocked() error {
	if s.path == "" {
		return nil
	}
	dir := filepath.Dir(s.path)
	// cardsave1275: a planted symlink at the store dir made
	// MkdirAll no-op and CreateTemp+rename land the pending-cards
	// file in the resolved target, outside the intended dir (same
	// class as sidesave1268/allowallsave1271/pollsave1272/
	// budgetsave1273/healsave1274). Refuse a symlinked or
	// non-directory dir with an error — Put/Remove return it, the
	// card stays in memory with the dirty flag set for the next
	// save, and no approval is ever granted by a failed save (a
	// legitimately symlinked dir stops persisting cards; the load
	// side is unchanged). Then write through os.OpenRoot so a
	// post-check swap cannot escape either. Rename replaces a
	// symlinked target file itself, never follows it.
	if info, err := os.Lstat(dir); err == nil {
		if !info.IsDir() {
			return fmt.Errorf("permissions: pending-card dir %q is not a directory; refusing to persist", dir)
		}
	} else if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("permissions: create pending-card dir: %w", err)
	} else if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
		return fmt.Errorf("permissions: pending-card dir %q is not a directory; refusing to persist", dir)
	}
	cards := make([]PendingCard, 0, len(s.cards))
	for _, c := range s.cards {
		cards = append(cards, c)
	}
	sort.Slice(cards, func(i, j int) bool { return cards[i].CreatedAt.Before(cards[j].CreatedAt) })
	data, err := json.MarshalIndent(persistedPendingCards{Version: 1, Cards: cards}, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	root, err := os.OpenRoot(dir)
	if err != nil {
		return fmt.Errorf("permissions: open pending-card dir %q: %w", dir, err)
	}
	defer root.Close()
	var tmp *os.File
	var tmpName string
	for i := 0; i < 8; i++ {
		var suffix [8]byte
		if _, err := rand.Read(suffix[:]); err != nil {
			return fmt.Errorf("permissions: temp file suffix: %w", err)
		}
		tmpName = ".pending-cards-" + hex.EncodeToString(suffix[:]) + ".tmp"
		tmp, err = root.OpenFile(tmpName, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err == nil {
			break
		}
		if !os.IsExist(err) {
			return err
		}
	}
	if tmp == nil {
		return fmt.Errorf("permissions: create temp file: too many collisions")
	}
	defer root.Remove(tmpName) // no-op after a successful rename
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := root.Rename(tmpName, filepath.Base(s.path)); err != nil {
		return err
	}
	// statecap26: O_NONBLOCK+IsDir — plain os.Open blocks forever
	// on a FIFO at the dir path (planted or swap-raced); best-effort
	// leg unchanged (skip sync, as on open error).
	if d, err := filelock.OpenFile(dir, os.O_RDONLY|filelock.Nonblock, 0); err == nil {
		if info, serr := d.Stat(); serr == nil && info.IsDir() {
			_ = d.Sync()
		}
		_ = d.Close()
	}
	return nil
}
