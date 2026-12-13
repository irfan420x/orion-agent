package skills

// M-D2 (P2-11): curated builtin default skills, embedded in the
// binary and seeded into <dataDir>/skills. The contract pinned
// here: >=12 defaults that all parse and validate, a bounded
// catalogue (token) cost, seeding that is idempotent, never
// overwrites user edits or a user skill of the same name/file,
// keeps a user-deleted default deleted (tombstone), upgrades only
// an untouched seeded copy, and fails closed on a corrupt
// manifest.

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestBuiltinDefaultsParseAndValidate(t *testing.T) {
	defaults, err := BuiltinDefaults()
	if err != nil {
		t.Fatalf("BuiltinDefaults: %v", err)
	}
	if len(defaults) < 12 {
		t.Fatalf("builtin defaults = %d, want >= 12", len(defaults))
	}
	known := map[string]bool{}
	for _, name := range KnownBuiltInTools() {
		known[name] = true
	}
	names := map[string]bool{}
	files := map[string]bool{}
	for _, d := range defaults {
		if names[d.Name] {
			t.Errorf("duplicate builtin name %q", d.Name)
		}
		names[d.Name] = true
		if files[d.FileName] {
			t.Errorf("duplicate builtin file %q", d.FileName)
		}
		files[d.FileName] = true
		if d.Version < 1 {
			t.Errorf("%s: version = %d, want >= 1", d.Name, d.Version)
		}
		if !strings.Contains(d.Content, "orion-builtin") {
			t.Errorf("%s: missing provenance marker", d.Name)
		}
		if strings.Contains(strings.ToLower(d.Content), "whatsapp") {
			t.Errorf("%s: must not mention WhatsApp", d.Name)
		}
		if len(d.Content) > 3072 {
			t.Errorf("%s: body = %d bytes, want <= 3072 (concise)", d.Name, len(d.Content))
		}
		if err := validateSkillContent(d.Content); err != nil {
			t.Errorf("%s: validateSkillContent: %v", d.Name, err)
		}
		parsed, warnings := parseSkillWithKnownTools(d.FileName, d.Content, known)
		if len(warnings) > 0 {
			t.Errorf("%s: parse warnings %v", d.Name, warnings)
		}
		if parsed.Name != d.Name {
			t.Errorf("%s: parsed name %q", d.Name, parsed.Name)
		}
		if parsed.Description == "" {
			t.Errorf("%s: empty description", d.Name)
		}
		if n := utf8.RuneCountInString(parsed.Description); n > 110 {
			t.Errorf("%s: description = %d runes, want <= 110", d.Name, n)
		}
		for _, tool := range parsed.Tools {
			if !known[tool] {
				t.Errorf("%s: unknown tool %q in ## Tools", d.Name, tool)
			}
		}
		// Guidance/style defaults must not restrict the turn they
		// guide: ## Tools is enforced (provider list filtered +
		// hard block), so token-budget allowing only tool_search
		// would block the very work it is meant to make cheap
		// (M-D2 fix round 1). They omit ## Tools entirely, like
		// bengali-replies; workflow skills keep theirs.
		switch d.Name {
		case "bengali-replies", "memory-hygiene", "token-budget",
			"shell-safety", "troubleshooting", "downloads":
			if len(parsed.Tools) > 0 {
				t.Errorf("%s: guidance skill declares ## Tools %v, want none (must not restrict the turn)", d.Name, parsed.Tools)
			}
		}
	}
}

