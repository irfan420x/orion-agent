package review

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/irfan/orion/internal/memory"
)

// The memory write pipeline (M-I1) on the owner gate.
//
// Candidates (memory.Candidate, from any Extractor) are filtered
// (never-store, then the derivable-content gate), resolved against
// the existing typed memories (ADD/UPDATE/DELETE/NOOP), validated,
// and stored as PENDING proposals the owner can read in full:
// operation, target, source, and the current content an
// update/delete would replace or remove (redacted when it matches
// the never-store list — a secret is never copied into a proposal,
// and a secret-bearing memory stays deletable). Nothing here
// writes, rewrites or deletes a memory: that happens only when
// the owner applies a proposal (Engine.Apply), which re-checks
// that the target is still the version the proposal showed.
// NOOP duplicates and refused candidates never become proposals;
// every run appends one audit line with honest counts (newly
// stored proposals only; deduped counted separately; refusals by
// category only, never content) — including runs that fail
// partway, so the log has no silent holes.

// ProposalSourceMemoryPipeline marks a proposal created by the
// deterministic memory pipeline (extraction → resolution), as
// opposed to a model background review ("") or the mistake ledger.
const ProposalSourceMemoryPipeline = "memory-pipeline"

// Refusal is one candidate the pipeline dropped before proposal.
// Category only — the refused content is never retained.
type Refusal struct {
	Index    int    // candidate index in the batch
	Category string // never-store category, "derivable", "invalid", "feedback-target"
}

// PipelineResult is one pipeline run's outcome.
type PipelineResult struct {
	Proposals   []Proposal          // newly stored pending proposals
	Resolutions []memory.Resolution // every accepted candidate, resolved
	Refused     []Refusal
	Deduped     int // proposals already stored (same substance, any status)
}

// Metadata allowlists (kept from the pre-redesign gate): every
// retained provenance/enum field is validated against its exact
// known forms in validateProposal, so metadata cannot carry a
// split secret value. Content fields go through the never-store
// gate (memory.NeverStoreCategoryFields) instead — a label
// lexeme in any field refuses outright, so no cross-field
// label/value judgement remains.

