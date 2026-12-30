//go:build !windows

// orion review — background-review / self-improvement proposals
// (P2-10, internal/review).
//
// `run` reviews one CLI session transcript with the configured
// provider and stores structured PENDING proposals; it never
// applies anything. `list`, `apply` and `reject` are the owner's
// gate and are provider-free (config + stores only, like
// `orion sessions`), so deciding on a proposal never needs an API
// key and never calls a model. The loop is opt-in:
// background_review.enabled in config, default OFF — a disabled
// `run` makes no model call and says how to enable it.
//
// Trigger point: command-triggered for now. The daemon's session
// rotation (App.NewSession / NewSessionForChat, i.e. /new) is the
// documented future post-session trigger; wiring an async,
// budget-metered call into rotation is its own milestone (see the
// internal/review package doc).
package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/irfan/orion/internal/app"
	"github.com/irfan/orion/internal/config"
	"github.com/irfan/orion/internal/memory"
	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/review"
	"github.com/irfan/orion/internal/session"
	"github.com/irfan/orion/internal/skills"
)

func reviewUsage() {
	fmt.Fprintf(os.Stderr, `Usage:
  orion review run [session-id|prefix]
                            review a CLI session (default: the live one)
                            and store pending proposals; applies nothing.
                            Opt-in: set "background_review": {"enabled": true}
                            in ~/.orion/config.json first.
  orion review list [--all] list pending proposals (--all: every status)
  orion review apply [--force] <id>
                            approve a pending proposal (creates the
                            memory/feedback/skill it describes). Never
                            overwrites an existing memory/skill;
                            --force explicitly replaces an existing
                            memory (skills stay no-overwrite).
  orion review reject <id>  reject a pending proposal (creates nothing)
  orion review propose-skills
                            deterministic, no model call: propose
                            pruning stale skills (listed often,
                            never/rarely invoked) from lifecycle
                            stats. Stores pending proposals only;
                            applying archives the skill file.
  orion review propose-improve <skill> --body-file <file>
                            [--description <text>] [--tools a,b]
                            [--evidence <text>]
                            store a pending improve proposal for an
                            existing skill with a replacement body
                            YOU drafted in <file> (never invented
                            here). Description/tools default to the
                            skill's current ones; evidence defaults
                            to its lifecycle stats. Applying
                            archives the previous version.
`)
}

func cmdReview(ctx context.Context, args []string) error {
	if len(args) == 0 {
		args = []string{"list"}
	}
	switch args[0] {
	case "--help", "-h":
		reviewUsage()
		return nil
	case "run":
		if len(args) > 2 {
			reviewUsage()
			return fmt.Errorf("review run: takes at most one session id")
		}
		id := ""
		if len(args) == 2 {
			id = args[1]
		}
		return cmdReviewRun(ctx, id)
	case "list":
		all := false
		for _, a := range args[1:] {
			if a == "--all" {
				all = true
			} else {
				reviewUsage()
				return fmt.Errorf("review list: unknown argument %q (try --all)", a)
			}
		}
		return cmdReviewList(all)
	case "propose-skills":
		if len(args) > 1 {
			reviewUsage()
			return fmt.Errorf("review propose-skills: takes no arguments")
		}
		return cmdReviewProposeSkills()
	case "propose-improve":
		return cmdReviewProposeImprove(args[1:])
	case "apply", "reject":
		force := false
		var positional []string
		for _, a := range args[1:] {
			if a == "--force" && args[0] == "apply" {
				force = true
			} else {
				positional = append(positional, a)
			}
		}
		if len(positional) != 1 {
			reviewUsage()
			return fmt.Errorf("review %s: usage: orion review %s <proposal-id>", args[0], args[0])
		}
		return cmdReviewDecide(args[0], positional[0], force)
	default:
		reviewUsage()
		return fmt.Errorf("review: unknown subcommand %q (try: run, list, apply, reject, propose-skills, propose-improve)", args[0])
	}
}

