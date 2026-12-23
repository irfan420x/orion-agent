package memory

// typedlink1332: listEntriesLocked included symlinked *.md
// entries (DirEntry.IsDir is false for a symlink to a file), so
// List/Headers/Footprint/scanExistingLocked read through the
// link and a planted outside .md entered typed recall. The
// memories dir itself was already guarded (typedsave1279 /
// memclean1315); the entry level was not. Symlink entries are
// now skipped at enumeration. Explicit Load(name) symlink
// follow stays pinned by TestStatecap16TypedSymlinkPinned and
// is deliberately not exercised here.

import (
	"os"
	"path/filepath"
	"testing"
)

func typedLink1332Outside(t *testing.T, dir, name string) string {
	t.Helper()
	data, err := MarshalTypedMemory(TypedMemory{
		Name: name, Description: "planted outside", Type: TypeUser,
		Body: "outside body must not enter recall",
	})
	if err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(dir, "outside.md")
	if err := os.WriteFile(outside, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return outside
}

func TestTypedLink1332SymlinkedEntryExcluded(t *testing.T) {
	dir := t.TempDir()
	s := mustTypedStore(t, dir)
	legit := TypedMemory{Name: "Legit", Description: "real file", Type: TypeUser, Body: "real body"}
	if err := s.Save(legit); err != nil {
		t.Fatal(err)
	}
	outside := typedLink1332Outside(t, dir, "Planted")
	if err := os.Symlink(outside, filepath.Join(s.memoriesDir, "planted.md")); err != nil {
		t.Fatal(err)
	}

	list, err := s.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(list) != 1 || list[0].Name != "Legit" {
		t.Fatalf("List = %+v, want only the legit real memory (symlinked outside .md excluded)", list)
	}

	headers, err := s.Headers()
	if err != nil {
		t.Fatalf("Headers: %v", err)
	}
	if len(headers) != 1 || headers[0].Name != "Legit" {
		t.Fatalf("Headers = %+v, want only the legit real memory (symlinked outside .md excluded from recall)", headers)
	}

	fp, err := s.Footprint()
	if err != nil {
		t.Fatalf("Footprint: %v", err)
	}
	if fp.Count != 1 {
		t.Fatalf("Footprint.Count = %d, want 1 (symlinked outside .md excluded)", fp.Count)
	}
}

func TestTypedLink1332DanglingSymlinkSkipped(t *testing.T) {
	dir := t.TempDir()
	s := mustTypedStore(t, dir)
	if err := s.Save(TypedMemory{Name: "Legit", Description: "real file", Type: TypeUser, Body: "real body"}); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "gone.md"), filepath.Join(s.memoriesDir, "dangling.md")); err != nil {
		t.Fatal(err)
	}
	list, err := s.List()
	if err != nil {
		t.Fatalf("List with dangling symlinked .md: %v, want skipped not error", err)
	}
	if len(list) != 1 || list[0].Name != "Legit" {
		t.Fatalf("List = %+v, want only the legit real memory", list)
	}
}

func TestTypedLink1332SymlinkedAncestorAllowed(t *testing.T) {
	base := t.TempDir()
	realData := filepath.Join(base, "real", "data")
	if err := os.MkdirAll(realData, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(filepath.Join(base, "real"), link); err != nil {
		t.Fatal(err)
	}
	s := mustTypedStore(t, filepath.Join(link, "data"))
	if err := s.Save(TypedMemory{Name: "Legit", Description: "real file", Type: TypeUser, Body: "real body"}); err != nil {
		t.Fatal(err)
	}
	list, err := s.List()
	if err != nil {
		t.Fatalf("List under symlinked ancestor: %v", err)
	}
	if len(list) != 1 || list[0].Name != "Legit" {
		t.Fatalf("List = %+v, want the legit memory under a symlinked ancestor", list)
	}
}