func isAllDigits(w string) bool {
	if w == "" {
		return false
	}
	for _, r := range w {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// validSessionIDField is the strict session-id shape:
// the timestamp-hex id the session store mints, the
// sess-<n> test/provenance form, or a session:/chat:
// source ref. "user-sunshine" / "memory-sunshine" /
// "session-sunshine" do not match.
func validSessionIDField(id string) bool {
	if id == "" {
		return true
	}
	if len(id) == 1 {
		c := id[0]
		return c >= 'a' && c <= 'z' || c >= '0' && c <= '9'
	}
	if rest, ok := strings.CutPrefix(id, "session:"); ok {
		return validSessionIDField(rest)
	}
	if rest, ok := strings.CutPrefix(id, "chat:"); ok {
		return isAllDigits(strings.TrimPrefix(rest, "-"))
	}
	for _, prefix := range []string{"sess-", "session-"} {
		if rest, ok := strings.CutPrefix(id, prefix); ok {
			return isAllDigits(rest) ||
				(len(rest) == 1 && rest[0] >= 'a' && rest[0] <= 'z')
		}
	}
	// Timestamp-hex: 20060102-150405-<8 hex>.
	parts := strings.Split(id, "-")
	if len(parts) == 3 && len(parts[0]) == 8 &&
		len(parts[1]) == 6 && len(parts[2]) == 8 &&
		isAllDigits(parts[0]) && isAllDigits(parts[1]) {
		for _, c := range parts[2] {
			if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
				return false
			}
		}
		return true
	}
	return false
}

// proposalIDPattern: rev-<24 lowercase hex>, the shape
// Store.Add mints. "rev-sunshine" does not match.
func proposalIDPattern(id string) bool {
	rest, ok := strings.CutPrefix(id, "rev-")
	if !ok || len(rest) != 24 {
		return false
	}
	for _, c := range rest {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// validCandidateSourceField is the candidate-source
// allowlist: the extractor origins the pipeline
// actually produces. A provider-shaped arbitrary
// string could carry a split value, so it is dropped
// at propose time and refused in a stored proposal.
func validCandidateSourceField(s string) bool {
	switch s {
	case "", "heuristic", "user-stated", "model",
		"manual", "imported", "background-review":
		return true
	}
	return false
}

// sanitizeSessionID keeps a strict-shape session id and
// drops anything else to "": dropped provenance is
// honest, a retained secret is not.
func sanitizeSessionID(id string) string {
	// A single character is below the strict
	// session-pattern minimum: dropped provenance,
	// never retained.
	if len(strings.TrimSpace(id)) <= 1 ||
		!validSessionIDField(id) {
		return ""
	}
	if _, refused := memory.NeverStoreCategory(id); refused {
		return ""
	}
	return id
}

func sanitizeCandidateSource(s string) string {
	if !validCandidateSourceField(s) {
		return ""
	}
	return s
}

// safeTitle renders an existing memory's name as a proposal title:
// one line, at most 120 runes, redacted when the name itself is
// secret-shaped. The target slug, not the title, addresses the
// memory, so truncation/redaction loses no addressing.
func safeTitle(name string) string {
	title := strings.Join(strings.Fields(name), " ")
	if _, refused := memory.NeverStoreCategory(title); refused {
		return "[redacted memory name]"
	}
	if r := []rune(title); len(r) > 120 {
		title = strings.TrimSpace(string(r[:120]))
	}
	if title == "" {
		return "Memory"
	}
	return title
}

// safeDescription renders one-line description text within the
// 300-rune cap, redacted when secret-shaped.
func safeDescription(prefix, text string) string {
	desc := strings.Join(strings.Fields(text), " ")
	if _, refused := memory.NeverStoreCategory(desc); refused {
		desc = "[redacted description]"
	}
	desc = prefix + desc
	if r := []rune(desc); len(r) > 300 {
		desc = string(r[:300])
	}
	return desc
}

// validateForStore is the store-time gate: a proposal that could
// never be applied is refused here and counted, never stored
// pending forever (fix round 1, P2-2).
func (e *Engine) validateForStore(p Proposal) error {
	validRefs := make(map[int]bool, len(p.TurnRefs))
	for _, ref := range p.TurnRefs {
		validRefs[ref] = true
	}
	return validateProposal(p, validRefs, nil, e.knownToolSet())
}

// ProposeCandidates runs one candidate batch through the pipeline
// and stores the resulting ADD/UPDATE/DELETE proposals as pending.
// sessionID is provenance for the proposals and the audit line
// (sanitised; an unsafe id is dropped, never retained).
func (e *Engine) ProposeCandidates(cands []memory.Candidate, sessionID string) (PipelineResult, error) {
	if e.Store == nil || e.Typed == nil {
		return PipelineResult{}, fmt.Errorf("review: memory pipeline needs a proposal store and a typed-memory store")
	}
	sessionID = sanitizeSessionID(sessionID)
	var res PipelineResult
	counts := map[memory.ResolutionOp]int{}
	// Every exit path appends the audit line, failures included.
	finish := func(err error) (PipelineResult, error) {
		if logErr := e.appendPipelineLog("memory-pipeline", sessionID, counts, res, err); logErr != nil {
			err = errors.Join(err, logErr)
		}
		return res, err
	}
	existing, err := e.Typed.List()
	if err != nil {
		return finish(fmt.Errorf("review: list memories for resolution: %w", err))
	}
	// Keyed by name identity, not slug: slug-colliding distinct
	// memories must not overwrite each other in the lookup (F07).
	byName := map[string]memory.TypedMemory{}
	for _, m := range existing {
		byName[memory.MemoryIdentityKey(m.Name)] = m
	}

	var accepted []memory.Candidate
	var acceptedIdx []int
	for i, c := range cands {
		stmt := strings.TrimSpace(c.Statement)
		if stmt == "" || c.Confidence < 0 || c.Confidence > 1 ||
			(c.Type != "" && !memory.ValidMemoryType(c.Type)) || c.Type == memory.TypeFeedback {
			res.Refused = append(res.Refused, Refusal{Index: i, Category: "invalid"})
			continue
		}
		// Never-store first, over title and statement as a field
		// set (each alone, joined, and spliced): a secret-label
		// lexeme or secret format anywhere refuses outright,
		// whatever the syntax, before any proposal exists.
		if category, refused := memory.NeverStoreCategoryFields(c.Title, stmt); refused {
			res.Refused = append(res.Refused, Refusal{Index: i, Category: category})
			continue
		}
		// Derivable-content gate (memory.Gate): repo-derivable
		// notes are not memories, whoever proposed them.
		if !memory.Gate(stmt).Save {
			res.Refused = append(res.Refused, Refusal{Index: i, Category: "derivable"})
			continue
		}
		c.Statement = stmt
		c.Title = strings.Join(strings.Fields(c.Title), " ")
		c.Source = sanitizeCandidateSource(c.Source)
		if c.TurnRef <= 0 || c.TurnRef > maxTurnRef {
			c.TurnRef = 0 // unusable provenance claim: dropped, not stored
		}
		accepted = append(accepted, c)
		acceptedIdx = append(acceptedIdx, i)
	}

	res.Resolutions = memory.ResolveBatch(accepted, existing)
	for i, r := range res.Resolutions {
		if r.Op == memory.OpNoop {
			counts[r.Op]++
			continue // already stored: nothing to approve
		}
		// A memory update must never rewrite guidance: feedback
		// changes go through feedback proposals. Refused here (and
		// counted as refused, not as an update) so the owner is
		// never asked to approve what apply rejects. There is no
		// valid proposal shape for it — a candidate statement is
		// not rule/why/how — so the refusal category in the audit
		// log is the record.
		if r.Op == memory.OpUpdate {
			if target, ok := byName[memory.MemoryIdentityKey(r.TargetName)]; ok && target.Type == memory.TypeFeedback {
				res.Refused = append(res.Refused, Refusal{Index: acceptedIdx[i], Category: "feedback-target"})
				continue
			}
		}
		p := proposalForResolution(r, sessionID, byName)
		if err := e.validateForStore(p); err != nil {
			res.Refused = append(res.Refused, Refusal{Index: acceptedIdx[i], Category: "invalid"})
			continue
		}
		stored, deduped, err := e.Store.Add(p)
		if err != nil {
			return finish(fmt.Errorf("review: store pipeline proposal: %w", err))
		}
		if deduped {
			res.Deduped++
			continue
		}
		counts[r.Op]++ // honest counts: newly stored only
		res.Proposals = append(res.Proposals, stored)
	}
	return finish(nil)
}

// proposalForResolution renders one resolution as a pending
// proposal the owner can read: what changes, which memory, why,
// and the current content being replaced/removed (redacted when
// secret-bearing). Update/delete carry the TARGET's type and a
// hash of its current content for the apply-time version check.
func proposalForResolution(r memory.Resolution, sessionID string, byName map[string]memory.TypedMemory) Proposal {
	c := r.Candidate
	conf := c.Confidence
	if conf == 0 {
		conf = 0.7
	}
	typ := c.Type
	if typ == "" {
		typ = memory.TypeUser
	}
	p := Proposal{
		Kind:            KindMemory,
		MemoryType:      string(typ),
		SessionID:       sessionID,
		Confidence:      conf,
		Source:          ProposalSourceMemoryPipeline,
		CandidateSource: c.Source,
	}
	if c.TurnRef > 0 {
		p.TurnRefs = []int{c.TurnRef}
	}
	switch r.Op {
	case memory.OpUpdate, memory.OpDelete:
		target := byName[memory.MemoryIdentityKey(r.TargetName)]
		p.TargetSlug = r.TargetSlug
		p.TargetHash = TargetHash(target)
		p.Title = safeTitle(target.Name)
		p.MemoryType = string(target.Type)
		p.Preview = memory.RedactedPreview(target)
		if r.Op == memory.OpUpdate {
			p.Op = ProposalOpUpdate
			p.Description = safeDescription("", c.Statement)
			p.Body = c.Statement
		} else {
			p.Op = ProposalOpDelete
			p.Description = safeDescription("Forget: ", c.Statement)
			p.Body = "Forget this memory (removal statement).\n\nRemoval statement: " + c.Statement +
				"\n\n(Resolution: " + r.Reason + ".)"
			if len([]rune(p.Body)) > 4000 {
				p.Body = string([]rune(p.Body)[:4000])
			}
		}
	default: // add
		p.Op = ProposalOpAdd
		title := strings.TrimSpace(c.Title)
		if title == "" {
			title = memory.DeriveTitle(c.Statement)
		}
		p.Title = safeTitle(title)
		p.Description = safeDescription("", c.Statement)
		p.Body = c.Statement
	}
	return p
}

// ForgetPreview resolves a forget query to the memories it would
// touch, for the owner to see before anything is proposed. An
// exact slug/name resolves to one (or all slug-colliding copies);
// a query matching several returns them all for disambiguation.
func (e *Engine) ForgetPreview(query string) ([]memory.TypedMemory, error) {
	if e.Typed == nil {
		return nil, fmt.Errorf("review: forget needs a typed-memory store")
	}
	existing, err := e.Typed.List()
	if err != nil {
		return nil, fmt.Errorf("review: list memories for forget: %w", err)
	}
	return memory.FindForgetTargets(existing, query), nil
}

// ProposeForget proposes forgetting exactly one memory, resolved
// by slug/name or an unambiguous query. Ambiguity is an error
// listing the candidate slugs — forget never guesses, the query
// itself is never echoed (it may be secret-shaped), and the
// deletion still waits for the owner's Apply. The proposal never
// copies the memory's content: the preview is redacted when the
// content matches the never-store list, so a secret-bearing
// memory is deletable without duplicating the secret.
func (e *Engine) ProposeForget(query string) (Proposal, error) {
	if e.Store == nil {
		return Proposal{}, fmt.Errorf("review: forget needs a proposal store")
	}
	var res PipelineResult
	counts := map[memory.ResolutionOp]int{}
	finish := func(p Proposal, err error) (Proposal, error) {
		if logErr := e.appendPipelineLog("memory-forget", "", counts, res, err); logErr != nil {
			err = errors.Join(err, logErr)
		}
		return p, err
	}
	targets, err := e.ForgetPreview(query)
	if err != nil {
		res.Refused = append(res.Refused, Refusal{Category: "invalid"})
		return finish(Proposal{}, err)
	}
	switch len(targets) {
	case 0:
		res.Refused = append(res.Refused, Refusal{Category: "no-match"})
		return finish(Proposal{}, fmt.Errorf("review: forget query matches no memory"))
	case 1:
	default:
		names := make([]string, len(targets))
		for i, m := range targets {
			names[i] = memory.SafeSlugLabel(m.Name, memory.Slugify(m.Name))
		}
		res.Refused = append(res.Refused, Refusal{Category: "ambiguous"})
		return finish(Proposal{}, fmt.Errorf("review: forget query is ambiguous (%s); name one by slug", strings.Join(names, ", ")))
	}
	m := targets[0]
	p := Proposal{
		Kind:        KindMemory,
		Op:          ProposalOpDelete,
		TargetSlug:  memory.Slugify(m.Name),
		TargetHash:  TargetHash(m),
		Title:       safeTitle(m.Name),
		Description: safeDescription("Forget: ", m.Description),
		Body:        "Forget this memory (owner request). Applying deletes it permanently; the current content is shown in the preview, redacted if it matches the never-store list.",
		Preview:     memory.RedactedPreview(m),
		MemoryType:  string(m.Type),
		Confidence:  1,
		Source:      ProposalSourceMemoryPipeline,
	}
	if err := e.validateForStore(p); err != nil {
		res.Refused = append(res.Refused, Refusal{Category: "invalid"})
		return finish(Proposal{}, fmt.Errorf("review: forget proposal for %q is not applyable: %w", memory.SafeSlugLabel(m.Name, p.TargetSlug), err))
	}
	stored, deduped, err := e.Store.Add(p)
	if err != nil {
		return finish(Proposal{}, fmt.Errorf("review: store forget proposal: %w", err))
	}
	if deduped {
		res.Deduped = 1
	} else {
		counts[memory.OpDelete] = 1
		res.Proposals = []Proposal{stored}
	}
	return finish(stored, nil)
}

// ProposeConsolidation runs the deterministic consolidation plan
// (exact/near duplicates, stale) and stores each drop as a pending
// DELETE proposal showing both the dropped and the surviving
// content (redacted when secret-bearing), with hashes so apply
// refuses if either side changed or the survivor vanished.
// Scheduling is the caller's (memory.ConsolidationDue); applying
// is the owner's. Re-running while a drop is pending/rejected
// dedupes instead of re-proposing.
func (e *Engine) ProposeConsolidation(now time.Time, staleAfter time.Duration) (PipelineResult, error) {
	if e.Store == nil || e.Typed == nil {
		return PipelineResult{}, fmt.Errorf("review: consolidation needs a proposal store and a typed-memory store")
	}
	var res PipelineResult
	counts := map[memory.ResolutionOp]int{}
	finish := func(err error) (PipelineResult, error) {
		if logErr := e.appendPipelineLog("memory-consolidate", "", counts, res, err); logErr != nil {
			err = errors.Join(err, logErr)
		}
		return res, err
	}
	existing, err := e.Typed.List()
	if err != nil {
		return finish(fmt.Errorf("review: list memories for consolidation: %w", err))
	}
	byName := map[string]memory.TypedMemory{}
	for _, m := range existing {
		byName[memory.MemoryIdentityKey(m.Name)] = m
	}
	for idx, f := range memory.ConsolidationPlan(existing, now, staleAfter) {
		drop := byName[memory.MemoryIdentityKey(f.DropName)]
		body := "Consolidation: " + f.Reason + "."
		preview := "Dropped memory:\n" + memory.RedactedPreview(drop)
		p := Proposal{
			Kind:        KindMemory,
			Op:          ProposalOpDelete,
			TargetSlug:  f.DropSlug,
			TargetHash:  TargetHash(drop),
			Title:       safeTitle(f.DropName),
			Description: safeDescription("Consolidate ("+f.Kind+"): ", f.DropName),
			MemoryType:  string(f.DropType),
			Confidence:  0.9,
			Source:      ProposalSourceMemoryPipeline,
		}
		if f.KeepSlug != "" {
			keep := byName[memory.MemoryIdentityKey(f.KeepName)]
			p.KeepSlug = f.KeepSlug
			p.KeepHash = TargetHash(keep)
			body += "\nSurvivor kept: " + memory.SafeSlugLabel(keep.Name, f.KeepSlug) + "."
			preview += "\n\nSurvivor kept:\n" + memory.RedactedPreview(keep)
		}
		p.Body = body
		if r := []rune(preview); len(r) > 4000 {
			preview = string(r[:4000])
		}
		p.Preview = preview
		if err := e.validateForStore(p); err != nil {
			res.Refused = append(res.Refused, Refusal{Index: idx, Category: "invalid"})
			continue
		}
		stored, deduped, err := e.Store.Add(p)
		if err != nil {
			return finish(fmt.Errorf("review: store consolidation proposal: %w", err))
		}
		if deduped {
			res.Deduped++
			continue
		}
		counts[memory.OpDelete]++
		res.Proposals = append(res.Proposals, stored)
	}
	return finish(nil)
}

// appendPipelineLog appends the audit line for one pipeline run:
// honest resolution counts (newly stored proposals; deduped and
// refused separate, so they sum to the batch), refusal categories
// and any run error — never content. A failed append is surfaced
// — the log must not silently have holes.
func (e *Engine) appendPipelineLog(event, sessionID string, counts map[memory.ResolutionOp]int, res PipelineResult, runErr error) error {
	var cats []string
	for _, r := range res.Refused {
		cats = append(cats, r.Category)
	}
	var detailParts []string
	if len(cats) > 0 {
		detailParts = append(detailParts, "refused: "+strings.Join(cats, ","))
	}
	if runErr != nil {
		detailParts = append(detailParts, "error: "+runErr.Error())
	}
	if err := e.Store.AppendLog(LogEntry{
		Time: e.now(), Event: event, SessionID: sessionID,
		Proposals: len(res.Proposals), Deduped: res.Deduped,
		Added: counts[memory.OpAdd], Updated: counts[memory.OpUpdate],
		Deleted: counts[memory.OpDelete], Noop: counts[memory.OpNoop],
		Refused: len(res.Refused), Detail: strings.Join(detailParts, "; "),
	}); err != nil {
		return fmt.Errorf("review: append pipeline audit log: %w", err)
	}
	return nil
}