// cmdReviewProposeSkills is the M-I4 deterministic proposer:
// stale skills (from lifecycle stats) become pending prune
// proposals. No model call, no skill file touched — the owner
// still decides each proposal with apply/reject.
func cmdReviewProposeSkills() error {
	engine, cfg, err := reviewEngine()
	if err != nil {
		return err
	}
	reg := skills.NewRegistry()
	if _, err := reg.LoadDir(engine.SkillsDir); err != nil {
		fmt.Fprintf(os.Stderr, "review propose-skills: some skills failed to load: %v\n", err)
	}
	stats, err := skills.OpenStatsStore(filepath.Join(cfg.DataDir, "skill-stats.json"))
	if err != nil {
		return err
	}
	created, deduped, skipped, err := review.ProposeStaleSkills(engine.Store, reg.List(), stats.Snapshot(), time.Now(), skills.DefaultStaleOptions())
	for _, sk := range skipped {
		fmt.Printf("skipped stale skill %q: %s\n", sk.Name, sk.Reason)
	}
	if err != nil {
		if len(created) > 0 {
			fmt.Printf("%d stale-skill prune proposal(s) were stored before the error.\n", len(created))
			for _, p := range created {
				printProposal(engine, p)
			}
		}
		return err
	}
	if len(created) == 0 {
		fmt.Printf("no new stale-skill prune proposals (%d already proposed/decided; see: orion skills stats)\n", deduped)
		return nil
	}
	fmt.Printf("%d stale-skill prune proposal(s) stored (%d already proposed/decided). Nothing was pruned.\n", len(created), deduped)
	for _, p := range created {
		printProposal(engine, p)
	}
	fmt.Println("Approve with: orion review apply <id>   Reject with: orion review reject <id>")
	return nil
}

// cmdReviewProposeImprove is the production caller for
// review.ProposeSkillImprove (M-I4): the owner supplies the
// drafted replacement body from a file — the deterministic
// layer never invents one. Description and tools default to
// the skill's current ones, evidence to its lifecycle stats
// (including the improve-candidate reason when flagged).
// Stores a pending proposal only; the skill file is untouched
// until the owner applies.
func cmdReviewProposeImprove(args []string) error {
	var target, bodyFile, description, evidence string
	var tools []string
	toolsSet := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		next := func() (string, error) {
			if i+1 >= len(args) {
				return "", fmt.Errorf("review propose-improve: %s needs a value", a)
			}
			i++
			return args[i], nil
		}
		var err error
		switch a {
		case "--body-file":
			bodyFile, err = next()
		case "--description":
			description, err = next()
		case "--evidence":
			evidence, err = next()
		case "--tools":
			var v string
			v, err = next()
			toolsSet = true
			tools = nil
			for _, tool := range strings.Split(v, ",") {
				if tool = strings.TrimSpace(tool); tool != "" {
					tools = append(tools, tool)
				}
			}
		default:
			if strings.HasPrefix(a, "-") || target != "" {
				reviewUsage()
				return fmt.Errorf("review propose-improve: unexpected argument %q", a)
			}
			target = a
		}
		if err != nil {
			return err
		}
	}
	if target == "" || bodyFile == "" {
		reviewUsage()
		return fmt.Errorf("review propose-improve: usage: orion review propose-improve <skill> --body-file <file> (the drafted replacement body comes from your file; it is never invented here)")
	}
	// Bounded read: the improve body cap is 8000 runes, so a
	// much larger file is a mistake, not a draft.
	bodyBytes, err := readBoundedFile(bodyFile, 64*1024)
	if err != nil {
		return fmt.Errorf("review propose-improve: read body file: %w", err)
	}
	engine, cfg, err := reviewEngine()
	if err != nil {
		return err
	}
	reg := skills.NewRegistry()
	if _, err := reg.LoadDir(engine.SkillsDir); err != nil {
		fmt.Fprintf(os.Stderr, "review propose-improve: some skills failed to load: %v\n", err)
	}
	skill, ok := reg.Get(target)
	if !ok {
		return fmt.Errorf("review propose-improve: skill %q not found in %s (orion skills lists them)", target, engine.SkillsDir)
	}
	if description == "" {
		description = skill.Description
	}
	if !toolsSet {
		tools = skill.Tools
	}
	if evidence == "" {
		evidence = improveEvidence(cfg.DataDir, reg.List(), target)
	}
	p, deduped, err := review.ProposeSkillImprove(engine.Store, target, description, string(bodyBytes), tools, evidence, nil)
	if err != nil {
		return err
	}
	if deduped {
		fmt.Printf("an identical improve proposal for %q already exists (%s, %s); nothing new stored.\n", target, p.ID, p.Status)
		printProposal(engine, p)
		return nil
	}
	fmt.Printf("improve proposal for %q stored as pending. Nothing was applied; the skill file is unchanged.\n", target)
	printProposal(engine, p)
	fmt.Println("Approve with: orion review apply <id>   Reject with: orion review reject <id>")
	return nil
}

