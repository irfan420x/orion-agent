package review

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/irfan/orion/internal/memory"
	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/skills"
)

// Engine runs reviews and owner decisions. Provider may be nil
// when only List/Apply/Reject are used (those never call a model).
type Engine struct {
	Settings Settings
	Provider model.Provider
	// SideProvider is the M-H5 cheap tier for the review call
	// (config side_calls, task "review"). Nil — or the same
	// route as Provider — = review runs on Provider with no
	// cheap-tier validator, as unconfigured. SideEscalate
	// retries a rejected cheap reply once on Provider.
	SideProvider model.Provider
	SideEscalate bool
	Store        *Store
	Typed        *memory.TypedStore // apply target for memory/feedback
	SkillsDir    string             // apply target for skills
	// KnownTools bounds a skill proposal's ## Tools list; empty
	// means the built-in tool set (skills.KnownBuiltInTools).
	KnownTools []string
	Now        func() time.Time

	mu sync.Mutex // serialises Run: one review at a time
}

func (e *Engine) now() time.Time {
	if e.Now != nil {
		return e.Now().UTC()
	}
	return time.Now().UTC()
}

// knownToolSet is the tool-name set skill proposals are validated
// against: Engine.KnownTools when set, else the built-in tools.
func (e *Engine) knownToolSet() map[string]bool {
	names := e.KnownTools
	if len(names) == 0 {
		names = skills.KnownBuiltInTools()
	}
	known := make(map[string]bool, len(names))
	for _, n := range names {
		known[n] = true
	}
	return known
}

// signalPatterns are the deterministic pre-filter: phrases that
// mark a turn as carrying something durable — a correction, a
// preference, a decision, a confirmation, a repeatable workflow.
// English patterns use word boundaries (so "nevermind" is not
// "never"); Bengali patterns match as substrings (Bengali has no
// ASCII word-boundary semantics for \b).
var signalPatterns = []struct {
	name string
	re   *regexp.Regexp
}{
	{"remember", regexp.MustCompile(`(?i)\b(remember|don'?t forget|do not forget|keep in mind)\b|মনে র(া|ে)খ`)},
	{"always-never", regexp.MustCompile(`(?i)\b(always|never|from now on|every time|whenever)\b|সবসময়|কখনো(ই)?\s*(না|নয়)`)},
	{"preference", regexp.MustCompile(`(?i)\b(i prefer|my preference|i like|i don'?t like|i hate)\b|পছন্দ`)},
	{"correction", regexp.MustCompile(`(?i)\b(that'?s wrong|not that|don'?t do|do not do|stop doing|instead of)\b|ভুল|বরং`)},
	{"confirmation", regexp.MustCompile(`(?i)\b(yes exactly|exactly right|that'?s right|perfect,? keep)\b`)},
	{"decision", regexp.MustCompile(`(?i)\b(decided|decision|we will use|let'?s use|going with)\b|সিদ্ধান্ত`)},
	{"identity", regexp.MustCompile(`(?i)\b(my name is|i live in|i work as|i am from)\b|আমার নাম`)},
	{"workflow", regexp.MustCompile(`(?i)\b(workflow|checklist|steps to|procedure)\b`)},
}

// DetectSignals returns the names of the durable-content signals
// present in the session's USER turns (only the owner can create
// standing guidance, so assistant text never signals), plus
// "repeated-failure" when two or more non-user turns report an
// error/failure — a workflow worth capturing. It is pure and
// deterministic: the same session always yields the same signals,
// and no signal means no model call.
func DetectSignals(turns []Turn) []string {
	found := map[string]bool{}
	failures := 0
	for _, t := range turns {
		if t.Role == "user" {
			for _, sp := range signalPatterns {
				if sp.re.MatchString(t.Content) {
					found[sp.name] = true
				}
			}
			continue
		}
		lower := strings.ToLower(t.Content)
		if strings.Contains(lower, "error") || strings.Contains(lower, "failed") || strings.Contains(lower, "failure") {
			failures++
		}
	}
	if failures >= 2 {
		found["repeated-failure"] = true
	}
	var out []string
	for _, sp := range signalPatterns {
		if found[sp.name] {
			out = append(out, sp.name)
		}
	}
	if found["repeated-failure"] {
		out = append(out, "repeated-failure")
	}
	return out
}

const (
	maxProposalsPerReview = 5
	maxOutputTokens       = 1200
	minOutputTokens       = 200
	maxTurnsInPrompt      = 40
)

