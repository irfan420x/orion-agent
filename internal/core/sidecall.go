package core

// Model routing tiers for mechanical side calls (M-H5).
//
// The memory selector, session extraction and auto-compaction
// summarisation are mechanical sub-tasks: they run on the
// owner-configured cheap tier (config side_calls) when one is
// configured for that task, with one confidence-gated
// escalation to the agent's current main provider when the
// cheap result is unparseable, low-confidence, or the cheap
// provider errors (model.RunSideCall). The main turn always
// stays on the owner's model. Unconfigured — or configured to
// the main provider/model itself — every side call runs on
// the main provider with no validator and no escalation: the
// same routing and acceptance as before M-H5. That is not
// literally byte-identical overall: some error paths now
// meter the usage a failed attempt reported (previously
// dropped on those paths), `orion config show` prints a
// side_calls line, and some error strings name the side-call
// rejection.
//
// Spend is metered through AddSideChannelUsage (the turn
// log's side= tag, measured by `orion stats cost`), now
// summing both attempts when an escalation happened, so the
// side-call TOKEN share stays honest before and after
// enabling the tier. The USD estimate does not split the
// tiers: side tokens fold into the turn total with no
// separate (provider, model) bucket, so they are priced at
// the main serving model's rate — the dollar figure
// overstates cheap-tier spend and understates the saving.
// Compare the side= token share, not dollars, before/after.

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/irfan/orion/internal/config"
	"github.com/irfan/orion/internal/memory"
	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/security"
)

// Side-call task names, mirroring config.SideCallTasks.
const (
	SideTaskSelector   = "selector"
	SideTaskExtraction = "extraction"
	SideTaskCompaction = "compaction"
	SideTaskCompress   = "compress"
	SideTaskReview     = "review"
)

// SetSideCallProvider installs (or, with a nil provider,
// clears) the cheap tier for the named tasks. NewAgent builds
// it from config; tests inject fakes here. Escalation retries
// a rejected cheap result once on the main provider.
func (a *Agent) SetSideCallProvider(p model.Provider, tasks []string, escalate bool) {
	a.sideRouteMu.Lock()
	defer a.sideRouteMu.Unlock()
	a.sideProvider = p
	a.sideTasks = make(map[string]bool, len(tasks))
	for _, task := range tasks {
		a.sideTasks[strings.ToLower(strings.TrimSpace(task))] = true
	}
	a.sideEscalate = escalate
	// r1183: a routing change invalidates any tools-shape
	// suppression recorded against the old route.
	a.sideBreakerUntil1183 = nil
}

// sideCallRoute snapshots the routing decision for one task:
// the provider to try first, the escalation provider (nil =
// no escalation), and whether the cheap tier is in play (only
// then does the caller pass its task validator — the main
// model is never held to the cheap tier's confidence bar).
// A cheap tier that resolves to the same route as the current
// main provider is not routing at all: one call, no validator,
// no double spend.
func (a *Agent) sideCallRoute(task string) (primary, escalation model.Provider, routed bool) {
	main := a.getProvider()
	a.sideRouteMu.RLock()
	side, tasks, escalate := a.sideProvider, a.sideTasks, a.sideEscalate
	a.sideRouteMu.RUnlock()
	if side == nil || !tasks[task] {
		return main, nil, false
	}
	if sameRoute(side, main) {
		return main, nil, false
	}
	if escalate {
		return side, main, true
	}
	return side, nil, true
}

// SideCallRoute is sideCallRoute for the app layer's manual
// /compress, which summarises outside the agent loop but must
// route (and escalate) exactly like auto-compaction.
func (a *Agent) SideCallRoute(task string) (primary, escalation model.Provider, routed bool) {
	if a == nil {
		return nil, nil, false
	}
	return a.sideCallRoute(task)
}

// sameRoute is model.SameRoute, the one same-route rule
// (identity, or same provider name + same known model) shared
// by every routing decision and by RunSideCall's escalation
// suppression — they must never disagree, or a validator
// could apply while its escalation is suppressed.
func sameRoute(side, main model.Provider) bool {
	return model.SameRoute(side, main)
}