// improveEvidence builds the default evidence text from the
// skill's lifecycle counters, naming the improve-candidate
// reason when the stats flag one.
func improveEvidence(dataDir string, list []skills.Skill, target string) string {
	stats, err := skills.OpenStatsStore(filepath.Join(dataDir, "skill-stats.json"))
	if err != nil {
		return "Owner-drafted improve proposal via `orion review propose-improve` (lifecycle stats unavailable: " + err.Error() + ")."
	}
	snap := stats.Snapshot()
	st := snap[target]
	evidence := fmt.Sprintf("Owner-drafted improve proposal via `orion review propose-improve`. Counters: listed %d, invoked %d, ended %d, tool calls %d, tool errors %d, blocked %d. Tool errors while active are a friction proxy; Orion has no task-success signal.",
		st.Listed, st.Invoked, st.Ended, st.ToolCalls, st.ToolErrors, st.Blocked)
	for _, c := range skills.ImproveCandidates(list, snap) {
		if c.Skill.Name == target {
			evidence += " Improve candidate: " + c.Reason + "."
		}
	}
	return evidence
}

// readBoundedFile reads at most limit bytes, erroring past it.
func readBoundedFile(path string, limit int64) ([]byte, error) {
	// statecap30 r279: O_NONBLOCK + fd regular-only — plain
	// os.Open blocked forever on a FIFO plant before the byte
	// cap applied. Symlink-to-regular (operator-named) preserved.
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil {
		return nil, err
	} else if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file; refusing to read", path)
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%s is over %d bytes; an improve body is at most 8000 runes", path, limit)
	}
	return data, nil
}

// reviewEngine builds the provider-free engine slice (config,
// proposal store, typed store, skills dir). The provider is added
// by cmdReviewRun only when the loop is enabled and a session
// actually passes the gates' config check.
func reviewEngine() (*review.Engine, *config.Config, error) {
	cfg, err := config.Load("")
	if err != nil {
		return nil, nil, fmt.Errorf("review: %w", err)
	}
	store, err := review.NewStore(cfg.DataDir)
	if err != nil {
		return nil, nil, fmt.Errorf("review: %w", err)
	}
	typed, err := memory.NewTypedStore(cfg.DataDir)
	if err != nil {
		return nil, nil, fmt.Errorf("review: %w", err)
	}
	s := cfg.BackgroundReviewSettings()
	return &review.Engine{
		Settings: review.Settings{
			Enabled:     s.Enabled,
			TokenBudget: s.TokenBudget,
			MinTurns:    s.MinTurns,
		},
		Store:     store,
		Typed:     typed,
		SkillsDir: filepath.Join(cfg.DataDir, "skills"),
	}, cfg, nil
}

