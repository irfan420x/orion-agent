package permissions

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// rulessave1277: RuleStore mutateLocked did MkdirAll(dir) (no-op on
// a planted symlink dir), then filelock + readDiskRules +
// writeStateLocked CreateTemp(dir)+Rename with no symlink check, so
// the lock file, the read of pre-planted allow rules, and the
// persisted permissions.json all landed in the resolved target,
// outside the intended dir (same class as cardsave1275/
// keysave1276). Construction load() read through the same symlinked
// dir. The store must refuse a symlinked/non-dir dir fail-closed:
// Set returns an error and the allow never takes effect in-process;
// load refuses with empty rules. A symlinked target file is already
// refused on read (sticky load error) — pinned, not changed.
func TestRuleSaveSymlinkDir1277(t *testing.T) {
	t.Run("symlink dir set refused nothing outside", func(t *testing.T) {
		base := t.TempDir()
		outside := filepath.Join(base, "outside")
		if err := os.MkdirAll(outside, 0o700); err != nil {
			t.Fatal(err)
		}
		dir := filepath.Join(base, "data")
		if err := os.Symlink(outside, dir); err != nil {
			t.Fatal(err)
		}
		s := NewRuleStore(filepath.Join(dir, "permissions.json"))
		if err := s.Set("shell_exec", ActionAllow); err == nil {
			t.Fatal("symlinked dir: Set succeeded, want refusal error")
		}
		entries, rerr := os.ReadDir(outside)
		if rerr != nil {
			t.Fatal(rerr)
		}
		if len(entries) != 0 {
			t.Fatalf("symlink target not empty after refused save: %v", entries)
		}
		if _, ok := s.Lookup("shell_exec"); ok {
			t.Fatal("refused allow took effect in-process, want fail-closed")
		}
	})

	t.Run("symlink dir preplanted allow not loaded", func(t *testing.T) {
		base := t.TempDir()
		outside := filepath.Join(base, "outside")
		if err := os.MkdirAll(outside, 0o700); err != nil {
			t.Fatal(err)
		}
		planted := `{"version":2,"rules":{"shell_exec":"allow"}}` + "\n"
		if err := os.WriteFile(filepath.Join(outside, "permissions.json"), []byte(planted), 0o600); err != nil {
			t.Fatal(err)
		}
		dir := filepath.Join(base, "data")
		if err := os.Symlink(outside, dir); err != nil {
			t.Fatal(err)
		}
		s := NewRuleStore(filepath.Join(dir, "permissions.json"))
		if _, ok := s.Lookup("shell_exec"); ok {
			t.Fatal("allow rule loaded through symlinked dir, want refusal")
		}
		if s.LoadError() == nil {
			t.Fatal("symlinked dir: LoadError nil, want sticky refusal")
		}
	})

	t.Run("target file symlink refused victim untouched", func(t *testing.T) {
		base := t.TempDir()
		victim := filepath.Join(base, "victim")
		if err := os.WriteFile(victim, []byte("victim\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		dir := filepath.Join(base, "data")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, "permissions.json")
		if err := os.Symlink(victim, path); err != nil {
			t.Fatal(err)
		}
		s := NewRuleStore(path)
		if err := s.Set("shell_exec", ActionAllow); err == nil {
			t.Fatal("target-file symlink: Set succeeded, want sticky refusal")
		}
		got, err := os.ReadFile(victim)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != "victim\n" {
			t.Fatalf("victim overwritten through target symlink: %q", got)
		}
	})

	t.Run("absent dir created saves 0600 reloads", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "data", "permissions.json")
		s := NewRuleStore(path)
		if err := s.Set("shell_exec", ActionAllow); err != nil {
			t.Fatalf("absent dir: Set failed: %v", err)
		}
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("saved mode = %o, want 600", info.Mode().Perm())
		}
		data, err := os.ReadFile(path)
		if err != nil || !strings.Contains(string(data), "shell_exec") {
			t.Fatalf("saved file does not hold the rule: %v %q", err, data)
		}
		if a, ok := NewRuleStore(path).Lookup("shell_exec"); !ok || a != ActionAllow {
			t.Fatalf("reload Lookup = %q,%v, want allow,true", a, ok)
		}
	})

	t.Run("non-dir errors", func(t *testing.T) {
		base := t.TempDir()
		dir := filepath.Join(base, "data")
		if err := os.WriteFile(dir, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		s := NewRuleStore(filepath.Join(dir, "permissions.json"))
		if err := s.Set("shell_exec", ActionAllow); err == nil {
			t.Fatal("non-dir: Set succeeded, want error")
		}
	})

	t.Run("empty path stays in-memory", func(t *testing.T) {
		s := NewRuleStore("")
		if err := s.Set("shell_exec", ActionAllow); err != nil {
			t.Fatalf("empty path: Set failed: %v", err)
		}
		if a, ok := s.Lookup("shell_exec"); !ok || a != ActionAllow {
			t.Fatalf("empty path Lookup = %q,%v, want allow,true", a, ok)
		}
	})
}
