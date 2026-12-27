package memory

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// F07/F08 regression suite: typed-memory identity is the stored
// name, never the slug alone. Slugify used to drop Bengali vowel
// signs (combining marks), so কাল and কুল collided on one file:
// saving one overwrote the other, loading one returned the other,
// and deleting the absent one deleted the present one. Long names
// also produced slugs over the 255-byte filename limit.

func f07Memory(name, body string) TypedMemory {
	return TypedMemory{Name: name, Description: "desc " + name, Type: TypeUser, Body: body}
}

func plantLegacyFile(t *testing.T, dir, fileName string, m TypedMemory) {
	t.Helper()
	data, err := MarshalTypedMemory(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "memories", fileName), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestF07BengaliVowelSignNamesDistinct(t *testing.T) {
	if Slugify("কাল") == Slugify("কুল") {
		t.Fatalf("Slugify collides: কাল and কুল both %q", Slugify("কাল"))
	}
	dir := t.TempDir()
	s := mustTypedStore(t, dir)
	if err := s.Save(f07Memory("কাল", "kal body")); err != nil {
		t.Fatal(err)
	}
	if err := s.Save(f07Memory("কুল", "kul body")); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"কাল": "kal body", "কুল": "kul body"} {
		got, found, err := s.Load(name)
		if err != nil || !found || got.Name != name || got.Body != want {
			t.Fatalf("Load(%q) = %+v found=%v err=%v, want body %q", name, got, found, err, want)
		}
	}
	list, err := s.List()
	if err != nil || len(list) != 2 {
		t.Fatalf("List = %d err=%v, want 2 distinct memories", len(list), err)
	}
	if err := s.Delete("কুল"); err != nil {
		t.Fatal(err)
	}
	if _, found, _ := s.Load("কাল"); !found {
		t.Fatal("deleting কুল removed কাল")
	}
	if _, found, _ := s.Load("কুল"); found {
		t.Fatal("কুল still loadable after delete")
	}
}

func TestF07LegacySlugFileNameVerified(t *testing.T) {
	// Pre-fix file: কাল lived at the mark-stripped slug ক-ল.md.
	dir := t.TempDir()
	s := mustTypedStore(t, dir)
	plantLegacyFile(t, dir, "ক-ল.md", f07Memory("কাল", "legacy kal body"))

	if got, found, err := s.Load("কুল"); err != nil || found {
		t.Fatalf("Load(কুল) = %+v found=%v err=%v, want not found (only কাল exists)", got, found, err)
	}
	if err := s.Delete("কুল"); err != nil {
		t.Fatal(err)
	}
	got, found, err := s.Load("কাল")
	if err != nil || !found || got.Body != "legacy kal body" {
		t.Fatalf("Load(কাল) after Delete(কুল) = %+v found=%v err=%v", got, found, err)
	}
	// Saving the colliding name must not overwrite the legacy file.
	if err := s.Save(f07Memory("কুল", "kul body")); err != nil {
		t.Fatal(err)
	}
	if got, found, _ := s.Load("কাল"); !found || got.Body != "legacy kal body" {
		t.Fatalf("কাল after Save(কুল) = %+v found=%v", got, found)
	}
	if err := s.Delete("কাল"); err != nil {
		t.Fatal(err)
	}
	if _, found, _ := s.Load("কাল"); found {
		t.Fatal("legacy কাল still loadable after delete")
	}
	if _, found, _ := s.Load("কুল"); !found {
		t.Fatal("deleting legacy কাল removed কুল")
	}
}

func TestF07SaveOverLegacyFileMigratesWithoutDuplicate(t *testing.T) {
	dir := t.TempDir()
	s := mustTypedStore(t, dir)
	plantLegacyFile(t, dir, "ক-ল.md", f07Memory("কাল", "old body"))
	if err := s.Save(f07Memory("কাল", "new body")); err != nil {
		t.Fatal(err)
	}
	list, err := s.List()
	if err != nil || len(list) != 1 || list[0].Body != "new body" {
		t.Fatalf("List after legacy save = %+v err=%v, want one updated কাল", list, err)
	}
}