// Run reviews one session. Gates run cheapest-first and every
// outcome — including disabled and skipped — is appended to the
// review log with the tokens used (0 when no call was made). Run
// only ever STORES pending proposals; applying one is the owner's
// separate, explicit act (Apply).
func (e *Engine) Run(ctx context.Context, sess Session) (Result, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	budget := e.Settings.TokenBudget
	if budget <= 0 {
		budget = DefaultTokenBudget
	}
	minTurns := e.Settings.MinTurns
	if minTurns <= 0 {
		minTurns = DefaultMinTurns
	}
	finish := func(res Result, err error) (Result, error) {
		detail := ""
		if err != nil {
			detail = err.Error()
		}
		// The log is the audit trail: a failed append is surfaced,
		// never swallowed, so it cannot silently have holes.
		if logErr := e.Store.AppendLog(LogEntry{
			Time: e.now(), Event: "run", SessionID: sess.ID,
			Outcome: res.Outcome, Proposals: len(res.Proposals),
			Deduped: res.Deduped, Dropped: res.Dropped,
			TokensUsed: res.TokensUsed, Budget: budget, Detail: detail,
		}); logErr != nil {
			err = errors.Join(err, fmt.Errorf("review: append review log: %w", logErr))
		}
		return res, err
	}

	if !e.Settings.Enabled {
		return finish(Result{Outcome: OutcomeDisabled}, nil)
	}
	userTurns := 0
	for _, t := range sess.Turns {
		if t.Role == "user" {
			userTurns++
		}
	}
	if userTurns < minTurns {
		return finish(Result{Outcome: OutcomeSkippedMinTurns}, nil)
	}
	// Cross-process run lock (M-I3 fix 1; moved after the cheap
	// gates in fix 2): e.mu only serialises THIS Engine value,
	// but the daemon builds a fresh Engine per trigger and the
	// CLI is another process — rotation + nightly + CLI could
	// each spend a model call on the same session. Taken only
	// once the run will actually spend: a disabled or too-short
	// run neither reports busy nor blocks a real run.
	// Non-blocking: the loser skips busy (watermark untouched,
	// the winner's run covers the session) instead of queueing
	// spend. Lock ordering: e.mu -> run flock -> decision flock
	// (via Store.Add) -> store.mu; decision holders never take
	// the run lock, so no cycle.
	if e.Store != nil {
		unlock, ok, err := e.Store.TryLockRun()
		if err != nil {
			return finish(Result{Outcome: OutcomeError}, fmt.Errorf("review: run lock: %w", err))
		}
		if !ok {
			return finish(Result{Outcome: OutcomeSkippedBusy}, nil)
		}
		defer unlock()
	}
	signals := DetectSignals(sess.Turns)
	if len(signals) == 0 {
		return finish(Result{Outcome: OutcomeSkippedNoSignal}, nil)
	}
	if e.Provider == nil {
		return finish(Result{Outcome: OutcomeError, Signals: signals},
			fmt.Errorf("review: background_review is enabled but no provider is configured"))
	}

	req, ok := buildRequest(sess, budget)
	if !ok {
		return finish(Result{Outcome: OutcomeSkippedBudget, Signals: signals}, nil)
	}
	// M-H5: cheap tier first when configured, one escalation
	// to the main provider on an unparseable or low-confidence
	// cheap reply. Unconfigured: Provider only, no validator.
	// A SideProvider on the SAME route as Provider is not
	// routing either (model.SameRoute, the core guard): with a
	// validator set, RunSideCall would suppress escalation as
	// an identical repeat and the cheap confidence bar would
	// become final — stricter than unconfigured, where
	// low-confidence proposals are stored for the owner.
	// TokensUsed sums every attempt.
	primary, escalation := e.Provider, model.Provider(nil)
	var validate model.SideCallValidator
	if e.SideProvider != nil && !model.SameRoute(e.SideProvider, e.Provider) {
		primary = e.SideProvider
		validate = reviewValidator(sess, e.knownToolSet())
		if e.SideEscalate {
			escalation = e.Provider
		}
	}
	sideRes, err := model.RunSideCall(ctx, primary, escalation, req, validate)
	tokens := sideRes.Usage.TotalTokens
	if tokens <= 0 {
		tokens = sideRes.Usage.PromptTokens + sideRes.Usage.CompletionTokens
	}
	if err != nil {
		return finish(Result{Outcome: OutcomeError, Signals: signals, TokensUsed: tokens},
			fmt.Errorf("review: provider call: %w", err))
	}
	resp := sideRes.Response
	if tokens <= 0 {
		// Provider reported nothing: estimate, so the log never
		// claims a model call was free. An escalated call sent
		// the prompt twice, so the prompt estimate doubles.
		promptTokens := model.CountTokens(req.Messages[0].Content) +
			model.CountTokens(req.Messages[1].Content)
		tokens = promptTokens*sideRes.Attempts +
			model.CountTokens(resp.Message.Content)
	}

	proposals, dropped, err := parseProposals(resp.Message.Content, sess, e.knownToolSet())
	if err != nil {
		return finish(Result{Outcome: OutcomeError, Signals: signals, TokensUsed: tokens, Dropped: dropped}, err)
	}
	res := Result{Signals: signals, TokensUsed: tokens, Dropped: dropped}
	for _, p := range proposals {
		stored, deduped, err := e.Store.Add(p)
		if err != nil {
			res.Outcome = OutcomeError
			return finish(res, fmt.Errorf("review: store proposal: %w", err))
		}
		if deduped {
			res.Deduped++
			continue
		}
		res.Proposals = append(res.Proposals, stored)
	}
	if len(res.Proposals) > 0 {
		res.Outcome = OutcomeProposals
	} else {
		res.Outcome = OutcomeNone
	}
	return finish(res, nil)
}

