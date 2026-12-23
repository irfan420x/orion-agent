package review

// Skill lifecycle proposals (M-I4): prune/improve an existing
// skill through the same owner gate as every other proposal.
// The deterministic proposer reads usage stats
// (internal/skills stats.go) and stores PENDING proposals only —
// it never edits, moves, or deletes a skill file. Applying is
// the owner's explicit `orion review apply`, and apply archives
// the previous file version under <dataDir>/review/
// archived-skills/ first, so even an approved prune/improve is
// reversible by hand.
//
// Improve candidates (high tool-error rate while active,
// repeated ## Tools refusals) are flagged in the stats report;
// an improve PROPOSAL needs a replacement body, which the
// deterministic layer must not invent — ProposeSkillImprove
// takes the draft from its caller (owner or model workflow)
// and puts it through the gate like everything else.

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/irfan/orion/internal/skills"
)

// validateLifecycleProposal shape-checks a KindSkillLifecycle
// proposal at store time and again at apply time (defence in
// depth against a hand-edited proposal file). The target is a
// skill NAME, never a path: apply resolves it through the
// skills registry, and a path-like target is refused here
// before it can reach the filesystem.
func validateLifecycleProposal(p Proposal, knownTools map[string]bool) error {
	if p.Source != ProposalSourceSkillLifecycle {
		return fmt.Errorf("skill-lifecycle proposals require source %q", ProposalSourceSkillLifecycle)
	}
	target := strings.TrimSpace(p.TargetSkill)
	if target == "" || target != p.TargetSkill || len([]rune(target)) > 120 ||
		strings.ContainsAny(target, "/\\\r\n\x00") || target == "." || target == ".." {
		return fmt.Errorf("target_skill %q is not a plain skill name", p.TargetSkill)
	}
	if len([]rune(p.Evidence)) > 4000 {
		return fmt.Errorf("evidence over 4000 runes")
	}
	switch p.LifecycleAction {
	case LifecyclePrune:
		if strings.TrimSpace(p.Body) == "" || len([]rune(p.Body)) > 4000 {
			return fmt.Errorf("prune proposal needs its evidence body (empty or over 4000 runes)")
		}
		if len(p.Tools) > 0 {
			return fmt.Errorf("prune proposal must not declare tools")
		}
	case LifecycleImprove:
		if p.Title != target {
			return fmt.Errorf("improve proposal title %q must equal target_skill %q (the rendered heading)", p.Title, target)
		}
		if strings.TrimSpace(p.Description) == "" {
			return fmt.Errorf("improve proposal needs a description")
		}
		if strings.TrimSpace(p.Body) == "" || len([]rune(p.Body)) > 8000 {
			return fmt.Errorf("improve body empty or over 8000 runes")
		}
		if len(p.Tools) > 20 {
			return fmt.Errorf("improve tools list over 20 entries")
		}
		for _, tool := range p.Tools {
			if tool == "" || strings.ContainsAny(tool, " \t\r\n") {
				return fmt.Errorf("improve tool name %q is not a single token", tool)
			}
			if knownTools != nil && !knownTools[tool] {
				return fmt.Errorf("improve proposal names unknown tool %q", tool)
			}
		}
		if embedded := skills.ExtractTools(p.Description + "\n\n" + p.Body); len(embedded) > 0 {
			return fmt.Errorf("improve description/body embeds a ## Tools section (%s); declare tools in the tools field instead", strings.Join(embedded, ", "))
		}
	default:
		return fmt.Errorf("lifecycle_action %q is not prune|improve", p.LifecycleAction)
	}
	return nil
}

// SkippedSkill is a stale skill the proposer could not propose
// (e.g. a slash in its heading name, which is not a plain skill
// name a lifecycle proposal may target). Skips are reported,
// never silent, and never abort the rest of the run.
type SkippedSkill struct {
	Name   string
	Reason string
}