func TestF07SlugCollisionRefusesOverwriteAndWrongDelete(t *testing.T) {
	dir := t.TempDir()
	s := mustTypedStore(t, dir)
	if err := s.Save(f07Memory("Deploy Day", "original body")); err != nil {
		t.Fatal(err)
	}
	// Same slug, different name: refuse, never overwrite.
	if err := s.Save(f07Memory("deploy-day", "usurper body")); err == nil {
		t.Fatal("Save of slug-colliding different name succeeded; want refusal")
	}
	got, found, err := s.Load("Deploy Day")
	if err != nil || !found || got.Body != "original body" {
		t.Fatalf("Load(Deploy Day) = %+v found=%v err=%v", got, found, err)
	}
	if _, found, _ := s.Load("deploy-day"); found {
		t.Fatal("Load(deploy-day) returned the Deploy Day memory")
	}
	if err := s.Delete("deploy-day"); err != nil {
		t.Fatal(err)
	}
	if _, found, _ := s.Load("Deploy Day"); !found {
		t.Fatal("Delete(deploy-day) removed Deploy Day")
	}
	// Same name (case variant) is the same memory: update allowed.
	if err := s.Save(f07Memory("deploy day", "updated body")); err != nil {
		t.Fatalf("Save same-name case variant: %v", err)
	}
	if got, found, _ := s.Load("Deploy Day"); !found || got.Body != "updated body" {
		t.Fatalf("Load after same-name update = %+v found=%v", got, found)
	}
}

