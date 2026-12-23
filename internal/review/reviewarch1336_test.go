package review

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// reviewarch1336: applySkillLifecycle checked only the final
// archived-skills component. If review/ itself is swapped for a
// symlink after NewStore, MkdirAll follows the parent link,
// Lstat(archiveDir) sees a plain dir inside the target, and the
// prune Rename moves the skill outside the review dir while
// AppliedTarget still reports the review path. The lifecycle leg
// must re-check the parent review dir itself (engine.Apply's
// store legs already check s.dir; this is lifecycle-leg defence
// in depth, exercised here by calling applySkillLifecycle
// directly).
func TestReviewArch1336PruneRefusesSwappedReviewDirSymlink(t *testing.T) {
	dataDir, skillsDir, engine := lifecycleFixture(t)
	outside := t.TempDir()
	reviewDir := filepath.Join(dataDir, "review")
	// Swap: move the real review/ away, plant a symlink to outside.
	if err := os.Rename(reviewDir, filepath.Join(dataDir, "review-real")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, reviewDir); err != nil {
		t.Fatal(err)
	}
	_, err := engine.applySkillLifecycle(Proposal{
		Kind:            KindSkillLifecycle,
		LifecycleAction: LifecyclePrune,
		TargetSkill:     "old-skill",
	})
	if err == nil {
		t.Fatal("prune through swapped review/ symlink must refuse")
	}
	if !strings.Contains(err.Error(), "symlink") && !strings.Contains(err.Error(), "not a directory") {
		t.Fatalf("error should name the symlink/dir refusal: %v", err)
	}
	if _, err := os.Stat(filepath.Join(skillsDir, "old-skill.md")); err != nil {
		t.Fatalf("skill file must survive refused prune: %v", err)
	}
	entries, err := os.ReadDir(outside)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("outside dir must stay empty (no archived-skills created): %v", entries)
	}
}

// Pin: with no archived-skills dir yet, a normal prune still
// creates it under review/ and archives the skill there.
func TestReviewArch1336PruneCreatesAbsentArchiveDir(t *testing.T) {
	dataDir, skillsDir, engine := lifecycleFixture(t)
	archiveDir := filepath.Join(dataDir, "review", "archived-skills")
	if _, err := os.Lstat(archiveDir); !os.IsNotExist(err) {
		t.Fatalf("fixture must start without archive dir: %v", err)
	}
	archive, err := engine.applySkillLifecycle(Proposal{
		Kind:            KindSkillLifecycle,
		LifecycleAction: LifecyclePrune,
		TargetSkill:     "old-skill",
	})
	if err != nil {
		t.Fatalf("normal prune: %v", err)
	}
	if filepath.Dir(archive) != archiveDir {
		t.Fatalf("archive = %q, want under %q", archive, archiveDir)
	}
	if _, err := os.Stat(filepath.Join(skillsDir, "old-skill.md")); !os.IsNotExist(err) {
		t.Fatalf("pruned skill still in skills dir: %v", err)
	}
	data, err := os.ReadFile(archive)
	if err != nil || !strings.Contains(string(data), "Old body.") {
		t.Fatalf("archived skill = %q, %v", data, err)
	}
}