// runSideCall executes one mechanical sub-task through the
// routing tier, meters every attempt's usage into the
// side-channel total, and logs an escalation when one happens
// (the owner measuring side= share should also see how often
// the cheap tier needed rescuing). validate is applied only
// when the cheap tier actually serves.
func (a *Agent) runSideCall(ctx context.Context, task string, req model.ChatRequest, validate model.SideCallValidator) (*model.ChatResponse, error) {
	primary, escalation, routed := a.sideCallRoute(task)
	if primary == nil {
		return nil, fmt.Errorf("no provider available for %s", task)
	}
	if !routed {
		validate = nil
	}
	// r1183: a toolcall-only route 400s deterministically on
	// this no-tools request; inside the breaker cooldown do
	// not call the provider or reserve budget at all.
	if err := a.sideCallSuppressed1183(task); err != nil {
		return nil, err
	}
	// Round 860: reserve before the leg (prompt estimate), so
	// in-flight side spend is visible to budget checks, then
	// reconcile actuals — or UNKNOWN when no usage came back,
	// never a silent zero. Attempts already sum into
	// res.Usage (RunSideCall), so retry spend counts once.
	est := 0
	for _, m := range req.Messages {
		est = saturatingAdd(est, model.CountTokens(m.Content))
	}
	reservation := a.budgetLedger().Reserve(a.currentBudgetTask(),
		budgetLegForSideTask860(task), a.nextBudgetLegID860(task), est)
	res, err := model.RunSideCall(ctx, primary, escalation, req, validate)
	content := ""
	if res.Response != nil {
		content = res.Response.Message.Content
	}
	a.noteSideCallResult1183(task, content, err)
	// Meter even on error: attempts that reported usage spent
	// real tokens (the selector's parse-failure rule, F-A5-5,
	// generalised to every side task and both attempts).
	a.budgetLedger().Reconcile(reservation, &res.Usage)
	a.addSideChannelUsage860(res.Usage)
	if res.Escalated {
		a.logf("side-call %s: cheap tier failed (%v); escalated to main model", task, res.PrimaryErr)
	}
	if err != nil {
		return nil, err
	}
	return res.Response, nil
}

// buildSideCallProvider constructs the cheap tier from config
// side_calls. It returns a nil provider when unconfigured.
// The entry conversion mirrors app.ModelProviderConfig (core
// cannot import app; keep the two in sync), including the
// M-H4 free-pool pin rule: an explicit side model different
// from the entry's configured model pins that model for side
// calls and bypasses the pool, while the configured model (or
// no model) reuses the entry exactly as configured — free
// pool included. Nothing here can select a model the owner
// did not name: the provider and model come only from the
// side_calls section and that provider's own entry.
func buildSideCallProvider(cfg *config.Config) (model.Provider, map[string]bool, bool, error) {
	settings := cfg.SideCallSettings()
	if !settings.Configured {
		return nil, nil, false, nil
	}
	name, modelName, err := cfg.ResolveProviderModel(settings.Provider, settings.Model)
	if err != nil {
		return nil, nil, false, fmt.Errorf("core: side_calls: %w", err)
	}
	var entry config.ProviderConfig
	found := false
	for key, p := range cfg.Providers {
		if strings.EqualFold(key, name) {
			entry, found = p, true
			break
		}
	}
	if !found {
		return nil, nil, false, fmt.Errorf("core: side_calls provider %q is not configured", name)
	}
	entry.Name = name
	configuredModel := strings.TrimSpace(entry.Model)
	if configuredModel == "" {
		configuredModel = strings.TrimSpace(cfg.Model)
	}
	if entry.FreePool != nil && entry.FreePool.Enabled &&
		settings.Model != "" && !strings.EqualFold(settings.Model, configuredModel) {
		fp := *entry.FreePool
		fp.Enabled = false
		entry.FreePool = &fp
	}
	entry.Model = modelName
	provider, err := model.NewProvider(sideModelProviderConfig(entry))
	if err != nil {
		return nil, nil, false, fmt.Errorf("core: side_calls provider %q: %w", name, err)
	}
	tasks := make(map[string]bool, len(settings.Tasks))
	for _, task := range settings.Tasks {
		tasks[task] = true
	}
	return provider, tasks, settings.Escalate, nil
}