// TestBuiltinCatalogTokenBudget pins the catalogue-lines part of
// the default set's always-on cost: core.skillSection renders one
// line per skill (name + quoted description; allowed-tools lists
// are not in the catalogue) into every system prompt. This is a
// sub-budget only — the FULL section cost including the fixed
// header and untrusted-data footer is pinned by
// core.TestBuiltinDefaultSkillSectionCost and, exactly, by
// core.TestBuiltinSkillCatalogueSizeAfterAllowedToolsTrim
// (455 CountTokens/call).
func TestBuiltinCatalogTokenBudget(t *testing.T) {
	defaults, err := BuiltinDefaults()
	if err != nil {
		t.Fatalf("BuiltinDefaults: %v", err)
	}
	known := map[string]bool{}
	for _, name := range KnownBuiltInTools() {
		known[name] = true
	}
	total := 0
	for _, d := range defaults {
		parsed, _ := parseSkillWithKnownTools(d.FileName, d.Content, known)
		line := fmt.Sprintf("- %s: %q", parsed.Name, parsed.Description)
		total += len(line) + 1
	}
	const budgetChars = 2400 // ~600 tokens for the entire default catalogue
	if total > budgetChars {
		t.Errorf("default catalogue = %d chars (~%d tokens), want <= %d chars", total, total/4, budgetChars)
	}
	t.Logf("default catalogue: %d skills, %d chars (~%d tokens)", len(defaults), total, total/4)
}

func seedAndLoad(t *testing.T, dir string) (SeedResult, *Registry) {
	t.Helper()
	res, err := SeedDefaults(dir)
	if err != nil {
		t.Fatalf("SeedDefaults(%s): %v", dir, err)
	}
	reg := NewRegistry()
	if _, err := reg.LoadDir(dir); err != nil {
		t.Fatalf("LoadDir(%s): %v", dir, err)
	}
	return res, reg
}

func TestSeedDefaultsFreshDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "skills")
	res, reg := seedAndLoad(t, dir)
	defaults, err := BuiltinDefaults()
	if err != nil {
		t.Fatalf("BuiltinDefaults: %v", err)
	}
	if res.Seeded != len(defaults) {
		t.Errorf("Seeded = %d, want %d", res.Seeded, len(defaults))
	}
	if got := len(reg.List()); got != len(defaults) {
		t.Errorf("loaded = %d, want %d", got, len(defaults))
	}
	for _, s := range reg.List() {
		if s.Source != "builtin" {
			t.Errorf("%s: Source = %q, want builtin", s.Name, s.Source)
		}
	}
	info, err := os.Stat(filepath.Join(dir, defaults[0].FileName))
	if err != nil {
		t.Fatalf("stat seeded file: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("seeded file perm = %o, want 600", perm)
	}
	if _, err := os.Stat(filepath.Join(dir, BuiltinManifestName)); err != nil {
		t.Errorf("manifest missing: %v", err)
	}
}

func TestSeedDefaultsIdempotent(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "skills")
	seedAndLoad(t, dir)
	manifestBefore, err := os.ReadFile(filepath.Join(dir, BuiltinManifestName))
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}
	res, reg := seedAndLoad(t, dir)
	if res.Seeded != 0 || res.Updated != 0 {
		t.Errorf("second seed = %+v, want no seeded/updated", res)
	}
	defaults, _ := BuiltinDefaults()
	if got := len(reg.List()); got != len(defaults) {
		t.Errorf("loaded after reseed = %d, want %d", got, len(defaults))
	}
	manifestAfter, err := os.ReadFile(filepath.Join(dir, BuiltinManifestName))
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}
	if string(manifestBefore) != string(manifestAfter) {
		t.Error("manifest changed on idempotent reseed")
	}
}

func TestSeedDefaultsPreservesUserEdit(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "skills")
	seedAndLoad(t, dir)
	defaults, _ := BuiltinDefaults()
	target := filepath.Join(dir, defaults[0].FileName)
	edited := defaults[0].Content + "\nMy own extra rule.\n"
	if err := os.WriteFile(target, []byte(edited), 0o600); err != nil {
		t.Fatalf("edit: %v", err)
	}
	res, reg := seedAndLoad(t, dir)
	if res.Seeded != 0 || res.Updated != 0 {
		t.Errorf("reseed after edit = %+v, want no seeded/updated", res)
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("read edited: %v", err)
	}
	if string(got) != edited {
		t.Error("user edit was overwritten by reseeding")
	}
	if s, ok := reg.Get(defaults[0].Name); !ok || s.Source != "user" {
		t.Errorf("edited skill Source = %q (found=%v), want user", s.Source, ok)
	}
}