// reviewConfidenceFloor is the cheap-tier confidence bar
// (M-H5): a cheap reply whose every surviving proposal sits
// below it is low-confidence and escalates to the main model.
// An empty proposal list is a valid answer ("nothing durable")
// and never escalates — escalating every empty would double
// the cost of the common case.
const reviewConfidenceFloor = 0.5

// reviewValidator gates only the cheap tier: the reply must
// parse as proposals, must not have every proposal dropped by
// validation, and must carry at least one proposal at or
// above the confidence floor.
func reviewValidator(sess Session, knownTools map[string]bool) model.SideCallValidator {
	return func(content string) error {
		valid, dropped, err := parseProposals(content, sess, knownTools)
		if err != nil {
			return err
		}
		if len(valid) == 0 {
			if dropped > 0 {
				return fmt.Errorf("review: every cheap-tier proposal failed validation (%d dropped)", dropped)
			}
			return nil
		}
		for _, p := range valid {
			if p.Confidence >= reviewConfidenceFloor {
				return nil
			}
		}
		return fmt.Errorf("review: cheap-tier proposals all below confidence %.1f", reviewConfidenceFloor)
	}
}

// buildRequest renders the review prompt inside the hard budget:
// estimated prompt tokens + MaxTokens <= budget, guaranteed before
// the call. Turns are capped (newest maxTurnsInPrompt, per-message
// rune cap shrinking as needed, oldest dropped next); if even a
// minimal prompt cannot fit with minOutputTokens of output room,
// ok=false and no call is made.
func buildRequest(sess Session, budget int) (model.ChatRequest, bool) {
	turns := sess.Turns
	if len(turns) > maxTurnsInPrompt {
		turns = turns[len(turns)-maxTurnsInPrompt:]
	}
	for _, capRunes := range []int{1500, 750, 375, 180} {
		for len(turns) > 0 {
			system, user := reviewPrompt(sess.ID, turns, capRunes)
			est := model.CountTokens(system) + model.CountTokens(user)
			room := budget - est
			if room >= minOutputTokens {
				maxOut := room
				if maxOut > maxOutputTokens {
					maxOut = maxOutputTokens
				}
				temp := 0.0
				return model.ChatRequest{
					Messages: []model.Message{
						{Role: "system", Content: system},
						{Role: "user", Content: user},
					},
					MaxTokens:   maxOut,
					Temperature: &temp,
				}, true
			}
			turns = turns[1:] // drop oldest, retry
		}
		turns = sess.Turns
		if len(turns) > maxTurnsInPrompt {
			turns = turns[len(turns)-maxTurnsInPrompt:]
		}
	}
	return model.ChatRequest{}, false
}

func reviewPrompt(sessionID string, turns []Turn, capRunes int) (system, user string) {
	system = `You review a finished conversation session and propose durable updates worth keeping. Reply with ONLY a JSON object, no prose, no code fences:
{"proposals":[{"kind":"memory|feedback|skill","title":"short title","description":"one line","body":"the content","memory_type":"user|project|reference (memory only)","rule":"feedback only","why":"feedback only","how":"feedback only","save_kind":"correction|confirmation (feedback only)","tools":["shell_exec"],"confidence":0.0,"turn_refs":[1]}]}
Rules: at most 5 proposals; only propose what the USER actually stated or confirmed (never assistant claims); turn_refs must cite the [turn N] numbers that support the proposal; confidence is your honest 0-1 estimate; memory proposals are facts/preferences/projects, feedback proposals are guidance on how to work, skill proposals are repeatable workflows. If nothing durable was stated, reply {"proposals":[]}.`
	var b strings.Builder
	fmt.Fprintf(&b, "Session %s transcript (turn numbers are the provenance refs to cite):\n\n", sessionID)
	for _, t := range turns {
		content := strings.TrimSpace(t.Content)
		if r := []rune(content); len(r) > capRunes {
			content = string(r[:capRunes]) + " […truncated]"
		}
		fmt.Fprintf(&b, "[turn %d] %s: %s\n", t.Ref, t.Role, content)
	}
	return system, b.String()
}