func TestF08LongNamesByteBounded(t *testing.T) {
	dir := t.TempDir()
	s := mustTypedStore(t, dir)
	hundred := strings.Repeat("ক", 100)
	prefix := strings.Repeat("ক", 100)
	names := []string{
		hundred,
		prefix + "ক",
		prefix + "খ", // same first 100 chars as the previous name
		strings.Repeat("ক্ষ", 40),
	}
	for i, name := range names {
		if slug := Slugify(name); len(slug) > 100 {
			t.Fatalf("Slugify(long name %d) = %d bytes, want byte-bounded <=100", i, len(slug))
		}
		if err := s.Save(f07Memory(name, "body "+name[:3])); err != nil {
			t.Fatalf("Save long name %d (%d runes): %v", i, len([]rune(name)), err)
		}
	}
	if Slugify(names[1]) == Slugify(names[2]) {
		t.Fatal("same-prefix long names slug-collide")
	}
	// Reopen and verify the full Unicode name survived in metadata.
	s2 := mustTypedStore(t, dir)
	for _, name := range names {
		got, found, err := s2.Load(name)
		if err != nil || !found || got.Name != name {
			t.Fatalf("reopen Load(long name) name=%q found=%v err=%v", got.Name, found, err)
		}
	}
	entries, err := os.ReadDir(filepath.Join(dir, "memories"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != len(names) {
		t.Fatalf("%d files for %d long names", len(entries), len(names))
	}
	for _, e := range entries {
		if len(e.Name()) > 255 {
			t.Fatalf("file name %d bytes exceeds 255", len(e.Name()))
		}
		data, err := os.ReadFile(filepath.Join(dir, "memories", e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		m, err := ParseTypedMemory(data)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(data), m.Name) || len([]rune(m.Name)) < 40 {
			t.Fatalf("full name not in metadata of %s", e.Name())
		}
	}
	for _, name := range names {
		if err := s2.Delete(name); err != nil {
			t.Fatalf("Delete long name: %v", err)
		}
		if _, found, _ := s2.Load(name); found {
			t.Fatal("long name still loadable after delete")
		}
	}
}

func TestF07MigrationIdempotentBengaliNames(t *testing.T) {
	dir := t.TempDir()
	fs := mustStore(t, dir)
	if err := fs.AddFact("কাল", "Never deploy on Fridays"); err != nil {
		t.Fatal(err)
	}
	if err := fs.AddFact("কুল", "Always water the plants"); err != nil {
		t.Fatal(err)
	}
	s := mustTypedStore(t, dir)
	// A legacy mark-stripped file for কাল already exists.
	plantLegacyFile(t, dir, "ক-ল.md", TypedMemory{
		Name: "কাল", Description: "Never deploy on Fridays", Type: TypeProject,
		Body: "Never deploy on Fridays\n\n_Migrated from JSON facts._", Provenance: ProvenanceMigrated,
	})
	rep, err := s.MigrateFacts(fs)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Created != 1 || rep.AlreadyPresent != 1 {
		t.Fatalf("first migration %+v, want Created=1 (কুল) AlreadyPresent=1 (legacy কাল)", rep)
	}
	rep, err = s.MigrateFacts(fs)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Created != 0 || rep.AlreadyPresent != 2 {
		t.Fatalf("second migration %+v, want Created=0 AlreadyPresent=2 (idempotent)", rep)
	}
	list, err := s.List()
	if err != nil || len(list) != 2 {
		t.Fatalf("List = %d err=%v, want exactly কাল+কুল, no duplicates", len(list), err)
	}
	for _, name := range []string{"কাল", "কুল"} {
		if _, found, _ := s.Load(name); !found {
			t.Fatalf("%q not loadable after migration", name)
		}
	}
}

func TestF07PipelineLookupNameVerified(t *testing.T) {
	existing := []TypedMemory{
		{Name: "কাল", Description: "kal desc", Type: TypeUser, Body: "kal body"},
		{Name: "Deploy Day", Description: "deploy desc", Type: TypeUser, Body: "deploy body"},
	}
	// A title that merely slug-collides must not target the other memory.
	res := ResolveCandidate(Candidate{Title: "কুল", Statement: "Coffee only, strong and black", Type: TypeUser}, existing)
	if res.Op == OpUpdate && res.TargetName == "কাল" {
		t.Fatalf("candidate কুল targeted কাল: %+v", res)
	}
	res = ResolveCandidate(Candidate{Title: "deploy-day", Statement: "Coffee only, strong and black", Type: TypeUser}, existing)
	if res.Op == OpUpdate && res.TargetName == "Deploy Day" {
		t.Fatalf("candidate deploy-day targeted Deploy Day: %+v", res)
	}
	// Exact title still targets its own memory.
	res = ResolveCandidate(Candidate{Title: "কাল", Statement: "Coffee only, strong and black", Type: TypeUser}, existing)
	if res.Op != OpUpdate || res.TargetName != "কাল" {
		t.Fatalf("candidate কাল = %+v, want update of কাল", res)
	}
	// Forget lookup: only কাল exists, querying কুল matches nothing.
	if targets := FindForgetTargets(existing[:1], "কুল"); len(targets) != 0 {
		t.Fatalf("FindForgetTargets(কুল) = %+v, want none", targets)
	}
}

func TestF07BackfillCollisionNamesLoadableByExactName(t *testing.T) {
	dir := t.TempDir()
	fs := mustStore(t, dir)
	if err := fs.AddFact("Deploy Day", "Friday deploys are fine after tests"); err != nil {
		t.Fatal(err)
	}
	if err := fs.AddFact("deploy-day", "Actually never deploy on Friday"); err != nil {
		t.Fatal(err)
	}
	s := mustTypedStore(t, dir)
	rep, err := s.Backfill(BackfillOptions{Facts: fs})
	if err != nil || rep.Created != 2 {
		t.Fatalf("backfill %+v err=%v, want Created=2", rep, err)
	}
	for name, want := range map[string]string{
		"Deploy Day": "Friday deploys are fine after tests",
		"deploy-day": "Actually never deploy on Friday",
	} {
		got, found, err := s.Load(name)
		if err != nil || !found || got.Name != name || !strings.Contains(got.Body, want) {
			t.Fatalf("Load(%q) = %+v found=%v err=%v", name, got, found, err)
		}
	}
	rep, err = s.Backfill(BackfillOptions{Facts: fs})
	if err != nil || rep.Created != 0 || rep.Duplicate != 2 {
		t.Fatalf("second backfill %+v err=%v, want Created=0 Duplicate=2", rep, err)
	}
	if err := s.Delete("deploy-day"); err != nil {
		t.Fatal(err)
	}
	if _, found, _ := s.Load("Deploy Day"); !found {
		t.Fatal("deleting deploy-day removed Deploy Day")
	}
	if _, found, _ := s.Load("deploy-day"); found {
		t.Fatal("deploy-day still loadable after delete")
	}
}

func TestF07LoadBySlugUniqueOrAmbiguous(t *testing.T) {
	dir := t.TempDir()
	s := mustTypedStore(t, dir)
	// Legacy file only: old proposal slug ক-ল resolves uniquely.
	plantLegacyFile(t, dir, "ক-ল.md", f07Memory("কাল", "legacy kal body"))
	got, found, err := s.LoadBySlug("ক-ল")
	if err != nil || !found || got.Name != "কাল" {
		t.Fatalf("LoadBySlug(ক-ল) = %+v found=%v err=%v, want legacy কাল", got, found, err)
	}
	// Once কুল also exists, the legacy slug matches both names:
	// ambiguous, refuse rather than guess.
	if err := s.Save(f07Memory("কুল", "kul body")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.LoadBySlug("ক-ল"); err == nil {
		t.Fatal("LoadBySlug(ক-ল) with কাল+কুল present succeeded; want ambiguity error")
	}
	// Current slugs stay distinct and resolvable.
	for slug, name := range map[string]string{"কাল": "কাল", "কুল": "কুল"} {
		got, found, err := s.LoadBySlug(slug)
		if err != nil || !found || got.Name != name {
			t.Fatalf("LoadBySlug(%q) = %+v found=%v err=%v", slug, got, found, err)
		}
	}
	if _, found, err := s.LoadBySlug("no-such-slug"); err != nil || found {
		t.Fatalf("LoadBySlug(absent) found=%v err=%v, want not found", found, err)
	}
}