func cmdReviewRun(ctx context.Context, idOrPrefix string) error {
	engine, cfg, err := reviewEngine()
	if err != nil {
		return err
	}
	if !engine.Settings.Enabled {
		// Still record the run (outcome=disabled, 0 tokens) so the
		// review log is a complete audit trail, then explain.
		if _, err := engine.Run(ctx, review.Session{}); err != nil {
			return err
		}
		fmt.Println("background review is disabled (opt-in). Enable it with:")
		fmt.Println(`  "background_review": {"enabled": true, "token_budget": 4000, "min_turns": 3}`)
		fmt.Println("in ~/.orion/config.json, then re-run: orion review run")
		return nil
	}
	// Resolve the session: explicit id/prefix, else the live CLI session.
	id := idOrPrefix
	if id == "" {
		current, err := session.ReadCurrent(cfg.DataDir)
		if err != nil {
			return fmt.Errorf("review run: %w", err)
		}
		if current == "" {
			return fmt.Errorf("review run: no live CLI session recorded; pass a session id (orion sessions lists them)")
		}
		id = current
	} else {
		full, err := session.ResolvePrefix(cfg.DataDir, id)
		if err != nil {
			return fmt.Errorf("review run: %w", err)
		}
		id = full
	}
	tr, err := session.Open(cfg.DataDir, id)
	if err != nil {
		return fmt.Errorf("review run: open session %s: %w", id, err)
	}
	defer tr.Close()
	records, err := tr.Records()
	if err != nil {
		return fmt.Errorf("review run: read session %s: %w", id, err)
	}
	sess := review.Session{ID: id}
	for _, r := range records {
		if r.Kind == session.KindMessage && r.Message != nil {
			sess.Turns = append(sess.Turns, review.Turn{
				Ref: r.Seq, Role: r.Message.Role, Content: r.Message.Content,
			})
		}
	}
	// Provider from config only, exactly as app.Build resolves it.
	active, err := cfg.ActiveProvider()
	if err != nil {
		return fmt.Errorf("review run: %w", err)
	}
	// As configured, free_pool included (M-H4): a review run on
	// the pool provider routes over free models like a turn does.
	provider, err := model.NewProvider(app.ModelProviderConfig(active))
	if err != nil {
		return fmt.Errorf("review run: provider %q: %w", active.Name, err)
	}
	engine.Provider = provider
	// M-H5: when side_calls routes the review task, the review
	// call runs on the cheap tier first, escalating once to
	// the main provider above on a rejected reply. A tier
	// that cannot build fails the run loudly — silently
	// reviewing at main-model prices is the surprise the
	// opt-in exists to prevent.
	if side, settings, err := app.BuildSideCallProvider(cfg); err != nil {
		return fmt.Errorf("review run: side_calls: %w", err)
	} else if side != nil {
		for _, task := range settings.Tasks {
			if task == "review" {
				engine.SideProvider = side
				engine.SideEscalate = settings.Escalate
			}
		}
	}
	runCtx, cancel := context.WithTimeout(ctx, 120*time.Second)
	defer cancel()
	res, err := engine.Run(runCtx, sess)
	if err != nil {
		return err
	}
	switch res.Outcome {
	case review.OutcomeProposals:
		fmt.Printf("reviewed session %s: %d new proposal(s), %d duplicate(s), %d dropped, %d tokens used (budget %d)\n",
			id, len(res.Proposals), res.Deduped, res.Dropped, res.TokensUsed, engine.Settings.TokenBudget)
		for _, p := range res.Proposals {
			printProposal(engine, p)
		}
		fmt.Println("Nothing was applied. Approve with: orion review apply <id>   Reject with: orion review reject <id>")
	case review.OutcomeNone:
		fmt.Printf("reviewed session %s: no proposals (%d duplicate(s), %d dropped, %d tokens used)\n",
			id, res.Deduped, res.Dropped, res.TokensUsed)
	case review.OutcomeSkippedMinTurns:
		fmt.Printf("session %s skipped: fewer than %d user turns (no model call made)\n", id, engine.Settings.MinTurns)
	case review.OutcomeSkippedNoSignal:
		fmt.Printf("session %s skipped: no durable signal found by the pre-filter (no model call made)\n", id)
	case review.OutcomeSkippedBudget:
		fmt.Printf("session %s skipped: cannot fit a review prompt in the %d-token budget (no model call made)\n", id, engine.Settings.TokenBudget)
	default:
		fmt.Printf("reviewed session %s: outcome %s (%d tokens used)\n", id, res.Outcome, res.TokensUsed)
	}
	return nil
}

func cmdReviewList(all bool) error {
	engine, _, err := reviewEngine()
	if err != nil {
		return err
	}
	status := review.StatusPending
	if all {
		status = ""
	}
	proposals, err := engine.Store.List(status)
	if err != nil {
		return err
	}
	if len(proposals) == 0 {
		if all {
			fmt.Println("(no review proposals yet — run: orion review run)")
		} else {
			fmt.Println("(no pending review proposals)")
		}
		return nil
	}
	for _, p := range proposals {
		printProposal(engine, p)
	}
	return nil
}

