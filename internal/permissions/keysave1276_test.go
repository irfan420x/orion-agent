package permissions

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// keysave1276: loadOrCreateKey guarded the key file itself
// (Lstat-remove, O_NOFOLLOW, O_EXCL 0600) but never the store dir:
// a planted symlink at the dir made MkdirAll a no-op and created
// the HMAC key in the resolved target, and the existing-key leg
// read/chmodded/truncated-rewrote (or Remove()d a non-regular
// entry) through the same link. Same class as cardsave1275
// (saveLocked); this is its constructor-leg residual. Refusal must
// stay fail-open: ephemeral key, cards do not survive restart,
// never a granted approval, nothing touched outside.
func TestPendingCardKeySymlinkDir1276(t *testing.T) {
	t.Run("symlink dir creates no key outside", func(t *testing.T) {
		base := t.TempDir()
		outside := filepath.Join(base, "outside")
		if err := os.MkdirAll(outside, 0o700); err != nil {
			t.Fatal(err)
		}
		dir := filepath.Join(base, "data")
		if err := os.Symlink(outside, dir); err != nil {
			t.Fatal(err)
		}
		s := NewPendingCardStore(filepath.Join(dir, "pending-cards.json"))
		if len(s.key) < 32 {
			t.Fatalf("ephemeral key too short: %d bytes", len(s.key))
		}
		entries, err := os.ReadDir(outside)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 0 {
			t.Fatalf("key created through symlinked dir: %v", entries)
		}
	})

	t.Run("symlink dir leaves existing outside key untouched", func(t *testing.T) {
		base := t.TempDir()
		outside := filepath.Join(base, "outside")
		if err := os.MkdirAll(outside, 0o700); err != nil {
			t.Fatal(err)
		}
		// Corrupt key: unguarded leg truncates+rewrites it in place.
		victim := filepath.Join(outside, "pending-cards.json.key")
		if err := os.WriteFile(victim, []byte("victim\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(victim, 0o644); err != nil { // defeat umask
			t.Fatal(err)
		}
		dir := filepath.Join(base, "data")
		if err := os.Symlink(outside, dir); err != nil {
			t.Fatal(err)
		}
		_ = NewPendingCardStore(filepath.Join(dir, "pending-cards.json"))
		got, err := os.ReadFile(victim)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != "victim\n" {
			t.Fatalf("outside file rewritten through symlinked dir: %q", got)
		}
		info, err := os.Stat(victim)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o644 {
			t.Fatalf("outside file chmodded through symlinked dir: %o", info.Mode().Perm())
		}
	})

	t.Run("absent dir creates key 0600 and reloads it", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "data", "pending-cards.json")
		s1 := NewPendingCardStore(path)
		info, err := os.Stat(path + ".key")
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("key mode = %o, want 600", info.Mode().Perm())
		}
		s2 := NewPendingCardStore(path)
		if !bytes.Equal(s1.key, s2.key) {
			t.Fatal("reloaded key differs from created key")
		}
	})

	t.Run("key file symlink in real dir victim untouched", func(t *testing.T) {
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
		if err := os.Symlink(victim, path+".key"); err != nil {
			t.Fatal(err)
		}
		s := NewPendingCardStore(path)
		if len(s.key) < 32 {
			t.Fatalf("key too short: %d bytes", len(s.key))
		}
		got, err := os.ReadFile(victim)
		if err != nil || string(got) != "victim\n" {
			t.Fatalf("victim overwritten through key symlink: %q %v", got, err)
		}
		if info, err := os.Lstat(path + ".key"); err != nil || !info.Mode().IsRegular() {
			t.Fatalf("key path is not a regular file: %v %v", info, err)
		}
	})

	t.Run("non-dir dir ephemeral no panic", func(t *testing.T) {
		base := t.TempDir()
		dir := filepath.Join(base, "data")
		if err := os.WriteFile(dir, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		s := NewPendingCardStore(filepath.Join(dir, "pending-cards.json"))
		if len(s.key) < 32 {
			t.Fatalf("ephemeral key too short: %d bytes", len(s.key))
		}
		got, err := os.ReadFile(dir)
		if err != nil || string(got) != "x" {
			t.Fatalf("non-dir file touched: %q %v", got, err)
		}
	})
}