// sideModelProviderConfig mirrors app.ModelProviderConfig —
// keep in sync (see buildSideCallProvider).
func sideModelProviderConfig(entry config.ProviderConfig) model.ProviderConfig {
	out := model.ProviderConfig{
		Name:    entry.Name,
		APIKey:  entry.APIKey,
		APIKeys: entry.APIKeys,
		BaseURL: entry.BaseURL,
		Model:   entry.Model,
	}
	if entry.FreePool != nil {
		out.FreePool = model.FreePoolConfig{
			Enabled:         entry.FreePool.Enabled,
			MaxAttempts:     entry.FreePool.MaxAttempts,
			RefreshSeconds:  entry.FreePool.RefreshSeconds,
			CooldownSeconds: entry.FreePool.CooldownSeconds,
			RequireTools:    entry.FreePool.RequireTools,
		}
	}
	return out
}

// --- Cheap-tier validators --------------------------------------
// Each encodes "low confidence" for its task. They gate only
// the cheap tier; the main model's output keeps today's
// downstream handling.

// selectorValidator: the reply must parse as a JSON name list,
// and a non-empty list naming only unknown memories is a
// hallucination signal, not a selection — escalate instead of
// silently injecting nothing.
func selectorValidator(manifest []TypedMemory) model.SideCallValidator {
	return func(content string) error {
		names, raw, err := parseSelectorResponseCounted(content, manifest)
		if err != nil {
			return err
		}
		if raw > 0 && len(names) == 0 {
			return errors.New("selector named only unknown memories")
		}
		return nil
	}
}

// extractionValidator: empty means "nothing durable" and is a
// valid cheap answer; a non-empty answer must be the bullet
// list the prompt asks for. Prose is the cheap model
// summarising chit-chat instead of extracting — escalate.
func extractionValidator(content string) error {
	trimmed := strings.TrimSpace(content)
	if trimmed == "" {
		return nil
	}
	for _, line := range strings.Split(trimmed, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "- ") || strings.HasPrefix(line, "* ") || strings.HasPrefix(line, "• ") {
			return nil
		}
	}
	return errors.New("extraction reply is not a bullet list")
}

// summaryValidator gates the cheap tier with ValidateSummary,
// so a degenerate cheap summary escalates instead of tripping
// the compaction breaker.
func summaryValidator(source []model.Message) model.SideCallValidator {
	return func(content string) error {
		return ValidateSummary(content, source)
	}
}

// ValidateSummary mirrors the downstream summary pipeline
// step for step — trim, redact, what-not-to-save filter, then
// the preservation bar on the KEPT subset — because that
// subset, not the raw reply, is what auto-compaction and
// /compress actually gate and store. Judging the raw reply
// instead would accept a summary whose shared tokens all sit
// in a sentence the filter drops (or in text redaction
// removes): downstream then refuses it, tripping the
// compaction breaker / refusing the /compress with no
// escalation rescue. Shared by both paths so the validator
// and the downstream gates cannot drift apart.
func ValidateSummary(content string, source []model.Message) error {
	summary := strings.TrimSpace(content)
	if summary == "" {
		return errors.New("summary is empty")
	}
	summary = security.RedactSecrets(summary)
	if strings.TrimSpace(summary) == "" {
		return errors.New("summary contained nothing after redaction")
	}
	kept, ok := memory.FilterExplicitSave(summary)
	if !ok {
		return errors.New("summary contains nothing worth saving")
	}
	if !summaryPreservesSource(kept, source) {
		return errors.New("summary does not preserve the source")
	}
	return nil
}
