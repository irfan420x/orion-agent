package messaging

// gatewayload1282 (round 1282 Lane B): WithAllowAllPersisted
// loaded <dataDir>/allow-all-until without Lstat-ing dataDir, so
// a planted symlink at dataDir resolved the load into its
// target — a future deadline planted there resumed the
// allow-all window (every chat allowed), and no file there
// opened a fresh window and persisted through the link. The
// bounded read guards only the final file (statecap14). Fix:
// symlink/non-dir dataDir fails closed with a loud log, never
// the missing-file fresh-window leg; absent dir, plain dir,
// symlinked ancestor and target-file symlink keep today's
// behaviour.

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWithAllowAllPersistedSymlinkDir1282(t *testing.T) {
	writeDeadline := func(t *testing.T, dir string, deadline time.Time) string {
		t.Helper()
		path := filepath.Join(dir, AllowAllStateFileName)
		if err := os.WriteFile(path, []byte(deadline.Format(time.RFC3339Nano)+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	build := func(t *testing.T, dataDir string) (*TelegramGateway, []string) {
		t.Helper()
		var logs []string
		g, err := NewTelegramGateway(testToken,
			WithLogger(func(format string, args ...any) {
				logs = append(logs, fmt.Sprintf(format, args...))
			}),
			WithAllowAllPersisted(10*time.Minute, dataDir))
		if err != nil {
			t.Fatal(err)
		}
		return g, logs
	}

	t.Run("symlink dir future deadline in target refused", func(t *testing.T) {
		base := t.TempDir()
		target := filepath.Join(base, "target")
		if err := os.Mkdir(target, 0o700); err != nil {
			t.Fatal(err)
		}
		path := writeDeadline(t, target, time.Now().Add(5*time.Minute))
		before, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(base, "data")
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
		g, logs := build(t, link)
		if g.IsChatAllowed(12345) {
			t.Fatal("future deadline via symlinked data dir: chat allowed, want refused (fail closed)")
		}
		if joined := strings.Join(logs, "\n"); !strings.Contains(joined, link) {
			t.Errorf("logs %q do not name the symlinked data dir %q", joined, link)
		}
		after, err := os.ReadFile(path)
		if err != nil || string(after) != string(before) {
			t.Fatalf("target state file changed: err=%v identical=%v", err, string(after) == string(before))
		}
	})

	t.Run("symlink dir no file in target refused and nothing written", func(t *testing.T) {
		base := t.TempDir()
		target := filepath.Join(base, "target")
		if err := os.Mkdir(target, 0o700); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(base, "data")
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
		g, _ := build(t, link)
		if g.IsChatAllowed(12345) {
			t.Fatal("symlinked data dir with no state file: chat allowed, want refused (not the fresh-window leg)")
		}
		if _, err := os.Lstat(filepath.Join(target, AllowAllStateFileName)); !os.IsNotExist(err) {
			t.Fatalf("state file created in symlink target: err=%v, want not-exist", err)
		}
	})

	t.Run("real dir future deadline resumes", func(t *testing.T) {
		dir := t.TempDir()
		writeDeadline(t, dir, time.Now().Add(5*time.Minute))
		g, _ := build(t, dir)
		if !g.IsChatAllowed(12345) {
			t.Fatal("future deadline in real dir: chat refused, want allowed")
		}
	})

	t.Run("symlinked ancestor plain final dir resumes", func(t *testing.T) {
		base := t.TempDir()
		realParent := filepath.Join(base, "real-parent")
		dataDir := filepath.Join(realParent, "data")
		if err := os.MkdirAll(dataDir, 0o700); err != nil {
			t.Fatal(err)
		}
		writeDeadline(t, dataDir, time.Now().Add(5*time.Minute))
		linkParent := filepath.Join(base, "link-parent")
		if err := os.Symlink(realParent, linkParent); err != nil {
			t.Fatal(err)
		}
		g, _ := build(t, filepath.Join(linkParent, "data"))
		if !g.IsChatAllowed(12345) {
			t.Fatal("future deadline under symlinked ancestor: chat refused, want allowed")
		}
	})

	t.Run("absent dir opens fresh and persists", func(t *testing.T) {
		dataDir := filepath.Join(t.TempDir(), "data")
		g, _ := build(t, dataDir)
		if !g.IsChatAllowed(12345) {
			t.Fatal("absent data dir: chat refused, want allowed (fresh window)")
		}
		if _, err := os.Stat(filepath.Join(dataDir, AllowAllStateFileName)); err != nil {
			t.Fatalf("absent data dir: state file not persisted: %v", err)
		}
	})

	t.Run("non-dir data dir refused", func(t *testing.T) {
		dataDir := filepath.Join(t.TempDir(), "data")
		if err := os.WriteFile(dataDir, []byte("not a dir"), 0o600); err != nil {
			t.Fatal(err)
		}
		g, _ := build(t, dataDir)
		if g.IsChatAllowed(12345) {
			t.Fatal("non-dir data dir: chat allowed, want refused (fail closed)")
		}
	})

	t.Run("target file symlink inside real dir unchanged", func(t *testing.T) {
		dir := t.TempDir()
		real := filepath.Join(dir, "real-deadline")
		deadline := time.Now().Add(5 * time.Minute)
		if err := os.WriteFile(real, []byte(deadline.Format(time.RFC3339Nano)+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(real, filepath.Join(dir, AllowAllStateFileName)); err != nil {
			t.Fatal(err)
		}
		g, _ := build(t, dir)
		if !g.IsChatAllowed(12345) {
			t.Fatal("valid deadline via target-file symlink: chat refused, want allowed (statecap14)")
		}
	})
}
