//go:build !windows

package main

// Proactive watchers (M-J3) daemon glue: audit logging and the
// watcher branch of the scheduled-turn runner.
//
// Safety shape (binding, owner-parked): no watcher exists until
// the owner enables one with /watch; the turn itself is the same
// unattended turn every cron job gets (gate ignores allow rules,
// gated tools denied promptly, sandbox/approval untouched). The
// only new egress is the preset's fixed search query, fetched by
// the daemon before the turn (tools.SearchWeb) because
// web_search is ClassNetwork and an unattended model turn can
// never call it — the owner enabling the preset authorizes that
// specific query, results enter the prompt delimited as
// untrusted external content, and every fetch/outcome is
// audit-logged. The turn is tool-less by mechanism (every tool
// denied, safe included — fix1 P1). Failure honesty: a fetch
// failure is a job failure (backoff/disable), never a fabricated
// briefing; failure notices are deduped to one a day + disabling.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/irfan/orion/internal/app"
	"github.com/irfan/orion/internal/budget"
	"github.com/irfan/orion/internal/messaging"
	"github.com/irfan/orion/internal/permissions"
	"github.com/irfan/orion/internal/security"
	"github.com/irfan/orion/internal/tools"
)

// auditWatcher appends one watcher event to the HMAC audit log.
// Nil-safe (hand-built App / audit disabled at startup): auditing
// must never block or fail the watcher itself, but a failed
// append is logged loudly, never swallowed silently.
func auditWatcher(a *app.App, action string, job tools.CronJob, detail string) {
	if a == nil || a.Audit == nil {
		return
	}
	preset := ""
	if job.Watcher != nil {
		preset = job.Watcher.Preset
	}
	full := fmt.Sprintf("watcher=%s chat=%d job=%s %s", preset, job.ChatID, job.ID, detail)
	if _, err := a.Audit.Append("system", action, security.RedactSecrets(full)); err != nil {
		fmt.Fprintf(os.Stderr, "oriond: audit: record %s for watcher job %s failed: %v\n", action, job.ID, err)
	}
}

// watcherSearch is the fetch seam (tests substitute a fake; no
// test may hit the real search backends).
var watcherSearch = tools.SearchWebWithEgress

// watcherStillCurrent re-checks the watcher generation against
// the store immediately before a send (fix2 P2): a watcher the
// owner updated or turned off while its turn ran must not
// deliver the stale reply or notice. A hand-built App with no
// planning store (tests) has no stored generation to compare,
// so it is current; a store read error fails closed (no send).
// Tests substitute this seam.
var watcherStillCurrent = func(ctx context.Context, a *app.App, job tools.CronJob) bool {
	ps := a.PlanningStore()
	if ps == nil || job.Watcher == nil {
		return true
	}
	current, err := ps.WatcherGenerationCurrent(ctx, job.ChatID, job.ID, job.Watcher.Generation)
	if err != nil {
		fmt.Fprintf(os.Stderr, "oriond: watcher: generation re-check for job %s failed: %v (not sending)\n", job.ID, err)
		return false
	}
	return current
}