func cmdReviewDecide(action, id string, force bool) error {
	engine, _, err := reviewEngine()
	if err != nil {
		return err
	}
	var p review.Proposal
	if action == "apply" && force {
		p, err = engine.ApplyForce(id)
	} else if action == "apply" {
		p, err = engine.Apply(id)
	} else {
		p, err = engine.Reject(id)
	}
	if err != nil {
		return err
	}
	if action == "apply" {
		fmt.Printf("applied %s (%s) -> %s\n", safeRenderField(p.ID), safeRenderField(p.Title), safeRenderField(p.AppliedTarget))
	} else {
		fmt.Printf("rejected %s (%s); nothing was created\n", safeRenderField(p.ID), safeRenderField(p.Title))
	}
	return nil
}

// printProposal renders one proposal for the owner: identity,
// kind, operation, target, source, confidence, provenance, and
// the full substance — for update/delete, the current content
// being replaced/removed beside the proposed content — so the
// owner approves exactly what is printed here, nothing hidden.
// Warnings state what apply will actually do: an add colliding
// with an existing memory refuses without --force; an
// update/delete applies to its target (and refuses if the target
// changed since the proposal was stored).
func printProposal(engine *review.Engine, p review.Proposal) {
	fmt.Print(renderProposal(engine, p))
}

// safeRenderField renders one proposal field for the terminal:
// a hand-edited secret-shaped field is redacted by category,
// never printed verbatim into the terminal/transcript, even
// though apply would refuse the proposal (fix round 3).
func safeRenderField(s string) string {
	if category, refused := memory.NeverStoreCategory(s); refused {
		return "[redacted: field matches the never-store list (" + category + "); withheld]"
	}
	return s
}