// parseProposals decodes and validates the model's reply. Invalid
// proposals are counted as dropped; a reply that is not a JSON
// proposals object at all is an error.
func parseProposals(reply string, sess Session, knownTools map[string]bool) (valid []Proposal, dropped int, err error) {
	text := strings.TrimSpace(reply)
	text = strings.TrimPrefix(text, "```json")
	text = strings.TrimPrefix(text, "```")
	text = strings.TrimSuffix(text, "```")
	text = strings.TrimSpace(text)
	// Tolerate prose around the object by taking the outermost braces.
	if start, end := strings.Index(text, "{"), strings.LastIndex(text, "}"); start >= 0 && end > start {
		text = text[start : end+1]
	}
	var decoded struct {
		Proposals []Proposal `json:"proposals"`
	}
	if err := json.Unmarshal([]byte(text), &decoded); err != nil {
		return nil, 0, fmt.Errorf("review: model reply is not a proposals JSON object: %w", err)
	}
	validRefs := map[int]bool{}
	userRefs := map[int]bool{}
	for _, t := range sess.Turns {
		validRefs[t.Ref] = true
		if t.Role == "user" {
			userRefs[t.Ref] = true
		}
	}
	for i, p := range decoded.Proposals {
		if i >= maxProposalsPerReview {
			dropped++
			continue
		}
		p.Title = strings.TrimSpace(p.Title)
		p.Description = strings.TrimSpace(p.Description)
		p.Body = strings.TrimSpace(p.Body)
		// Identity and bookkeeping are ours, never the model's:
		// clear anything it set before validation/storage.
		p.ID = ""
		p.DedupHash = ""
		p.SessionID = sess.ID
		p.Status = StatusPending
		p.CreatedAt = time.Time{}
		p.DecidedAt = time.Time{}
		p.AppliedTarget = ""
		// Mistake-ledger provenance is the deterministic ledger's
		// alone: a model reply must not forge its trust label or a
		// fake recurrence count (m-d4-review.md P2).
		p.Source = ""
		p.Fingerprint = ""
		p.Occurrences = nil
		p.OccurrenceCount = 0
		// Update/delete operations are the deterministic memory
		// pipeline's alone (M-I1): a model proposal is always an
		// add, so a reply cannot forge a rewrite or removal of an
		// existing memory.
		p.Op = ""
		p.TargetSlug = ""
		p.TargetHash = ""
		p.KeepSlug = ""
		p.KeepHash = ""
		p.Preview = ""
		p.CandidateSource = ""
		// Skill-lifecycle fields are the deterministic
		// proposer's alone (M-I4): a model review must not
		// forge a prune/improve of an existing skill.
		p.TargetSkill = ""
		p.LifecycleAction = ""
		p.Evidence = ""
		if err := validateProposal(p, validRefs, userRefs, knownTools); err != nil {
			dropped++
			continue
		}
		if p.Kind == KindFeedback && p.Body == "" {
			p.Body = p.Rule
		}
		valid = append(valid, p)
	}
	return valid, dropped, nil
}

// Apply is the owner's approval: it creates what the proposal
// describes, through the existing constructors and validation, then
// marks the proposal applied. Only a pending proposal can be
// applied, exactly once; a failed apply leaves it pending so the
// owner can fix the cause or reject it.
//
// Apply never overwrites: a memory/feedback proposal whose slug
// already exists (possibly a user-written memory) is refused, and
// a skill file is installed by hard-link so it cannot clobber.
// ApplyForce is the owner's explicit override for the memory case
// only; skills stay no-overwrite even under force.
func (e *Engine) Apply(idOrPrefix string) (Proposal, error) {
	return e.apply(idOrPrefix, false)
}

// ApplyForce is Apply with explicit permission to overwrite an
// existing memory/feedback memory with the same slug.
func (e *Engine) ApplyForce(idOrPrefix string) (Proposal, error) {
	return e.apply(idOrPrefix, true)
}