// runWatcherTurn runs one due watcher job. It mirrors
// runScheduledTurn's outcome contract exactly (budget sentinel,
// stopped sentinel, all-denied = failure, send failure logged
// not failed) and adds: daily-allowance pre-check, daemon-side
// fetch, change-only suppression, token accounting, audit.
func runWatcherTurn(a *app.App, store *messaging.SessionStore, gw *messaging.TelegramGateway, ctx context.Context, job tools.CronJob) (string, error) {
	w := job.Watcher
	now := time.Now().UTC()
	record := func(tokens int, sent bool, reply string) {
		if ps := a.PlanningStore(); ps != nil {
			if err := ps.RecordWatcherRun(context.WithoutCancel(ctx), job.ChatID, job.ID, tools.WatcherRunUpdate{
				Tokens: tokens, Sent: sent, Reply: reply, CheckedAt: now, Generation: w.Generation,
				DayLocation: a.BudgetLocation(),
			}); err != nil {
				fmt.Fprintf(os.Stderr, "oriond: watcher: record run for job %s failed: %v\n", job.ID, err)
			}
		}
	}
	// failureNotice sends a deduped failure notice and persists
	// the notice stamp so alternating failures cannot re-notice.
	failureNotice := func(notice string) {
		if !tools.WatcherFailureNoticeDue(job, now) {
			return
		}
		if !watcherStillCurrent(ctx, a, job) {
			auditWatcher(a, "watcher_stale_suppressed", job, "failure notice not sent: watcher updated/off mid-run")
			return
		}
		if err := gw.SendMessage(ctx, job.ChatID, security.RedactSecrets(notice)); err != nil {
			fmt.Fprintf(os.Stderr, "oriond: watcher: failure notice for job %s could not be sent: %v\n", job.ID, err)
			return
		}
		if ps := a.PlanningStore(); ps != nil {
			if err := ps.MarkWatcherFailureNotice(context.WithoutCancel(ctx), job.ChatID, job.ID, now); err != nil {
				fmt.Fprintf(os.Stderr, "oriond: watcher: mark failure notice for job %s failed: %v\n", job.ID, err)
			}
		}
	}
	// Per-watcher daily allowance, pre-checked: an exhausted
	// watcher fetches nothing and runs no turn. The outcome is
	// the existing budget-exceeded path (next run past budget
	// midnight, no failure strike, notice at most once/day).
	if tools.WatcherBudgetExhausted(w, now, a.BudgetLocation()) {
		auditWatcher(a, "watcher_budget_skip", job,
			fmt.Sprintf("tokens_today=%d allowance=%d", w.TokensUsedToday, w.MaxTokensPerDay))
		if !budgetNoticeAlreadySentToday(job, now, a.BudgetLocation()) && watcherStillCurrent(ctx, a, job) {
			notice := fmt.Sprintf("👀 %s watcher paused for today: its daily token allowance (%d) is used up. It resumes tomorrow; raise it with /watch %s on ... budget=<tokens> or turn it off with /watch %s off.",
				w.Preset, w.MaxTokensPerDay, w.Preset, w.Preset)
			if err := gw.SendMessage(ctx, job.ChatID, notice); err != nil {
				fmt.Fprintf(os.Stderr, "oriond: watcher: budget notice for job %s could not be sent: %v\n", job.ID, err)
			}
		}
		return "", fmt.Errorf("%w: watcher %s daily token allowance reached", tools.ErrBudgetExceeded, w.Preset)
	}
	// Daemon-side fetch of the preset's fixed queries.
	var trusted, trustedProxies []string
	if a.Config != nil {
		trusted = a.Config.TrustedEgressCIDRs
		trustedProxies = a.Config.TrustedProxies
	}
	queries := tools.WatcherQueries(job)
	results := make([]string, 0, len(queries))
	for _, q := range queries {
		res, err := watcherSearch(ctx, trusted, trustedProxies, q, 5)
		if err != nil {
			if errors.Is(err, context.Canceled) {
				return "", tools.ErrCronTurnStopped
			}
			auditWatcher(a, "watcher_fetch_failed", job, fmt.Sprintf("query=%q error=%v", q, err))
			notice := fmt.Sprintf("👀 %s watcher could not fetch fresh results (%v). It will retry with backoff and disable itself after 5 failures; /watch list shows its state.", w.Preset, err)
			if job.ConsecutiveFailures >= 4 {
				notice = fmt.Sprintf("👀 %s watcher could not fetch fresh results (%v). It has now failed 5 times in a row and is disabled. Re-enable with /watch %s on.", w.Preset, err, w.Preset)
			}
			failureNotice(notice)
			return "", fmt.Errorf("watcher %s fetch: %w", w.Preset, err)
		}
		results = append(results, res)
	}
	auditWatcher(a, "watcher_fetch", job, fmt.Sprintf("queries=%d", len(queries)))
	prompt := tools.BuildWatcherPrompt(job, results)
	// Tool-less by mechanism (fix1 P1): the prompt carries
	// untrusted search content, so EVERY tool is denied — safe
	// class included — not merely gated ones. Provider/model are
	// never pinned for a watcher (quarantined at load if set).
	reply, stats, err := runAgentTurnPinned(a, permissions.WithToolLessContext(tools.WithUnattendedTurn(ctx)), job.ChatID, job.Requester, prompt, nil, nil, true, "", "")
	tokens := 0
	if stats != nil {
		tokens = stats.Tokens
		if store != nil {
			_ = store.AddUsage(job.ChatID, stats.Tokens)
		}
	}
	if err != nil && errors.Is(err, budget.ErrBudgetExceeded) {
		record(tokens, false, "")
		auditWatcher(a, "watcher_budget_skip", job, fmt.Sprintf("chat daily budget tokens=%d", tokens))
		if !budgetNoticeAlreadySentToday(job, now, a.BudgetLocation()) && watcherStillCurrent(ctx, a, job) {
			notice := fmt.Sprintf("⏸ Daily token budget reached for this chat: %v", err)
			if sendErr := gw.SendMessage(ctx, job.ChatID, security.RedactSecrets(notice)); sendErr != nil {
				fmt.Fprintf(os.Stderr, "oriond: watcher: budget notice for job %s could not be sent: %v\n", job.ID, sendErr)
			}
		}
		return "", fmt.Errorf("%w: %v", tools.ErrBudgetExceeded, err)
	}
	if err != nil {
		record(tokens, false, "")
		if errors.Is(err, context.Canceled) {
			auditWatcher(a, "watcher_stopped", job, fmt.Sprintf("tokens=%d", tokens))
			return "", tools.ErrCronTurnStopped
		}
		auditWatcher(a, "watcher_turn_failed", job, fmt.Sprintf("tokens=%d error=%v", tokens, err))
		notice := fmt.Sprintf("👀 %s watcher failed: %v", w.Preset, err)
		if job.ConsecutiveFailures >= 4 {
			notice += "\nIt has now failed 5 times in a row and is disabled. Re-enable with /watch " + w.Preset + " on."
		}
		failureNotice(notice)
		return "", err
	}
	decision := tools.WatcherReplyDecision(job, reply)
	sent := false
	if decision == tools.WatcherSend && !watcherStillCurrent(ctx, a, job) {
		// Updated/off while the turn ran: the reply is stale.
		// Spend is still recorded (generation-guarded baseline
		// in RecordWatcherRun); nothing is delivered.
		auditWatcher(a, "watcher_stale_suppressed", job, fmt.Sprintf("tokens=%d reply not sent: watcher updated/off mid-run", tokens))
		decision = "stale"
	}
	if decision == tools.WatcherSend {
		text := fmt.Sprintf("👀 %s watcher:\n\n%s", w.Preset, reply)
		if sendErr := gw.SendMessage(ctx, job.ChatID, security.RedactSecrets(text)); sendErr != nil {
			// Transport failure: logged, not a job failure, and
			// the dedupe baseline is NOT updated, so the next
			// run re-sends instead of suppressing a message the
			// owner never saw.
			fmt.Fprintf(os.Stderr, "oriond: watcher: job %s ran but its reply could not be sent to chat %d: %v\n", job.ID, job.ChatID, sendErr)
			auditWatcher(a, "watcher_send_failed", job, fmt.Sprintf("tokens=%d error=%v", tokens, sendErr))
		} else {
			sent = true
			auditWatcher(a, "watcher_sent", job, fmt.Sprintf("tokens=%d", tokens))
		}
	} else {
		auditWatcher(a, "watcher_suppressed_"+decision, job, fmt.Sprintf("tokens=%d", tokens))
	}
	record(tokens, sent, reply)
	if tokens > w.MaxTokensPerRun {
		auditWatcher(a, "watcher_over_run_budget", job,
			fmt.Sprintf("tokens=%d per_run_expectation=%d", tokens, w.MaxTokensPerRun))
	}
	if scheduledTurnAllDenied(stats) {
		// Tool attempts in a tool-less watcher turn are the
		// defence working (poisoned snippet), not a job failure —
		// audit them; only an empty reply counts as failure.
		auditWatcher(a, "watcher_tool_attempts_denied", job, fmt.Sprintf("tool_calls=%d tokens=%d", stats.ToolCalls, tokens))
		if reply == "" {
			return reply, fmt.Errorf("watcher turn: all %d tool call(s) were denied (tool-less turn) and no reply was produced", stats.ToolCalls)
		}
	}
	return reply, nil
}
