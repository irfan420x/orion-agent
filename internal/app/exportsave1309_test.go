package app

// exportsave1309: the conversation-export saver dir
// (<DataDir>/exports, an app-constructed final component) must not
// be followed when it is a planted symlink — MkdirAll no-ops on
// the link and writeExportFile's final-file guard then creates the
// export (full conversation history, 0600) in the link target,
// outside the data dir. Same containment class as
// statssave1297/errlog1308.

import (
	"os"
	"path/filepath"
	"testing"
)

func TestExportsave1309SymlinkedExportsDirRefused(t *testing.T) {
	a := testApp(t)
	defer a.Close()
	victim := filepath.Join(t.TempDir(), "victim")
	if err := os.Mkdir(victim, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, filepath.Join(a.Config.DataDir, "exports")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := a.ExportConversation(111, "chat A", 0, 0); err == nil {
		t.Fatal("ExportConversation through symlinked exports dir succeeded, want refusal")
	}
	entries, err := os.ReadDir(victim)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("export landed in symlink target: %v", entries)
	}
}

func TestExportsave1309SymlinkedAncestorAllowed(t *testing.T) {
	base := t.TempDir()
	real := filepath.Join(base, "real")
	if err := os.MkdirAll(filepath.Join(real, "data"), 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	a := testAppOnDir(t, filepath.Join(link, "data"))
	defer a.Close()
	path, _, err := a.ExportConversation(111, "chat A", 0, 0)
	if err != nil {
		t.Fatalf("ExportConversation under symlinked ancestor: %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("export file missing at %s: %v", path, err)
	}
}

func TestExportsave1309AbsentExportsDirCreated(t *testing.T) {
	a := testApp(t)
	defer a.Close()
	path, _, err := a.ExportConversation(111, "chat A", 0, 0)
	if err != nil {
		t.Fatalf("ExportConversation with absent exports dir: %v", err)
	}
	dirInfo, err := os.Stat(filepath.Join(a.Config.DataDir, "exports"))
	if err != nil || !dirInfo.IsDir() || dirInfo.Mode().Perm() != 0o700 {
		t.Fatalf("exports dir = %v, %v; want plain 0700 dir", dirInfo, err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("export file = %v, %v; want 0600", info, err)
	}
}

func TestExportsave1309NonDirExportsRefused(t *testing.T) {
	a := testApp(t)
	defer a.Close()
	if err := os.WriteFile(filepath.Join(a.Config.DataDir, "exports"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := a.ExportConversation(111, "chat A", 0, 0); err == nil {
		t.Fatal("ExportConversation with regular-file exports succeeded, want refusal")
	}
}