func (e *Engine) apply(idOrPrefix string, force bool) (Proposal, error) {
	// Owner gate exactly-once (M-I3 fix 1, P1): the decision lock
	// spans Get -> pending check -> act -> Update -> audit, across
	// processes (daemon card tap vs CLI apply/reject, fresh Engine
	// per tap). A Deny can never be overridden by a racing Apply:
	// the loser re-reads the decided status under the lock and
	// gets the honest not-pending error below.
	unlock, err := e.Store.LockDecision()
	if err != nil {
		return Proposal{}, err
	}
	defer unlock()
	p, err := e.Store.Get(idOrPrefix)
	if err != nil {
		return Proposal{}, err
	}
	if p.Status != StatusPending {
		return Proposal{}, fmt.Errorf("review: proposal %s is %s, not pending; only a pending proposal can be applied", p.ID, p.Status)
	}
	// Defence in depth: re-validate the stored proposal exactly as
	// at store time (user-turn citation aside — the session is not
	// reloaded here), so a hand-edited proposal file cannot smuggle
	// a newline description or an embedded ## Tools section past
	// the checks the model reply went through.
	validRefs := make(map[int]bool, len(p.TurnRefs))
	for _, ref := range p.TurnRefs {
		validRefs[ref] = true
	}
	if err := validateProposal(p, validRefs, nil, e.knownToolSet()); err != nil {
		return Proposal{}, fmt.Errorf("review: proposal %s fails validation, refusing to apply: %w", p.ID, err)
	}
	// The no-overwrite guard protects adds. Update/delete
	// proposals address their target explicitly (that is their
	// substance, shown to the owner), so they check the target
	// exists instead, in the switch below.
	if (p.Kind == KindMemory || p.Kind == KindFeedback) && !force &&
		p.Op != ProposalOpUpdate && p.Op != ProposalOpDelete {
		if e.Typed == nil {
			return Proposal{}, fmt.Errorf("review: no typed-memory store wired for apply")
		}
		existing, found, err := e.Typed.Load(p.Title)
		if err != nil {
			return Proposal{}, fmt.Errorf("review: proposal %s targets memory %q, which exists but cannot be read; refusing to overwrite it (apply with --force to replace it anyway): %w", p.ID, memory.Slugify(p.Title), err)
		}
		if found {
			prov := string(existing.Provenance)
			if prov == "" {
				prov = "user (legacy)"
			}
			return Proposal{}, fmt.Errorf("review: memory %q already exists (type %s, provenance %s); applying proposal %s would overwrite it — reject the proposal, or apply with --force to replace the existing memory", memory.Slugify(p.Title), existing.Type, prov, p.ID)
		}
	}
	var target string
	switch p.Kind {
	case KindMemory:
		if e.Typed == nil {
			return Proposal{}, fmt.Errorf("review: no typed-memory store wired for apply")
		}
		if p.Op == ProposalOpUpdate || p.Op == ProposalOpDelete {
			t, err := e.applyMemoryOp(p)
			if err != nil {
				return Proposal{}, err
			}
			target = t
			break
		}
		desc := p.Description
		if desc == "" {
			desc = p.Title
		}
		note, provenance := proposalProvenanceNote(p)
		m := memory.TypedMemory{
			Name:        p.Title,
			Description: desc,
			Type:        memory.MemoryType(p.MemoryType),
			Body:        p.Body + note,
			Provenance:  provenance,
		}
		if err := e.Typed.Save(m); err != nil {
			return Proposal{}, fmt.Errorf("review: apply memory proposal: %w", err)
		}
		target = "memory-added:" + memory.Slugify(p.Title)
	case KindFeedback:
		if e.Typed == nil {
			return Proposal{}, fmt.Errorf("review: no typed-memory store wired for apply")
		}
		kind, err := memory.ParseSaveKind(firstNonEmpty(p.SaveKind, "correction"))
		if err != nil {
			return Proposal{}, err
		}
		desc := p.Description
		if desc == "" {
			desc = p.Title
		}
		// The owner's explicit apply IS the user confirmation
		// NewFeedbackMemory's provenance rule exists for.
		m, err := memory.NewFeedbackMemory(kind, p.Title, desc, p.Rule, p.Why, p.How)
		if err != nil {
			return Proposal{}, fmt.Errorf("review: apply feedback proposal: %w", err)
		}
		if err := e.Typed.Save(m); err != nil {
			return Proposal{}, fmt.Errorf("review: apply feedback proposal: %w", err)
		}
		target = "memory-added:" + memory.Slugify(p.Title)
	case KindSkill:
		path, err := e.applySkill(p)
		if err != nil {
			return Proposal{}, err
		}
		target = path
	case KindSkillLifecycle:
		path, err := e.applySkillLifecycle(p)
		if err != nil {
			return Proposal{}, err
		}
		target = path
	default:
		return Proposal{}, fmt.Errorf("review: proposal %s has unknown kind %q", p.ID, p.Kind)
	}
	p.Status = StatusApplied
	p.AppliedTarget = target
	p.DecidedAt = e.now()
	if err := e.Store.Update(p); err != nil {
		return Proposal{}, fmt.Errorf("review: proposal %s was applied to %s but recording that failed: %w", p.ID, target, err)
	}
	if err := e.Store.AppendLog(LogEntry{
		Time: e.now(), Event: "apply", SessionID: p.SessionID,
		ProposalID: p.ID, Detail: target,
	}); err != nil {
		return p, fmt.Errorf("review: proposal %s was applied to %s but appending to the review log failed: %w", p.ID, target, err)
	}
	return p, nil
}