// ProposeStaleSkills stores one pending prune proposal per
// stale skill (skills.StaleSkills). It writes proposals only —
// no skill file is touched — and dedups against every stored
// proposal, so a rejected prune is not re-proposed while the
// stats merely grow. Returns the newly created proposals, how
// many stale skills deduped into existing ones, and the skills
// skipped with reasons. A store failure aborts, but everything
// created/skipped so far is still returned for reporting.
func ProposeStaleSkills(store *Store, list []skills.Skill, snap map[string]skills.SkillStats, now time.Time, opts skills.StaleOptions) (created []Proposal, deduped int, skipped []SkippedSkill, err error) {
	if store == nil {
		return nil, 0, nil, fmt.Errorf("review: ProposeStaleSkills needs a proposal store")
	}
	for _, stale := range skills.StaleSkills(list, snap, now, opts) {
		st := stale.Stats
		evidence := fmt.Sprintf("Skill %q [%s]: %s. Counters: listed %d, invoked %d, ended %d, tool calls %d, tool errors %d, blocked %d. First seen %s, first listed %s, last listed %s, last invoked %s. Orion has no task-success signal; this proposal rests on hit rate and idleness only. Applying archives the file under review/archived-skills/ (reversible); rejecting keeps the skill and it will not be re-proposed.",
			stale.Skill.Name, stale.Skill.Source, stale.Reason,
			st.Listed, st.Invoked, st.Ended, st.ToolCalls, st.ToolErrors, st.Blocked,
			formatStatsTime(st.FirstSeen), formatStatsTime(st.FirstListed), formatStatsTime(st.LastListed), formatStatsTime(st.LastInvoked))
		p := Proposal{
			Kind:            KindSkillLifecycle,
			Title:           truncateRunes(singleLine("Prune stale skill: "+stale.Skill.Name), 120),
			Description:     "Proposed by the deterministic skill-lifecycle proposer from usage stats (no model call).",
			Body:            evidence,
			TargetSkill:     stale.Skill.Name,
			LifecycleAction: LifecyclePrune,
			Evidence:        evidence,
			Confidence:      0.6,
			Source:          ProposalSourceSkillLifecycle,
		}
		if err := validateProposal(p, map[int]bool{}, nil, nil); err != nil {
			// One unproposable skill (slash-named heading, ...)
			// must not abort the run or hide the rest.
			skipped = append(skipped, SkippedSkill{Name: stale.Skill.Name, Reason: err.Error()})
			continue
		}
		stored, wasDeduped, err := store.Add(p)
		if err != nil {
			return created, deduped, skipped, fmt.Errorf("review: store prune proposal for %q: %w", stale.Skill.Name, err)
		}
		if wasDeduped {
			deduped++
		} else {
			created = append(created, stored)
		}
	}
	return created, deduped, skipped, nil
}

// ProposeSkillImprove stores a pending improve proposal for an
// existing skill: a caller-drafted replacement description/body/
// tools plus the evidence that motivated it. knownTools bounds
// the declared tools (nil = built-in tool set). Nothing is
// applied; the owner decides via `orion review apply|reject`.
func ProposeSkillImprove(store *Store, target, description, body string, tools []string, evidence string, knownTools []string) (Proposal, bool, error) {
	if store == nil {
		return Proposal{}, false, fmt.Errorf("review: ProposeSkillImprove needs a proposal store")
	}
	known := map[string]bool{}
	names := knownTools
	if len(names) == 0 {
		names = skills.KnownBuiltInTools()
	}
	for _, n := range names {
		known[n] = true
	}
	p := Proposal{
		Kind:            KindSkillLifecycle,
		Title:           strings.TrimSpace(target),
		Description:     strings.TrimSpace(description),
		Body:            strings.TrimSpace(body),
		Tools:           append([]string(nil), tools...),
		TargetSkill:     strings.TrimSpace(target),
		LifecycleAction: LifecycleImprove,
		Evidence:        strings.TrimSpace(evidence),
		Confidence:      0.6,
		Source:          ProposalSourceSkillLifecycle,
	}
	if err := validateProposal(p, map[int]bool{}, nil, known); err != nil {
		return Proposal{}, false, fmt.Errorf("review: improve proposal for %q fails validation: %w", target, err)
	}
	stored, deduped, err := store.Add(p)
	if err != nil {
		return Proposal{}, false, fmt.Errorf("review: store improve proposal for %q: %w", target, err)
	}
	return stored, deduped, nil
}

func formatStatsTime(t time.Time) string {
	if t.IsZero() {
		return "never"
	}
	return t.UTC().Format("2006-01-02")
}

