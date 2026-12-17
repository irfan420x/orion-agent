package permissions

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// r238: readDiskRules must refuse a symlinked/non-regular or
// over-cap permissions.json (pendcap r237 bound the pending-card
// store; the rules file — no MAC, allow rules inside — had no
// bound at all). Refusal is the existing corrupt-file semantics:
// sticky LoadError, nothing granted, saves refused, file and
// symlink target byte-identical (contract §2.2).
func TestRuleStoreLoadRefusesSymlink238(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "planted.json")
	body := []byte(`{"version":2,"rules":{"shell_exec":"allow"}}` + "\n")
	if err := os.WriteFile(target, body, 0o600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "permissions.json")
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	s := NewRuleStore(path)
	if action, ok := s.Lookup("shell_exec"); ok {
		t.Errorf("allow rule loaded through symlinked rules file: %q", action)
	}
	if s.LoadError() == nil {
		t.Error("symlinked rules file: LoadError nil, want sticky refusal")
	}
	if err := s.SetForChat(1, "web_fetch", ActionAllow); err == nil {
		t.Error("Set on refused rules file succeeded, want save refused")
	}
	if fi, err := os.Lstat(path); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Errorf("rules path no longer the planted symlink (err %v)", err)
	}
	if data, err := os.ReadFile(target); err != nil || string(data) != string(body) {
		t.Errorf("symlink target changed: %q err %v", data, err)
	}
}

func TestRuleStoreLoadRefusesOverCap238(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "permissions.json")
	// Valid JSON padded with trailing whitespace past the cap:
	// parses fine today, must be refused unread-whole.
	body := `{"version":2,"rules":{"shell_exec":"allow"}}` + strings.Repeat(" ", (4<<20)+1)
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	s := NewRuleStore(path)
	if action, ok := s.Lookup("shell_exec"); ok {
		t.Errorf("allow rule loaded from over-cap rules file: %q", action)
	}
	if s.LoadError() == nil {
		t.Error("over-cap rules file: LoadError nil, want sticky refusal")
	}
	if err := s.SetForChat(1, "web_fetch", ActionAllow); err == nil {
		t.Error("Set on refused rules file succeeded, want save refused")
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != body {
		t.Errorf("over-cap rules file changed (len %d, err %v)", len(data), err)
	}
}

// Innocent: a regular in-cap rules file loads and mutates exactly
// as before.
func TestRuleStoreLoadRegularInnocent238(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "permissions.json")
	if err := os.WriteFile(path, []byte(`{"version":2,"rules":{"1:web_fetch":"allow"}}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := NewRuleStore(path)
	if err := s.LoadError(); err != nil {
		t.Fatalf("regular rules file refused: %v", err)
	}
	if action, ok := s.LookupForChat(1, "web_fetch"); !ok || action != ActionAllow {
		t.Errorf("regular rule not loaded: %q %v", action, ok)
	}
	if err := s.SetForChat(1, "shell_exec", ActionDeny); err != nil {
		t.Errorf("Set on regular rules file failed: %v", err)
	}
}