// proposalDetail is the audit-log label for a proposal decision:
// kind + operation + target, so add/update/delete/reject lines
// are distinguishable in the log.
func proposalDetail(p Proposal) string {
	op := p.Op
	if op == "" {
		op = ProposalOpAdd
	}
	slug := p.TargetSlug
	if slug == "" {
		slug = memory.Slugify(p.Title)
	}
	// Audit rendering never embeds a secret-shaped name/slug.
	slug = memory.SafeSlugLabel(p.Title, slug)
	return fmt.Sprintf("%s-%s:%s", p.Kind, op, slug)
}

// ownerOriginCandidate reports whether the candidate source claims
// the owner's own words (explicit statement or verbatim heuristic
// extraction). Only then may an applied memory carry user
// provenance; anything else stays model-derived — owner approval
// alone does not launder origin.
func ownerOriginCandidate(p Proposal) bool {
	return p.Source == ProposalSourceMemoryPipeline &&
		(p.CandidateSource == "user-stated" || p.CandidateSource == "heuristic")
}

// proposalProvenanceNote renders the applied body's provenance
// note honestly: pipeline adds are not "background review", and a
// sanitised session id is only cited when present.
func proposalProvenanceNote(p Proposal) (string, memory.MemoryProvenance) {
	if p.Source == ProposalSourceMemoryPipeline {
		note := "\n\n(Proposed by the memory pipeline"
		if p.CandidateSource != "" {
			note += " from a " + p.CandidateSource + " candidate"
		}
		if p.SessionID != "" {
			note += " in session " + p.SessionID
		}
		note += "; approved by the owner.)\n"
		if ownerOriginCandidate(p) {
			return note, memory.ProvenanceUser
		}
		return note, memory.ProvenanceModelDerived
	}
	return "\n\n(Proposed by background review of session " + p.SessionID + "; approved by the owner.)\n",
		memory.ProvenanceModelDerived
}