func TestSeedDefaultsDeletedStaysDeleted(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "skills")
	seedAndLoad(t, dir)
	defaults, _ := BuiltinDefaults()
	target := filepath.Join(dir, defaults[0].FileName)
	if err := os.Remove(target); err != nil {
		t.Fatalf("remove: %v", err)
	}
	for i := 0; i < 2; i++ {
		res, reg := seedAndLoad(t, dir)
		if res.Seeded != 0 {
			t.Errorf("reseed %d after delete: Seeded = %d, want 0", i, res.Seeded)
		}
		if _, err := os.Stat(target); !os.IsNotExist(err) {
			t.Errorf("reseed %d: deleted default came back (stat err = %v)", i, err)
		}
		if _, ok := reg.Get(defaults[0].Name); ok {
			t.Errorf("reseed %d: deleted skill %q loaded again", i, defaults[0].Name)
		}
	}
}

func TestSeedDefaultsUserFileWins(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "skills")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	defaults, _ := BuiltinDefaults()
	mine := "# " + defaults[0].Name + "\n\nMy own version.\n"
	target := filepath.Join(dir, defaults[0].FileName)
	if err := os.WriteFile(target, []byte(mine), 0o600); err != nil {
		t.Fatalf("write user skill: %v", err)
	}
	res, reg := seedAndLoad(t, dir)
	if res.Seeded != len(defaults)-1 {
		t.Errorf("Seeded = %d, want %d (user file wins)", res.Seeded, len(defaults)-1)
	}
	got, _ := os.ReadFile(target)
	if string(got) != mine {
		t.Error("pre-existing user skill file was overwritten")
	}
	if s, ok := reg.Get(defaults[0].Name); !ok || s.Source != "user" || s.Description != "My own version." {
		t.Errorf("user skill = %+v (found=%v), want user source + own description", s, ok)
	}
	// Deleting the user's own file must not resurrect the default
	// unasked: the name stays tombstoned.
	if err := os.Remove(target); err != nil {
		t.Fatalf("remove user skill: %v", err)
	}
	seedAndLoad(t, dir)
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Error("default seeded after user deleted their own same-name skill")
	}
}

func TestSeedDefaultsUserNameInOtherFileWins(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "skills")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	defaults, _ := BuiltinDefaults()
	mine := "# " + defaults[0].Name + "\n\nMine, different file.\n"
	if err := os.WriteFile(filepath.Join(dir, "mine.md"), []byte(mine), 0o600); err != nil {
		t.Fatalf("write user skill: %v", err)
	}
	res, reg := seedAndLoad(t, dir)
	if res.Seeded != len(defaults)-1 {
		t.Errorf("Seeded = %d, want %d (same-name user skill wins)", res.Seeded, len(defaults)-1)
	}
	if _, err := os.Stat(filepath.Join(dir, defaults[0].FileName)); !os.IsNotExist(err) {
		t.Error("default file seeded despite same-name user skill")
	}
	if s, ok := reg.Get(defaults[0].Name); !ok || s.Description != "Mine, different file." {
		t.Errorf("loaded %q = %+v (found=%v), want the user's", defaults[0].Name, s, ok)
	}
	if got := len(reg.List()); got != len(defaults) {
		t.Errorf("loaded = %d, want %d (defaults-1 + user)", got, len(defaults))
	}
}

