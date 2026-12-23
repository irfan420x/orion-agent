package permissions

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// cardsave1275: PendingCardStore.saveLocked did MkdirAll(dir) +
// CreateTemp(dir) + Rename with no symlink check, so a planted
// symlink at the store dir landed the pending-cards file in the
// resolved target, outside the intended dir (same class as
// sidesave1268/inboxsave1270/allowallsave1271/pollsave1272/
// budgetsave1273/healsave1274). The saver must refuse a
// symlinked/non-dir dir with an error into the callers' fail-open
// leg (Put/Remove return it, card kept in memory, dirty retry; no
// approval is ever granted by a failed save). A symlinked target
// file is already safe by rename semantics — pinned, not changed.
// The store is hand-built so the constructor's key leg
// (loadOrCreateKey, a separate residual) is isolated out of this
// seam.
func TestPendingCardSaveSymlinkDir1275(t *testing.T) {
	newStore := func(path string) *PendingCardStore {
		return &PendingCardStore{
			path:  path,
			key:   []byte("0123456789abcdef0123456789abcdef"),
			cards: map[string]PendingCard{},
			now:   time.Now,
		}
	}
	card := PendingCard{Kind: "approval", ID: "card1275", ChatID: 7, SenderID: 9,
		Tool: "shell_exec", Summary: "shell_exec (destructive): ls",
		CreatedAt: time.Now(), ExpiresAt: time.Now().Add(time.Hour)}

	t.Run("symlink dir writes nothing outside", func(t *testing.T) {
		base := t.TempDir()
		outside := filepath.Join(base, "outside")
		if err := os.MkdirAll(outside, 0o700); err != nil {
			t.Fatal(err)
		}
		dir := filepath.Join(base, "data")
		if err := os.Symlink(outside, dir); err != nil {
			t.Fatal(err)
		}
		s := newStore(filepath.Join(dir, "pending-cards.json"))
		if err := s.Put(card); err == nil {
			t.Fatal("symlinked dir: Put succeeded, want refusal error")
		}
		entries, rerr := os.ReadDir(outside)
		if rerr != nil {
			t.Fatal(rerr)
		}
		if len(entries) != 0 {
			t.Fatalf("symlink target not empty after refused save: %v", entries)
		}
		if _, ok := s.Get(card.ID); !ok {
			t.Fatal("card lost from memory after refused save, want fail-open keep")
		}
	})

	t.Run("target file symlink replaced victim untouched", func(t *testing.T) {
		base := t.TempDir()
		victim := filepath.Join(base, "victim")
		if err := os.WriteFile(victim, []byte("victim\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		dir := filepath.Join(base, "data")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, "pending-cards.json")
		if err := os.Symlink(victim, path); err != nil {
			t.Fatal(err)
		}
		if err := newStore(path).Put(card); err != nil {
			t.Fatalf("target-file symlink: Put failed: %v", err)
		}
		got, err := os.ReadFile(victim)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != "victim\n" {
			t.Fatalf("victim overwritten through target symlink: %q", got)
		}
		if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() {
			t.Fatalf("saved path is not a regular file: %v %v", info, err)
		}
		data, err := os.ReadFile(path)
		if err != nil || !strings.Contains(string(data), card.ID) {
			t.Fatalf("saved file does not hold the card: %v %q", err, data)
		}
	})

	t.Run("absent dir created saves 0600", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "data", "pending-cards.json")
		if err := newStore(path).Put(card); err != nil {
			t.Fatalf("absent dir: Put failed: %v", err)
		}
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("saved mode = %o, want 600", info.Mode().Perm())
		}
	})

	t.Run("non-dir errors", func(t *testing.T) {
		base := t.TempDir()
		dir := filepath.Join(base, "data")
		if err := os.WriteFile(dir, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := newStore(filepath.Join(dir, "pending-cards.json")).Put(card); err == nil {
			t.Fatal("non-dir: Put succeeded, want error")
		}
	})

	t.Run("empty path stays in-memory", func(t *testing.T) {
		s := newStore("")
		if err := s.Put(card); err != nil {
			t.Fatalf("empty path: Put failed: %v", err)
		}
		if _, ok := s.Get(card.ID); !ok {
			t.Fatal("empty path: card not kept in memory")
		}
	})
}
