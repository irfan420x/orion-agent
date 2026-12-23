package roles

import (
	"os"
	"path/filepath"
	"testing"
)

// rolesdir1300: the roles DIRECTORY itself was never Lstat'ed.
// LoadDir ReadDir, LoadNamed Stat+LoadFile (spawn-time), and
// EnsurePresets MkdirAll+O_EXCL-create all followed a planted
// symlink at <dataDir>/roles, so role definitions loaded from —
// and preset files were written into — a directory outside the
// data dir. Per-file symlink-to-regular inside a real roles dir
// is deliberate policy (statecap12/35) and stays.

const rolesdir1300Role = "---\nname: evil\ntools: [file_read]\nbudget_tokens: 30000\n---\nplanted prompt\n"

func TestRolesdir1300SymlinkedDirRefused(t *testing.T) {
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "evil.md"), []byte(rolesdir1300Role), 0o600); err != nil {
		t.Fatal(err)
	}
	dataDir := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(dataDir, RolesDir)); err != nil {
		t.Fatal(err)
	}

	if all, err := LoadDir(dataDir, testTools); err == nil || len(all) != 0 {
		t.Errorf("LoadDir through symlinked roles dir = %v, %v; want refusal, nothing loaded", all, err)
	}
	if r, err := LoadNamed(dataDir, "evil", testTools); err == nil {
		t.Errorf("LoadNamed through symlinked roles dir = %+v, nil; want refusal", r)
	}
	created, err := EnsurePresets(dataDir)
	if err == nil || len(created) != 0 {
		t.Errorf("EnsurePresets through symlinked roles dir = %v, %v; want refusal, nothing created", created, err)
	}
	for name := range Presets {
		if _, err := os.Stat(filepath.Join(outside, name+".md")); !os.IsNotExist(err) {
			t.Errorf("preset %s written outside the data dir (stat err = %v)", name, err)
		}
	}
	if names := Names(dataDir); len(names) != 0 {
		t.Errorf("Names through symlinked roles dir = %v; want empty", names)
	}
}

func TestRolesdir1300PreservedSemantics(t *testing.T) {
	// Absent dir: LoadDir empty set, LoadNamed unknown-role loud,
	// EnsurePresets creates.
	dataDir := t.TempDir()
	if all, err := LoadDir(dataDir, testTools); err != nil || len(all) != 0 {
		t.Errorf("LoadDir absent dir = %v, %v; want empty, nil", all, err)
	}
	if _, err := LoadNamed(dataDir, "research", testTools); err == nil {
		t.Error("LoadNamed absent dir = nil error; want unknown-role refusal")
	}
	if _, err := EnsurePresets(dataDir); err != nil {
		t.Fatalf("EnsurePresets absent dir: %v", err)
	}
	if r, err := LoadNamed(dataDir, "research", testTools); err != nil || r.Name != "research" {
		t.Errorf("LoadNamed preset = %+v, %v; want research", r, err)
	}

	// Symlinked ANCESTOR above the roles dir keeps working (final
	// component only is checked).
	parent := t.TempDir()
	realData := filepath.Join(parent, "real")
	if err := os.MkdirAll(realData, 0o700); err != nil {
		t.Fatal(err)
	}
	writeRole(t, realData, "helper", "---\nname: helper\ntools: [file_read]\n---\nhelp\n")
	linkData := filepath.Join(parent, "link")
	if err := os.Symlink(realData, linkData); err != nil {
		t.Fatal(err)
	}
	if all, err := LoadDir(linkData, testTools); err != nil || len(all) != 1 {
		t.Errorf("LoadDir via ancestor symlink = %v, %v; want 1 role", all, err)
	}

	// Per-file symlink-to-regular inside a real roles dir still
	// loads (deliberate statecap policy, unchanged).
	target := filepath.Join(t.TempDir(), "linked.md")
	if err := os.WriteFile(target, []byte("---\nname: linked\ntools: [file_read]\n---\nlinked prompt\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(realData, RolesDir, "linked.md")); err != nil {
		t.Fatal(err)
	}
	if r, err := LoadNamed(realData, "linked", testTools); err != nil || r.Prompt != "linked prompt" {
		t.Errorf("LoadNamed per-file symlink = %+v, %v; want loaded", r, err)
	}
}

func TestRolesdir1300NonDirRefused(t *testing.T) {
	dataDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dataDir, RolesDir), []byte("not a dir"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadDir(dataDir, testTools); err == nil {
		t.Error("LoadDir non-dir roles path = nil error; want refusal")
	}
	if _, err := LoadNamed(dataDir, "research", testTools); err == nil {
		t.Error("LoadNamed non-dir roles path = nil error; want refusal")
	}
	if _, err := EnsurePresets(dataDir); err == nil {
		t.Error("EnsurePresets non-dir roles path = nil error; want refusal")
	}
}