// applyMemoryOp applies an owner-approved update/delete proposal
// (M-I1) against its target memory. The target must still exist,
// must be the memory the proposal addressed (frontmatter name
// slug == target slug; a name/file mismatch refuses rather than
// deleting/overwriting the wrong file), and must still be the
// version the owner was shown (TargetHash). A consolidation drop
// additionally requires its survivor to exist unchanged. An
// update preserves the target's name and type, keeps the FULL
// previous body as history (never truncated lossily), preserves
// the stale flag, and carries user provenance only for an
// owner-origin candidate updating a user/legacy memory. Feedback
// memories are never rewritten by a memory update; deleting one
// is allowed — forget must be able to remove guidance too.
func (e *Engine) applyMemoryOp(p Proposal) (string, error) {
	existing, found, err := e.Typed.LoadBySlug(p.TargetSlug)
	if err != nil {
		return "", fmt.Errorf("review: proposal %s targets memory %q, which exists but cannot be read; refusing to touch it: %w", p.ID, memory.SafeSlugLabel("", p.TargetSlug), err)
	}
	if !found {
		return "", fmt.Errorf("review: proposal %s targets memory %q, which no longer exists; reject the proposal", p.ID, memory.SafeSlugLabel("", p.TargetSlug))
	}
	if !memory.SlugMatchesMemoryName(p.TargetSlug, existing.Name) {
		return "", fmt.Errorf("review: proposal %s targets %q but that file's frontmatter names a memory with slug %q (name/file mismatch); refusing to touch a mismatched memory file — fix the file or reject the proposal",
			p.ID, memory.SafeSlugLabel("", p.TargetSlug), memory.SafeSlugLabel(existing.Name, memory.Slugify(existing.Name)))
	}
	if p.TargetHash != "" && TargetHash(existing) != p.TargetHash {
		return "", fmt.Errorf("review: memory %q changed since proposal %s was stored; refusing to apply against a version the owner was not shown — reject it and re-propose", memory.SafeSlugLabel(existing.Name, p.TargetSlug), p.ID)
	}
	var keepPtr *memory.TypedMemory
	if p.KeepSlug != "" {
		keep, found, err := e.Typed.LoadBySlug(p.KeepSlug)
		if err != nil || !found || !memory.SlugMatchesMemoryName(p.KeepSlug, keep.Name) ||
			(p.KeepHash != "" && TargetHash(keep) != p.KeepHash) {
			return "", fmt.Errorf("review: consolidation survivor %q for proposal %s no longer exists unchanged; refusing to drop %q", memory.SafeSlugLabel("", p.KeepSlug), p.ID, memory.SafeSlugLabel(existing.Name, p.TargetSlug))
		}
		keepPtr = &keep
	}
	// Preview binding (fix round 3): the stored preview must be
	// the preview recomputed from the target as it is now. A
	// hand-edited fake preview — harmless-looking text over a
	// real deletion — refuses here, however valid its hash is.
	// Legacy proposals with no preview still apply (the CLI
	// warns); pipeline proposals always carry one (validate).
	if strings.TrimSpace(p.Preview) != "" && !PreviewMatchesTarget(p, existing, keepPtr) {
		return "", fmt.Errorf("review: proposal %s preview does not match the current content of memory %q; refusing to apply against a preview the owner was not shown — reject it and re-propose", p.ID, memory.SafeSlugLabel(existing.Name, p.TargetSlug))
	}
	if p.MemoryType != "" && p.MemoryType != string(existing.Type) {
		return "", fmt.Errorf("review: proposal %s labels memory %q as type %q but it is type %q; refusing to apply a mislabelled proposal — reject it and re-propose", p.ID, memory.SafeSlugLabel(existing.Name, p.TargetSlug), p.MemoryType, existing.Type)
	}
	if p.Op == ProposalOpDelete {
		if err := e.Typed.Delete(existing.Name); err != nil {
			return "", fmt.Errorf("review: apply delete proposal: %w", err)
		}
		return "memory-deleted:" + memory.SafeSlugLabel(existing.Name, p.TargetSlug), nil
	}
	if _, refused := memory.NeverStoreCategory(existing.Name); refused {
		// The name itself is secret-shaped and an update preserves
		// the name, so it cannot sanitise this memory. Clear path:
		// forget it, then re-add the clean fact under a clean name.
		return "", fmt.Errorf("review: memory name matches the never-store list; an update preserves the name and cannot sanitise it — forget this memory (delete proposal) and re-add the clean fact under a clean name")
	}
	if existing.Type == memory.TypeFeedback {
		return "", fmt.Errorf("review: proposal %s would rewrite feedback memory %q; guidance changes go through a feedback proposal, not a memory update", p.ID, memory.SafeSlugLabel(existing.Name, p.TargetSlug))
	}
	desc := p.Description
	if desc == "" {
		desc = p.Title
	}
	provenance := memory.ProvenanceModelDerived
	if ownerOriginCandidate(p) &&
		(existing.Provenance == memory.ProvenanceUser || existing.Provenance == "") {
		provenance = memory.ProvenanceUser
	}
	// History retention must not retain a secret: when the
	// previous description/body matches the never-store list, the
	// history section is a category-only redaction note, so
	// updating a secret-bearing memory to clean content actually
	// sanitises it (fix round 2). Clean history is kept in full.
	history := existing.Body
	if _, refused := memory.NeverStoreCategory(existing.Description + "\n" + existing.Body); refused {
		history = "[redacted: previous version matched the never-store list and was not retained in history]"
	}
	m := memory.TypedMemory{
		Name:        existing.Name,
		Description: desc,
		Type:        existing.Type,
		Body: p.Body + "\n\n## History\n\nPrevious version (replaced by owner-approved proposal " + p.ID + "):\n" + history +
			"\n\n(Proposed by the memory pipeline; approved by the owner.)\n",
		Provenance: provenance,
		Source:     "memory-pipeline:" + p.ID,
		Confidence: p.Confidence,
		Stale:      existing.Stale,
	}
	if err := e.Typed.Save(m); err != nil {
		return "", fmt.Errorf("review: apply update proposal: %w", err)
	}
	return "memory-updated:" + memory.SafeSlugLabel(existing.Name, p.TargetSlug), nil
}

