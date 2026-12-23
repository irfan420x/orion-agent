package permissions

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// permclean1316: the 1275-1277 dir checks Lstat filepath.Dir(path),
// which is already Clean, so trailing-slash/dot spelling of the
// final dir was already refused. The uncovered spelling is ".."
// after a symlinked component in the file path itself:
// "<base>/link/../permissions.json" with link -> <outside>/sub.
// Dir() collapses link/.. lexically (dir check sees <base>, save
// writes the lexical file), but the read legs opened s.path
// verbatim and filesystem-resolved link/.. to
// <outside>/permissions.json — pre-planted allow rules loaded
// (no MAC), and pending cards Put via that spelling did not
// survive reload via the same spelling. Constructors must Clean
// the path (empty preserved) so every leg agrees lexically.
func TestPermclean1316RulesDotDotAfterSymlink(t *testing.T) {
	base := t.TempDir()
	outside := filepath.Join(base, "outside")
	if err := os.MkdirAll(filepath.Join(outside, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	planted := `{"version":2,"rules":{"shell_exec":"allow"}}` + "\n"
	if err := os.WriteFile(filepath.Join(outside, "permissions.json"), []byte(planted), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "sub"), filepath.Join(base, "link")); err != nil {
		t.Fatal(err)
	}
	// String concat, not Join: Join would Clean the spelling away.
	path := base + "/link/../permissions.json"
	s := NewRuleStore(path)
	if _, ok := s.Lookup("shell_exec"); ok {
		t.Fatal("allow rule loaded through link/../ spelling, want lexical file (absent)")
	}
	if err := s.LoadError(); err != nil {
		t.Fatalf("LoadError = %v, want nil for absent lexical file", err)
	}
	if err := s.Set("read_file", ActionAllow); err != nil {
		t.Fatalf("Set via link/../ spelling: %v", err)
	}
	if _, err := os.Stat(filepath.Join(base, "permissions.json")); err != nil {
		t.Fatalf("lexical rules file not written: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(outside, "permissions.json"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != planted {
		t.Fatalf("outside planted file changed: %q", got)
	}
	s2 := NewRuleStore(path)
	if _, ok := s2.Lookup("read_file"); !ok {
		t.Fatal("rule Set via link/../ spelling lost on reload via same spelling")
	}
	if _, ok := s2.Lookup("shell_exec"); ok {
		t.Fatal("planted allow loaded on reload through link/../ spelling")
	}
}

func TestPermclean1316CardsDotDotAfterSymlink(t *testing.T) {
	base := t.TempDir()
	outside := filepath.Join(base, "outside")
	if err := os.MkdirAll(filepath.Join(outside, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "sub"), filepath.Join(base, "link")); err != nil {
		t.Fatal(err)
	}
	path := base + "/link/../pending-cards.json"
	card := PendingCard{Kind: "approval", ID: "card1316", ChatID: 7, SenderID: 9,
		Tool: "shell_exec", Summary: "shell_exec (destructive): ls",
		CreatedAt: time.Now(), ExpiresAt: time.Now().Add(time.Hour)}
	s := NewPendingCardStore(path)
	if err := s.Put(card); err != nil {
		t.Fatalf("Put via link/../ spelling: %v", err)
	}
	if _, err := os.Stat(filepath.Join(outside, "pending-cards.json")); !os.IsNotExist(err) {
		t.Fatalf("cards file landed outside lexical dir, stat err = %v", err)
	}
	s2 := NewPendingCardStore(path)
	if _, ok := s2.Get(card.ID); !ok {
		t.Fatal("card Put via link/../ spelling lost on reload via same spelling")
	}
}

func TestPermclean1316Preserved(t *testing.T) {
	t.Run("real dir dotdot same file", func(t *testing.T) {
		base := t.TempDir()
		if err := os.MkdirAll(filepath.Join(base, "a"), 0o700); err != nil {
			t.Fatal(err)
		}
		path := base + "/a/../permissions.json"
		s := NewRuleStore(path)
		if err := s.Set("read_file", ActionAllow); err != nil {
			t.Fatal(err)
		}
		if _, ok := NewRuleStore(path).Lookup("read_file"); !ok {
			t.Fatal("real-dir a/../ spelling: rule lost on reload")
		}
	})

	t.Run("symlinked ancestor allowed", func(t *testing.T) {
		base := t.TempDir()
		if err := os.MkdirAll(filepath.Join(base, "real", "data"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(base, "real"), filepath.Join(base, "ancestor")); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(base, "ancestor", "data", "permissions.json")
		s := NewRuleStore(path)
		if err := s.Set("read_file", ActionAllow); err != nil {
			t.Fatalf("symlinked ancestor: Set refused: %v", err)
		}
		if _, ok := NewRuleStore(path).Lookup("read_file"); !ok {
			t.Fatal("symlinked ancestor: rule lost on reload")
		}
	})

	t.Run("final dir symlink dot spelling refused", func(t *testing.T) {
		base := t.TempDir()
		outside := filepath.Join(base, "outside")
		if err := os.MkdirAll(outside, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(base, "link")); err != nil {
			t.Fatal(err)
		}
		s := NewRuleStore(base + "/link/./permissions.json")
		if err := s.Set("shell_exec", ActionAllow); err == nil {
			t.Fatal("final-dir symlink spelled link/.: Set succeeded, want refusal")
		}
		if _, ok := s.Lookup("shell_exec"); ok {
			t.Fatal("refused allow took effect in-process, want fail-closed")
		}
		entries, err := os.ReadDir(outside)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 0 {
			t.Fatalf("symlink target not empty after refused save: %v", entries)
		}
	})

	t.Run("absent dir and empty path", func(t *testing.T) {
		base := t.TempDir()
		path := filepath.Join(base, "new", "permissions.json")
		s := NewRuleStore(path)
		if err := s.Set("read_file", ActionAllow); err != nil {
			t.Fatalf("absent dir: Set refused: %v", err)
		}
		if _, ok := NewRuleStore(path).Lookup("read_file"); !ok {
			t.Fatal("absent dir: rule lost on reload")
		}
		empty := NewRuleStore("")
		if err := empty.Set("read_file", ActionAllow); err != nil {
			t.Fatalf("empty path rules: %v", err)
		}
		if _, ok := empty.Lookup("read_file"); !ok {
			t.Fatal("empty path rules: Lookup lost")
		}
		cards := NewPendingCardStore("")
		card := PendingCard{Kind: "approval", ID: "card1316empty", ChatID: 7, SenderID: 9,
			CreatedAt: time.Now(), ExpiresAt: time.Now().Add(time.Hour)}
		if err := cards.Put(card); err != nil {
			t.Fatalf("empty path cards: %v", err)
		}
		if _, ok := cards.Get(card.ID); !ok {
			t.Fatal("empty path cards: Get lost")
		}
	})
}
