package review

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// skilldir1301: a planted symlink at <dataDir>/skills must not let
// owner-approved skill apply / lifecycle prune / improve write,
// move, or rewrite files outside the data dir. Same dir-leg class
// as rolesdir1300/loaddir1299/skillseed1298.

func skilldir1301Proposals(t *testing.T, store *Store) (skill, prune, improve Proposal) {
	t.Helper()
	var err error
	skill, _, err = store.Add(Proposal{
		Kind: KindSkill, Title: "Deploy Checklist",
		Description: "Steps before every deploy",
		Body:        "1. Run tests.\n2. Check the journal.",
		Confidence:  0.85, SessionID: "sess-1301", TurnRefs: []int{1},
	})
	if err != nil {
		t.Fatal(err)
	}
	prune, _, err = store.Add(Proposal{
		Kind: KindSkillLifecycle, LifecycleAction: LifecyclePrune,
		TargetSkill: "old-skill", Title: "Prune stale skill: old-skill",
		Description: "Proposed by the deterministic skill-lifecycle proposer from usage stats (no model call).",
		Body:        "evidence: listed 40, invoked 0",
		Evidence:    "evidence: listed 40, invoked 0",
		Confidence:  0.6, Source: ProposalSourceSkillLifecycle,
	})
	if err != nil {
		t.Fatal(err)
	}
	improve, _, err = store.Add(Proposal{
		Kind: KindSkillLifecycle, LifecycleAction: LifecycleImprove,
		TargetSkill: "good-skill", Title: "good-skill",
		Description: "Does a good thing, better.",
		Body:        "New improved body.",
		Tools:       []string{"file_read"},
		Evidence:    "evidence: 15 of 20 tool calls errored while active",
		Confidence:  0.6, Source: ProposalSourceSkillLifecycle,
	})
	if err != nil {
		t.Fatal(err)
	}
	return skill, prune, improve
}

func TestSkilldir1301SymlinkedSkillsDirRefused(t *testing.T) {
	dataDir := t.TempDir()
	outside := t.TempDir()
	for name, body := range map[string]string{
		"old-skill.md":  "# old-skill\n\nDoes an old thing.\n\nOld body.\n",
		"good-skill.md": "# good-skill\n\nDoes a good thing.\n\nGood body.\n",
	} {
		if err := os.WriteFile(filepath.Join(outside, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	skillsDir := filepath.Join(dataDir, "skills")
	if err := os.Symlink(outside, skillsDir); err != nil {
		t.Fatal(err)
	}
	store, err := NewStore(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	engine := &Engine{Store: store, SkillsDir: skillsDir}
	skill, prune, improve := skilldir1301Proposals(t, store)

	if _, err := engine.Apply(skill.ID); err == nil ||
		!strings.Contains(err.Error(), "symlink") {
		t.Fatalf("applySkill through symlinked SkillsDir: err=%v, want loud symlink refusal", err)
	}
	if _, err := os.Stat(filepath.Join(outside, "deploy-checklist.md")); !os.IsNotExist(err) {
		t.Fatalf("skill file written outside data dir through symlink: %v", err)
	}
	if _, err := engine.Apply(prune.ID); err == nil ||
		!strings.Contains(err.Error(), "symlink") {
		t.Fatalf("prune through symlinked SkillsDir: err=%v, want loud symlink refusal", err)
	}
	if data, err := os.ReadFile(filepath.Join(outside, "old-skill.md")); err != nil ||
		!strings.Contains(string(data), "Old body.") {
		t.Fatalf("outside old-skill moved/changed by prune: %q, %v", data, err)
	}
	if _, err := engine.Apply(improve.ID); err == nil ||
		!strings.Contains(err.Error(), "symlink") {
		t.Fatalf("improve through symlinked SkillsDir: err=%v, want loud symlink refusal", err)
	}
	if data, err := os.ReadFile(filepath.Join(outside, "good-skill.md")); err != nil ||
		!strings.Contains(string(data), "Good body.") ||
		strings.Contains(string(data), "New improved body.") {
		t.Fatalf("outside good-skill rewritten by improve: %q, %v", data, err)
	}
	// Refused applies stay pending for the owner to reject.
	for _, p := range []Proposal{skill, prune, improve} {
		got, err := store.Get(p.ID)
		if err != nil || got.Status != StatusPending {
			t.Fatalf("proposal %s status=%q err=%v, want pending", p.ID, got.Status, err)
		}
	}
}

func TestSkilldir1301AbsentAndAncestorSymlinkPreserved(t *testing.T) {
	realData := t.TempDir()
	linkData := filepath.Join(t.TempDir(), "data-link")
	if err := os.Symlink(realData, linkData); err != nil {
		t.Fatal(err)
	}
	store, err := NewStore(linkData)
	if err != nil {
		t.Fatal(err)
	}
	// Absent SkillsDir under a symlinked ancestor: applySkill
	// still creates it and installs the skill (only the final
	// component is refused when it is itself a symlink).
	engine := &Engine{Store: store, SkillsDir: filepath.Join(linkData, "skills")}
	skill, _, _ := skilldir1301Proposals(t, store)
	applied, err := engine.Apply(skill.ID)
	if err != nil {
		t.Fatalf("applySkill absent dir + ancestor symlink: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(realData, "skills", "deploy-checklist.md"))
	if err != nil || !strings.Contains(string(data), "# Deploy Checklist") {
		t.Fatalf("installed skill = %q, %v (applied target %q)", data, err, applied.AppliedTarget)
	}
}

func TestSkilldir1301NonDirAndAbsentLifecycle(t *testing.T) {
	dataDir := t.TempDir()
	skillsPath := filepath.Join(dataDir, "skills")
	if err := os.WriteFile(skillsPath, []byte("not a dir"), 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := NewStore(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	engine := &Engine{Store: store, SkillsDir: skillsPath}
	skill, prune, _ := skilldir1301Proposals(t, store)
	if _, err := engine.Apply(skill.ID); err == nil {
		t.Fatal("applySkill with non-directory SkillsDir must refuse")
	}
	if _, err := engine.Apply(prune.ID); err == nil {
		t.Fatal("prune with non-directory SkillsDir must refuse")
	}
	// Absent SkillsDir: lifecycle keeps its loud not-found refusal.
	engine.SkillsDir = filepath.Join(dataDir, "absent-skills")
	if _, err := engine.Apply(prune.ID); err == nil ||
		!strings.Contains(err.Error(), "not found") {
		t.Fatalf("prune with absent SkillsDir: err=%v, want not-found refusal", err)
	}
}