// applySkillLifecycle is the owner's approved prune/improve.
// The target is resolved through a fresh registry load of
// SkillsDir (name → path), the path is verified inside
// SkillsDir and a regular file (never a symlink), and the
// previous version is archived before anything changes.
// AppliedTarget is the archive path.
func (e *Engine) applySkillLifecycle(p Proposal) (string, error) {
	if strings.TrimSpace(e.SkillsDir) == "" {
		return "", fmt.Errorf("review: no skills directory wired for apply")
	}
	if e.Store == nil {
		return "", fmt.Errorf("review: no proposal store wired for apply")
	}
	// Refuse a planted symlink at SkillsDir itself before
	// LoadDir reads through it: the Rel check below is lexical
	// and would pass for a target outside the data dir, letting
	// prune move / improve rewrite a file Orion does not own
	// (skilldir1301). Absent dir keeps the not-found refusal.
	if err := refuseSymlinkSkillsDir(e.SkillsDir); err != nil {
		return "", err
	}
	reg := skills.NewRegistry()
	reg.SetKnownTools(e.KnownTools)
	if _, err := reg.LoadDir(e.SkillsDir); err != nil {
		// A partially broken skills dir still loads the rest;
		// only a missing target (below) refuses the apply.
		_ = err
	}
	skill, ok := reg.Get(p.TargetSkill)
	if !ok {
		return "", fmt.Errorf("review: skill %q not found in %s; nothing to %s (already pruned or renamed?)", p.TargetSkill, e.SkillsDir, p.LifecycleAction)
	}
	final := skill.Path
	rel, err := filepath.Rel(e.SkillsDir, final)
	if err != nil || rel == "." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", fmt.Errorf("review: skill %q resolves outside the skills directory (%s); refusing", p.TargetSkill, final)
	}
	info, err := os.Lstat(final)
	if err != nil {
		return "", fmt.Errorf("review: stat skill file %s: %w", final, err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("review: skill file %s is not a regular file; refusing to %s through it", final, p.LifecycleAction)
	}
	// Re-check the parent review dir itself, not only the final
	// archived-skills component (reviewarch1336): if review/ was
	// swapped for a symlink after NewStore, MkdirAll would follow
	// the parent link and Lstat(archiveDir) would see a plain dir
	// inside the target, letting the Rename below move the skill
	// outside the review dir while AppliedTarget still reported
	// the review path. checkReviewDir refuses a symlinked or
	// non-directory final component; a symlinked dataDir ancestor
	// above review/ is still allowed, and a legitimately symlinked
	// review/ now refuses here too (already refused store-wide).
	archiveDir := filepath.Join(e.Store.Dir(), "archived-skills")
	if err := checkReviewDir(e.Store.Dir(), true); err != nil {
		return "", err
	}
	if err := checkReviewDir(archiveDir, false); err != nil {
		return "", err
	}
	if err := os.MkdirAll(archiveDir, 0o700); err != nil {
		return "", fmt.Errorf("review: create archive dir: %w", err)
	}
	if err := checkReviewDir(e.Store.Dir(), true); err != nil {
		return "", err
	}
	if err := checkReviewDir(archiveDir, true); err != nil {
		return "", err
	}
	archive := filepath.Join(archiveDir, filepath.Base(final))
	for i := 2; ; i++ {
		if _, err := os.Lstat(archive); os.IsNotExist(err) {
			break
		} else if err != nil {
			return "", fmt.Errorf("review: stat archive %s: %w", archive, err)
		}
		ext := filepath.Ext(final)
		archive = filepath.Join(archiveDir, fmt.Sprintf("%s-%d%s", strings.TrimSuffix(filepath.Base(final), ext), i, ext))
	}

	if p.LifecycleAction == LifecyclePrune {
		if err := os.Rename(final, archive); err != nil {
			return "", fmt.Errorf("review: archive pruned skill %q: %w", p.TargetSkill, err)
		}
		return archive, nil
	}

	// Improve: render + validate the replacement exactly like
	// applySkill, archive the old file, then hard-link the new
	// one into the freed path. Any failure after archiving
	// restores the old file before returning.
	known := e.knownToolSet()
	for _, tool := range p.Tools {
		if !known[tool] {
			return "", fmt.Errorf("review: improve proposal %s names unknown tool %q; refusing to apply", p.ID, tool)
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\n%s\n\n%s\n", p.Title, p.Description, p.Body)
	if len(p.Tools) > 0 {
		b.WriteString("\n## Tools\n\n")
		for _, tool := range p.Tools {
			fmt.Fprintf(&b, "- %s\n", tool)
		}
	}
	tmp, err := os.CreateTemp(e.SkillsDir, ".review-improve-*.md")
	if err != nil {
		return "", fmt.Errorf("review: create temp skill: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.WriteString(b.String()); err != nil {
		_ = tmp.Close()
		return "", fmt.Errorf("review: write temp skill: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return "", fmt.Errorf("review: close temp skill: %w", err)
	}
	parsed, err := skills.NewRegistry().LoadFile(tmpName)
	if err != nil {
		return "", fmt.Errorf("review: improve proposal %s fails skill validation: %w", p.ID, err)
	}
	if parsed.Name != p.TargetSkill {
		return "", fmt.Errorf("review: improve proposal %s renders as skill %q, not target %q; refusing", p.ID, parsed.Name, p.TargetSkill)
	}
	declared := make(map[string]bool, len(p.Tools))
	for _, tool := range p.Tools {
		declared[tool] = true
	}
	for _, tool := range parsed.Tools {
		if !known[tool] || !declared[tool] {
			return "", fmt.Errorf("review: improve proposal %s would install undeclared tool %q; refusing to apply", p.ID, tool)
		}
		delete(declared, tool)
	}
	if len(declared) > 0 {
		return "", fmt.Errorf("review: improve proposal %s declared tools do not survive rendering; refusing to apply", p.ID)
	}
	if err := os.Rename(final, archive); err != nil {
		return "", fmt.Errorf("review: archive previous skill %q: %w", p.TargetSkill, err)
	}
	if err := os.Link(tmpName, final); err != nil {
		if restoreErr := os.Rename(archive, final); restoreErr != nil {
			return "", fmt.Errorf("review: install improved skill %q failed (%v) and restoring the previous version also failed (%v); previous version is archived at %s", p.TargetSkill, err, restoreErr, archive)
		}
		return "", fmt.Errorf("review: install improved skill %q: %w (previous version restored)", p.TargetSkill, err)
	}
	return archive, nil
}
