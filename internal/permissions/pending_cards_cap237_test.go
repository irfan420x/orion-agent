package permissions

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// r237: the pending-cards store load must not follow a planted
// symlink, load a planted huge file whole into memory, or read
// a planted huge key file whole. Neighbouring state files
// (planning, telegram offset) already cap + refuse symlinks;
// this store only had MAC/atomicity. Refusal semantics match
// the existing corrupt-file path: no cards, never a startup
// failure, never a granted approval.
func TestPendingCardStoreLoadRefusesSymlinkAndOverCap237(t *testing.T) {
	card := PendingCard{Kind: "approval", ID: "cap237", ChatID: 1, SenderID: 2, Tool: "web_fetch",
		CreatedAt: time.Now(), ExpiresAt: time.Now().Add(time.Hour)}

	// Symlinked store: valid signed cards behind a link must not
	// load, and the link target must stay byte-identical.
	dir := t.TempDir()
	real := filepath.Join(dir, "real.json")
	s := NewPendingCardStore(real)
	if err := s.Put(card); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(real)
	if err != nil {
		t.Fatal(err)
	}
	// Same key beside the link path, so MAC would verify if read.
	keyData, err := os.ReadFile(real + ".key")
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "pending-cards.json")
	if err := os.WriteFile(link+".key", keyData, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if _, ok := NewPendingCardStore(link).Get("cap237"); ok {
		t.Error("card loaded through symlinked store, want refusal")
	}
	after, err := os.ReadFile(real)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Error("symlink target modified by refused load")
	}

	// Over-cap store: valid signed JSON padded past the cap with
	// trailing whitespace must not load.
	dir2 := t.TempDir()
	path2 := filepath.Join(dir2, "pending-cards.json")
	s2 := NewPendingCardStore(path2)
	if err := s2.Put(card); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path2)
	if err != nil {
		t.Fatal(err)
	}
	padded := append(data, []byte(strings.Repeat(" ", 5<<20))...)
	if err := os.WriteFile(path2, padded, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok := NewPendingCardStore(path2).Get("cap237"); ok {
		t.Error("card loaded from over-cap store, want refusal")
	}

	// Innocent: the same card at normal size still round-trips.
	dir3 := t.TempDir()
	path3 := filepath.Join(dir3, "pending-cards.json")
	if err := NewPendingCardStore(path3).Put(card); err != nil {
		t.Fatal(err)
	}
	if _, ok := NewPendingCardStore(path3).Get("cap237"); !ok {
		t.Error("normal-size store no longer round-trips")
	}
}

func TestPendingCardKeyOverCapReplaced237(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "pending-cards.json")
	// Valid hex key padded with 100 KiB of spaces: TrimSpace
	// makes it decode today, so the whole file is read and kept.
	known := strings.Repeat("ab", 32)
	padded := known + strings.Repeat(" ", 100<<10) + "\n"
	if err := os.WriteFile(path+".key", []byte(padded), 0o600); err != nil {
		t.Fatal(err)
	}
	s := NewPendingCardStore(path)
	fi, err := os.Stat(path + ".key")
	if err != nil {
		t.Fatal(err)
	}
	if fi.Size() > 4096 {
		t.Errorf("over-cap key kept at %d bytes, want replaced with a fresh key", fi.Size())
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("key mode = %o, want 600", fi.Mode().Perm())
	}
	// The store still works under the fresh key.
	card := PendingCard{Kind: "approval", ID: "k237", ChatID: 1, SenderID: 2, Tool: "web_fetch",
		CreatedAt: time.Now(), ExpiresAt: time.Now().Add(time.Hour)}
	if err := s.Put(card); err != nil {
		t.Fatal(err)
	}
	if _, ok := NewPendingCardStore(path).Get("k237"); !ok {
		t.Error("card did not round-trip after over-cap key replacement")
	}
}
