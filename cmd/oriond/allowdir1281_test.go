package main

// allowdir1281: writeAllowAllState guarded only the final file
// (O_NOFOLLOW, statecap27); a planted symlink at the parent dir
// (cfg.DataDir in neutralizeRestoredAllowAll) resolved the
// in-place truncate into the link target, outside the intended
// dir. The dir leg must refuse symlink/non-dir, while a real
// dir, a symlinked ancestor, and the statecap27 target-file
// refusal keep today's behaviour. No MkdirAll is added: an
// absent dir keeps today's error leg.

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestWriteAllowAllStateSymlinkDir1281(t *testing.T) {
	t.Run("symlink dir refused, target untouched", func(t *testing.T) {
		base := t.TempDir()
		real := filepath.Join(base, "real")
		if err := os.Mkdir(real, 0o700); err != nil {
			t.Fatal(err)
		}
		victim := filepath.Join(real, "allow-all-until")
		if err := os.WriteFile(victim, []byte("orig\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(base, "data")
		if err := os.Symlink(real, link); err != nil {
			t.Fatal(err)
		}
		if err := writeAllowAllState(filepath.Join(link, "allow-all-until"), []byte("pwned\n")); err == nil {
			t.Fatal("write through symlinked dir returned nil error, want refusal")
		}
		data, err := os.ReadFile(victim)
		if err != nil || string(data) != "orig\n" {
			t.Fatalf("symlink target file = %q, %v; want orig untouched", data, err)
		}
	})

	t.Run("neutralize symlinked data dir warns, window file untouched", func(t *testing.T) {
		base := t.TempDir()
		real := filepath.Join(base, "real")
		if err := os.Mkdir(real, 0o700); err != nil {
			t.Fatal(err)
		}
		future := time.Now().Add(time.Hour).Format(time.RFC3339Nano) + "\n"
		victim := filepath.Join(real, "allow-all-until")
		if err := os.WriteFile(victim, []byte(future), 0o600); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(base, "data")
		if err := os.Symlink(real, link); err != nil {
			t.Fatal(err)
		}
		closed, err := neutralizeRestoredAllowAll(link)
		if err == nil || closed {
			t.Fatalf("neutralize through symlinked dir = %v, %v; want false, error (caller warns)", closed, err)
		}
		data, rerr := os.ReadFile(victim)
		if rerr != nil || string(data) != future {
			t.Fatalf("target deadline = %q, %v; want untouched future deadline", data, rerr)
		}
	})

	t.Run("real dir overwrite preserved", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "allow-all-until")
		if err := writeAllowAllState(path, []byte("first")); err != nil {
			t.Fatal(err)
		}
		if err := writeAllowAllState(path, []byte("second")); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(path)
		if err != nil || string(data) != "second" {
			t.Fatalf("real-dir overwrite = %q, %v", data, err)
		}
		info, err := os.Stat(path)
		if err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf("mode = %v, %v; want 0600", info.Mode(), err)
		}
	})

	t.Run("symlinked ancestor allowed", func(t *testing.T) {
		base := t.TempDir()
		real := filepath.Join(base, "real")
		sub := filepath.Join(real, "data")
		if err := os.MkdirAll(sub, 0o700); err != nil {
			t.Fatal(err)
		}
		ancestor := filepath.Join(base, "link")
		if err := os.Symlink(real, ancestor); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(ancestor, "data", "allow-all-until")
		if err := writeAllowAllState(path, []byte("ok\n")); err != nil {
			t.Fatalf("write under symlinked ancestor: %v", err)
		}
		data, err := os.ReadFile(filepath.Join(sub, "allow-all-until"))
		if err != nil || string(data) != "ok\n" {
			t.Fatalf("ancestor write landed %q, %v; want ok", data, err)
		}
	})

	t.Run("target file symlink still refused", func(t *testing.T) {
		dir := t.TempDir()
		target := filepath.Join(dir, "target")
		if err := os.WriteFile(target, []byte("orig"), 0o600); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(dir, "allow-all-until")
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
		if err := writeAllowAllState(link, []byte("pwned")); err == nil {
			t.Fatal("write through target symlink returned nil error, want refusal")
		}
		data, err := os.ReadFile(target)
		if err != nil || string(data) != "orig" {
			t.Fatalf("target = %q, %v; want orig untouched", data, err)
		}
		if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("planted link = %v, %v; want link left in place", info, err)
		}
	})

	t.Run("absent dir errors, not created", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "missing")
		if err := writeAllowAllState(filepath.Join(dir, "allow-all-until"), []byte("x")); err == nil {
			t.Fatal("write into absent dir returned nil error")
		}
		if _, err := os.Lstat(dir); !os.IsNotExist(err) {
			t.Fatalf("absent dir was created (lstat err=%v); no MkdirAll leg", err)
		}
	})

	t.Run("non-dir parent refused", func(t *testing.T) {
		base := t.TempDir()
		file := filepath.Join(base, "data")
		if err := os.WriteFile(file, []byte("orig"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := writeAllowAllState(filepath.Join(file, "allow-all-until"), []byte("x")); err == nil {
			t.Fatal("write under regular-file parent returned nil error")
		}
		data, err := os.ReadFile(file)
		if err != nil || string(data) != "orig" {
			t.Fatalf("parent file = %q, %v; want orig untouched", data, err)
		}
	})
}