// refuseSymlinkSkillsDir refuses a symlinked (or non-directory)
// SkillsDir itself (skilldir1301): MkdirAll/LoadDir/CreateTemp
// would follow a planted link at <dataDir>/skills, writing,
// moving, or rewriting skill files outside the data dir while
// the lexical containment checks still pass. Only the final
// component is Lstat'ed; symlinked ancestors above SkillsDir
// keep working. An absent dir is not an error: applySkill keeps
// its create-it semantics and applySkillLifecycle its loud
// not-found refusal. Consistent with skillseed1298 (seeding
// refuses) and loaddir1299 (loading refuses) for the same dir.
func refuseSymlinkSkillsDir(dir string) error {
	// defclean1314: Clean first — Lstat("link/")/Lstat("link/.")
	// report the target dir, skipping the skilldir1301 refusal.
	dir = filepath.Clean(dir)
	info, err := os.Lstat(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("review: read skills dir %s: %w", dir, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("review: refusing symlink directory %q: the skills directory must be a real directory, not a symlink", dir)
	}
	if !info.IsDir() {
		return fmt.Errorf("review: refusing non-directory %q: the skills directory must be a real directory", dir)
	}
	return nil
}

// applySkill writes the skill file without ever overwriting an
// existing one: the content is validated by the real skill parser
// (delimiter markers, activation directives, name) on a temp file,
// then hard-linked into place — link fails if the target exists,
// so the no-overwrite rule is atomic, not a check-then-write race.
func (e *Engine) applySkill(p Proposal) (string, error) {
	if strings.TrimSpace(e.SkillsDir) == "" {
		return "", fmt.Errorf("review: no skills directory wired for apply")
	}
	known := e.knownToolSet()
	for _, tool := range p.Tools {
		if !known[tool] {
			return "", fmt.Errorf("review: skill proposal %s names unknown tool %q; refusing to apply", p.ID, tool)
		}
	}
	if err := refuseSymlinkSkillsDir(e.SkillsDir); err != nil {
		return "", err
	}
	if err := os.MkdirAll(e.SkillsDir, 0o700); err != nil {
		return "", fmt.Errorf("review: create skills dir: %w", err)
	}
	if err := refuseSymlinkSkillsDir(e.SkillsDir); err != nil {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\n%s\n\n%s\n", p.Title, p.Description, p.Body)
	if len(p.Tools) > 0 {
		b.WriteString("\n## Tools\n\n")
		for _, tool := range p.Tools {
			fmt.Fprintf(&b, "- %s\n", tool)
		}
	}
	final := filepath.Join(e.SkillsDir, memory.Slugify(p.Title)+".md")
	tmp, err := os.CreateTemp(e.SkillsDir, ".review-*.md")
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
		return "", fmt.Errorf("review: skill proposal %s fails skill validation: %w", p.ID, err)
	}
	// The owner approved the declared tools list; the file the
	// parser reads must carry exactly that list. A body/description
	// smuggling its own ## Tools section (or any rendering quirk
	// that changes the effective list) is refused here even if it
	// somehow passed store-time validation, and unknown parsed
	// names are refused outright.
	declared := make(map[string]bool, len(p.Tools))
	for _, tool := range p.Tools {
		declared[tool] = true
	}
	for _, tool := range parsed.Tools {
		if !known[tool] {
			return "", fmt.Errorf("review: skill proposal %s would install unknown tool %q (embedded ## Tools section?); refusing to apply", p.ID, tool)
		}
		if !declared[tool] {
			return "", fmt.Errorf("review: skill proposal %s would install tool %q that was not in its declared tools list (embedded ## Tools section?); refusing to apply", p.ID, tool)
		}
		delete(declared, tool)
	}
	if len(declared) > 0 {
		missing := make([]string, 0, len(declared))
		for tool := range declared {
			missing = append(missing, tool)
		}
		return "", fmt.Errorf("review: skill proposal %s declared tools %s do not survive rendering; refusing to apply", p.ID, strings.Join(missing, ", "))
	}
	if err := os.Link(tmpName, final); err != nil {
		if os.IsExist(err) {
			return "", fmt.Errorf("review: skill file %s already exists; refusing to overwrite it (rename the proposal or remove the old skill first)", final)
		}
		return "", fmt.Errorf("review: install skill file: %w", err)
	}
	return final, nil
}

// Reject is the owner's refusal: the proposal is marked rejected
// and nothing is created anywhere. Only pending proposals can be
// rejected, exactly once.
func (e *Engine) Reject(idOrPrefix string) (Proposal, error) {
	unlock, err := e.Store.LockDecision()
	if err != nil {
		return Proposal{}, err
	}
	defer unlock()
	p, err := e.Store.Get(idOrPrefix)
	if err != nil {
		return Proposal{}, err
	}
	if p.Status != StatusPending {
		return Proposal{}, fmt.Errorf("review: proposal %s is %s, not pending; only a pending proposal can be rejected", p.ID, p.Status)
	}
	p.Status = StatusRejected
	p.DecidedAt = e.now()
	if err := e.Store.Update(p); err != nil {
		return Proposal{}, err
	}
	if err := e.Store.AppendLog(LogEntry{
		Time: e.now(), Event: "reject", SessionID: p.SessionID, ProposalID: p.ID,
		Detail: proposalDetail(p),
	}); err != nil {
		return p, fmt.Errorf("review: proposal %s was rejected but appending to the review log failed: %w", p.ID, err)
	}
	return p, nil
}

func firstNonEmpty(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}