func renderProposal(engine *review.Engine, p review.Proposal) string {
	var b strings.Builder
	refs := make([]string, len(p.TurnRefs))
	for i, r := range p.TurnRefs {
		refs[i] = fmt.Sprintf("%d", r)
	}
	fmt.Fprintf(&b, "%s [%s] %s — %s (confidence %.2f, session %s, turns %s)\n",
		safeRenderField(p.ID), safeRenderField(string(p.Status)), safeRenderField(string(p.Kind)),
		safeRenderField(p.Title), p.Confidence, safeRenderField(p.SessionID), strings.Join(refs, ","))
	// Operation + target + source: the owner must know whether
	// they are signing a creation, a rewrite, or a deletion.
	targetLabel := memory.SafeSlugLabel(p.Title, p.TargetSlug)
	switch {
	case p.Kind == review.KindMemory && p.Op == review.ProposalOpUpdate:
		fmt.Fprintf(&b, "  op: UPDATE memory %q — applying rewrites it (previous version kept as history)\n", targetLabel)
	case p.Kind == review.KindMemory && p.Op == review.ProposalOpDelete:
		fmt.Fprintf(&b, "  op: DELETE memory %q — applying removes it permanently\n", targetLabel)
	case p.Kind == review.KindMemory:
		fmt.Fprintf(&b, "  op: ADD new memory %q\n", memory.SafeSlugLabel(p.Title, memory.Slugify(p.Title)))
	}
	if p.Kind == review.KindMemory && p.MemoryType != "" {
		// The type that results (add/update) or goes away
		// (delete, incl. a feedback drop) is part of the signature.
		fmt.Fprintf(&b, "  type: %s\n", safeRenderField(p.MemoryType))
	}
	if p.KeepSlug != "" {
		fmt.Fprintf(&b, "  consolidation survivor kept: %q\n", memory.SafeSlugLabel("", p.KeepSlug))
	}
	if p.Kind == review.KindMemory &&
		(p.Op == review.ProposalOpUpdate || p.Op == review.ProposalOpDelete) {
		if strings.TrimSpace(p.Preview) == "" {
			b.WriteString("  WARNING: no current-content preview stored (legacy or hand-edited proposal) — the current content being replaced/removed is not shown; reject and re-propose to sign with full information\n")
		}
		if p.TargetHash == "" {
			b.WriteString("  WARNING: no target version hash stored (legacy or hand-edited proposal) — apply cannot check the memory is still the version proposed\n")
		}
	}
	switch p.Source {
	case review.ProposalSourceMemoryPipeline:
		src := "  source: memory-pipeline (deterministic extraction/resolution, no model call)"
		if p.CandidateSource != "" {
			src += ", candidate source: " + safeRenderField(p.CandidateSource)
		}
		b.WriteString(src + "\n")
	case review.ProposalSourceSkillLifecycle:
		// M-I4: deterministic stats evidence, no model, no
		// turns. Applying archives the previous file version.
		fmt.Fprintf(&b, "  source: skill lifecycle (deterministic, no model call), action %s on skill %q\n",
			safeRenderField(p.LifecycleAction), safeRenderField(p.TargetSkill))
		if p.Evidence != "" && p.Evidence != p.Body {
			fmt.Fprintf(&b, "  evidence: %s\n", safeRenderField(p.Evidence))
		}
	case review.ProposalSourceMistakeLedger:
		// M-D4: no model proposed this and there are no turns to
		// cite — the provenance is the distinct sessions/chats
		// the deterministic finding recurred in.
		occurrences := make([]string, len(p.Occurrences))
		for i, occ := range p.Occurrences {
			occurrences[i] = safeRenderField(occ)
		}
		fmt.Fprintf(&b, "  source: mistake ledger (deterministic, no model call), fingerprint %s, seen in %d distinct session(s): %s\n",
			safeRenderField(p.Fingerprint), p.OccurrenceCount, strings.Join(occurrences, ", "))
	}
	if p.Description != "" {
		fmt.Fprintf(&b, "  %s\n", safeRenderField(p.Description))
	}
	// Preview binding (fix round 3): for a pending update/delete,
	// verify the stored preview against the target as it is now.
	// A mismatch is marked unverified, the stored text is not
	// shown as current content, and the recomputed preview is
	// shown instead — apply refuses such a proposal.
	displayPreview := safeRenderField(p.Preview)
	if p.Status == review.StatusPending && engine != nil && engine.Typed != nil &&
		p.Kind == review.KindMemory &&
		(p.Op == review.ProposalOpUpdate || p.Op == review.ProposalOpDelete) &&
		strings.TrimSpace(p.Preview) != "" {
		if target, found, err := engine.Typed.LoadBySlug(p.TargetSlug); err == nil && found {
			var keepPtr *memory.TypedMemory
			if p.KeepSlug != "" {
				if keep, kfound, kerr := engine.Typed.LoadBySlug(p.KeepSlug); kerr == nil && kfound {
					keepPtr = &keep
				}
			}
			if !review.PreviewMatchesTarget(p, target, keepPtr) {
				b.WriteString("  WARNING: stored preview does not match the current target content (unverified or hand-edited) — apply will refuse; reject and re-propose. Recomputed current content is shown below instead of the stored preview.\n")
				displayPreview = memory.RedactedPreview(target)
				if keepPtr != nil {
					displayPreview = "Dropped memory:\n" + displayPreview +
						"\n\nSurvivor kept:\n" + memory.RedactedPreview(*keepPtr)
				}
			}
			if p.MemoryType != "" && p.MemoryType != string(target.Type) {
				fmt.Fprintf(&b, "  WARNING: type label %q does not match the target memory type %q — apply will refuse\n",
					safeRenderField(p.MemoryType), target.Type)
			}
		} else {
			b.WriteString("  WARNING: stored preview is unverified — the target memory cannot be loaded to check it against current content\n")
		}
	}
	if displayPreview != "" {
		label := "current content"
		if p.Op == review.ProposalOpUpdate {
			label = "current content (being replaced)"
		} else if p.Op == review.ProposalOpDelete {
			label = "current content (being deleted)"
		}
		fmt.Fprintf(&b, "  %s:\n", label)
		for _, line := range strings.Split(strings.TrimSpace(displayPreview), "\n") {
			fmt.Fprintf(&b, "    %s\n", line)
		}
	}
	if p.Kind == review.KindFeedback {
		fmt.Fprintf(&b, "  rule: %s\n  why: %s\n  how: %s\n",
			safeRenderField(p.Rule), safeRenderField(p.Why), safeRenderField(p.How))
	} else if p.Body != "" {
		if p.Op == review.ProposalOpUpdate {
			b.WriteString("  proposed new content:\n")
		}
		for _, line := range strings.Split(strings.TrimSpace(safeRenderField(p.Body)), "\n") {
			fmt.Fprintf(&b, "  %s\n", line)
		}
	}
	if len(p.Tools) > 0 {
		tools := make([]string, len(p.Tools))
		for i, tool := range p.Tools {
			tools[i] = safeRenderField(tool)
		}
		fmt.Fprintf(&b, "  tools: %s\n", strings.Join(tools, ", "))
	}
	if p.AppliedTarget != "" {
		fmt.Fprintf(&b, "  applied -> %s\n", safeRenderField(p.AppliedTarget))
	}
	if p.Status == review.StatusPending && engine != nil && engine.Typed != nil {
		switch {
		case p.Kind == review.KindMemory && (p.Op == review.ProposalOpUpdate || p.Op == review.ProposalOpDelete):
			existing, found, err := engine.Typed.LoadBySlug(p.TargetSlug)
			switch {
			case err != nil:
				fmt.Fprintf(&b, "  WARNING: target memory %q exists but cannot be read (%v) — apply will refuse\n", targetLabel, err)
			case !found:
				fmt.Fprintf(&b, "  WARNING: target memory %q no longer exists — apply will refuse; reject this proposal\n", targetLabel)
			case !memory.SlugMatchesMemoryName(p.TargetSlug, existing.Name):
				fmt.Fprintf(&b, "  WARNING: file %q has a name/file mismatch in its frontmatter — apply will refuse\n", targetLabel)
			case p.TargetHash != "" && review.TargetHash(existing) != p.TargetHash:
				fmt.Fprintf(&b, "  WARNING: memory %q changed since this proposal was stored — apply will refuse; reject and re-propose\n", targetLabel)
			}
			if p.KeepSlug != "" {
				keepLabel := memory.SafeSlugLabel("", p.KeepSlug)
				keep, found, err := engine.Typed.LoadBySlug(p.KeepSlug)
				switch {
				case err != nil || !found:
					fmt.Fprintf(&b, "  WARNING: consolidation survivor %q no longer exists — apply will refuse\n", keepLabel)
				case !memory.SlugMatchesMemoryName(p.KeepSlug, keep.Name):
					fmt.Fprintf(&b, "  WARNING: consolidation survivor %q has a name/file mismatch — apply will refuse\n", keepLabel)
				case p.KeepHash != "" && review.TargetHash(keep) != p.KeepHash:
					fmt.Fprintf(&b, "  WARNING: consolidation survivor %q changed since this proposal was stored — apply will refuse; reject and re-propose\n", keepLabel)
				}
			}
		case p.Kind == review.KindMemory || p.Kind == review.KindFeedback:
			if existing, found, err := engine.Typed.Load(p.Title); err == nil && found {
				prov := string(existing.Provenance)
				if prov == "" {
					prov = "user (legacy)"
				}
				fmt.Fprintf(&b, "  WARNING: memory %q already exists (type %s, provenance %s) — apply will refuse; use apply --force only if replacing it is intended\n",
					memory.SafeSlugLabel(p.Title, memory.Slugify(p.Title)), existing.Type, prov)
			} else if err != nil {
				fmt.Fprintf(&b, "  WARNING: memory %q exists but cannot be read (%v) — apply will refuse without --force\n",
					memory.SafeSlugLabel(p.Title, memory.Slugify(p.Title)), err)
			}
		case p.Kind == review.KindSkill:
			target := filepath.Join(engine.SkillsDir, memory.Slugify(p.Title)+".md")
			if _, err := os.Stat(target); err == nil {
				fmt.Fprintf(&b, "  WARNING: skill file %s already exists — apply will refuse to overwrite it\n",
					filepath.Join(engine.SkillsDir, memory.SafeSlugLabel(p.Title, memory.Slugify(p.Title))+".md"))
			}
		}
	}
	return b.String()
}