func TestSeedDefaultsUpgradesOnlyUntouched(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "skills")
	v1 := []BuiltinSkill{{Name: "demo", FileName: "demo.md", Version: 1,
		Content: "# demo\n\nFirst version.\n\n<!-- orion-builtin: version=1 -->\n"}}
	v2 := []BuiltinSkill{{Name: "demo", FileName: "demo.md", Version: 2,
		Content: "# demo\n\nSecond version.\n\n<!-- orion-builtin: version=2 -->\n"}}
	if _, err := seedDefaultsFrom(dir, v1); err != nil {
		t.Fatalf("seed v1: %v", err)
	}
	res, err := seedDefaultsFrom(dir, v2)
	if err != nil {
		t.Fatalf("seed v2: %v", err)
	}
	if res.Updated != 1 {
		t.Errorf("v2 reseed Updated = %d, want 1 (untouched copy upgrades)", res.Updated)
	}
	got, _ := os.ReadFile(filepath.Join(dir, "demo.md"))
	if string(got) != v2[0].Content {
		t.Error("untouched seeded copy was not upgraded")
	}
	// Now edit it: a further version must not overwrite the edit.
	edited := v2[0].Content + "\nMine.\n"
	if err := os.WriteFile(filepath.Join(dir, "demo.md"), []byte(edited), 0o600); err != nil {
		t.Fatalf("edit: %v", err)
	}
	v3 := []BuiltinSkill{{Name: "demo", FileName: "demo.md", Version: 3,
		Content: "# demo\n\nThird version.\n\n<!-- orion-builtin: version=3 -->\n"}}
	res, err = seedDefaultsFrom(dir, v3)
	if err != nil {
		t.Fatalf("seed v3: %v", err)
	}
	if res.Updated != 0 {
		t.Errorf("v3 reseed Updated = %d, want 0 (edited copy preserved)", res.Updated)
	}
	got, _ = os.ReadFile(filepath.Join(dir, "demo.md"))
	if string(got) != edited {
		t.Error("edited copy overwritten by upgrade")
	}
}

func TestSeedDefaultsCorruptManifestFailsClosed(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "skills")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, BuiltinManifestName), []byte("{not json"), 0o600); err != nil {
		t.Fatalf("write corrupt manifest: %v", err)
	}
	if _, err := SeedDefaults(dir); err == nil {
		t.Fatal("SeedDefaults with corrupt manifest: want error, got nil")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("readdir: %v", err)
	}
	if len(entries) != 1 {
		t.Errorf("corrupt manifest: %d files in dir, want only the manifest (nothing seeded)", len(entries))
	}
}

// TestSeedDefaultsBadManifestVersionFailsClosed: a manifest that
// unmarshals but carries no usable version — JSON null, version 0
// or negative — must fail closed like a corrupt or newer-version
// manifest (M-D2 fix round 1). Accepting it as a first run would
// lose the tombstones and re-seed defaults the user deleted.
func TestSeedDefaultsBadManifestVersionFailsClosed(t *testing.T) {
	for _, content := range []string{
		"null",
		`{"version":0,"skills":{}}`,
		`{"version":-1,"skills":{}}`,
		`{"skills":{}}`,
	} {
		dir := filepath.Join(t.TempDir(), "skills")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.WriteFile(filepath.Join(dir, BuiltinManifestName), []byte(content), 0o600); err != nil {
			t.Fatalf("write manifest %s: %v", content, err)
		}
		if _, err := SeedDefaults(dir); err == nil {
			t.Errorf("manifest %s: SeedDefaults want error, got nil", content)
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("readdir: %v", err)
		}
		if len(entries) != 1 {
			t.Errorf("manifest %s: %d files in dir, want only the manifest (nothing seeded)", content, len(entries))
		}
	}
}

func TestSeedDefaultsSymlinkNotFollowed(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "skills")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	defaults, _ := BuiltinDefaults()
	outside := filepath.Join(t.TempDir(), "outside.md")
	if err := os.WriteFile(outside, []byte("# outside\n\nOutside.\n"), 0o600); err != nil {
		t.Fatalf("write outside: %v", err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, defaults[0].FileName)); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	res, err := SeedDefaults(dir)
	if err != nil {
		t.Fatalf("SeedDefaults: %v", err)
	}
	if res.Seeded != len(defaults)-1 {
		t.Errorf("Seeded = %d, want %d (symlink left alone)", res.Seeded, len(defaults)-1)
	}
	got, _ := os.ReadFile(outside)
	if string(got) != "# outside\n\nOutside.\n" {
		t.Error("symlink target was written through")
	}
}
