//go:build !windows

package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/irfan/orion/internal/config"
	"github.com/irfan/orion/internal/security"
)

// cmdAudit is `orion audit` (M-G5 trust receipts): read-only
// reports over the hash-chained audit log. Like `orion stats` it
// loads config only for the data dir — no app build, no provider,
// no network — and verification never writes to the log, its head
// checkpoint or its key, so it is safe against the live log while
// the daemon runs. Output is aggregate: counts, locations and
// decision metadata only, never entry contents or arguments.
// errAuditHelp is parseAuditArgs' signal that --help/-h appeared:
// the caller prints usage and returns nil WITHOUT executing the
// subcommand (M-G5 fix round 1, P2-3 — previously the help branch
// returned a nil error with an empty log path, so
// `verify --log X --help` verified the default log).
var errAuditHelp = errors.New("audit: help requested")

const auditUsage = `Usage: orion audit verify [--log PATH]
       orion audit approvals [--log PATH] [--limit N]

Trust receipts (M-G5) over the hash-chained audit log
(<data_dir>/audit.jsonl), read-only: nothing is written, so both
commands are safe while the daemon runs.

  verify     recompute the HMAC hash chain and check the signed
             head checkpoint; reports entries checked and the
             first bad line/seq on tamper, reordering, deletion
             or truncation (including a partial last line).
             Exit code is non-zero when verification fails.
  approvals  list recent permission-gate decisions (time, chat,
             tool, decision, source; never arguments) from the
             verified log, newest last. Decisions are recorded
             from this build onward; older logs list none.

  --log PATH   audit log to read (default <data_dir>/audit.jsonl)
  --limit N    approvals to list, 1-200 (default 20)
`

func cmdAudit(args []string) error {
	if len(args) == 0 || isHelpArg(args[0]) {
		fmt.Print(auditUsage)
		if len(args) == 0 {
			return fmt.Errorf("audit: needs a subcommand (try: orion audit verify)")
		}
		return nil
	}
	switch args[0] {
	case "verify":
		return runAuditVerify(args[1:], os.Stdout)
	case "approvals":
		return runAuditApprovals(args[1:], os.Stdout)
	default:
		return fmt.Errorf("audit: unknown subcommand %q (try: orion audit verify)", args[0])
	}
}

// parseAuditArgs parses the shared [--log PATH] flag plus, when
// allowLimit, [--limit N]. It returns the explicit log path (""
// when absent: the caller resolves the data-dir default, so an
// explicit --log never needs config at all).
func parseAuditArgs(cmd string, args []string, allowLimit bool) (logPath string, limit int, err error) {
	limit = 20
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--log":
			if i+1 >= len(args) {
				return "", 0, fmt.Errorf("audit %s: --log needs a value", cmd)
			}
			i++
			logPath = args[i]
		case "--limit":
			if !allowLimit {
				return "", 0, fmt.Errorf("audit %s: unknown argument %q (try: orion audit --help)", cmd, args[i])
			}
			if i+1 >= len(args) {
				return "", 0, fmt.Errorf("audit %s: --limit needs a value", cmd)
			}
			i++
			n, convErr := strconv.Atoi(args[i])
			if convErr != nil || n < 1 || n > 200 {
				return "", 0, fmt.Errorf("audit %s: --limit must be 1-200, got %q", cmd, args[i])
			}
			limit = n
		default:
			if isHelpArg(args[i]) {
				return "", 0, errAuditHelp
			}
			return "", 0, fmt.Errorf("audit %s: unknown argument %q (try: orion audit --help)", cmd, args[i])
		}
	}
	return logPath, limit, nil
}

// resolveAuditLogPath applies the <data_dir>/audit.jsonl default
// when --log was not given. LoadDataDir, not Load: the audit
// commands need only the data dir, so a missing API key must not
// block an offline verification.
func resolveAuditLogPath(explicit string) (string, error) {
	if explicit != "" {
		return explicit, nil
	}
	dataDir, err := config.LoadDataDir("")
	if err != nil {
		return "", err
	}
	return filepath.Join(dataDir, "audit.jsonl"), nil
}

// printVerifyReport renders the aggregate report. It never prints
// entry contents.
func printVerifyReport(out io.Writer, logPath string, rep security.VerifyReport) {
	if rep.OK {
		fmt.Fprintf(out, "audit verify: OK\n")
	} else {
		fmt.Fprintf(out, "audit verify: FAILED\n")
	}
	fmt.Fprintf(out, "log: %s\n", logPath)
	if rep.OK {
		fmt.Fprintf(out, "entries checked: %d (%d hmac, %d legacy)\n",
			rep.EntriesChecked, rep.HMACEntries, rep.LegacyEntries)
	} else {
		fmt.Fprintf(out, "entries checked before failure: %d (%d hmac, %d legacy)\n",
			rep.EntriesChecked, rep.HMACEntries, rep.LegacyEntries)
	}
	switch {
	case rep.HeadPresent && rep.HeadSeq > 0:
		fmt.Fprintf(out, "head checkpoint: present, seq %d\n", rep.HeadSeq)
	case rep.HeadPresent:
		fmt.Fprintf(out, "head checkpoint: present but unreadable\n")
	default:
		fmt.Fprintf(out, "head checkpoint: absent (clean tail truncation is undetectable without one)\n")
	}
	if !rep.OK {
		if rep.FirstBadLine > 0 {
			fmt.Fprintf(out, "first bad line: %d (seq %d)\n", rep.FirstBadLine, rep.FirstBadSeq)
		}
		fmt.Fprintf(out, "reason: %s\n", rep.Reason)
		if rep.Truncated && strings.Contains(rep.Reason, "partial") {
			// The read-only verifier takes no lock, so a partial
			// tail can be an in-flight daemon append rather than
			// truncation; say so instead of only alarming.
			fmt.Fprintf(out, "hint: if the daemon was appending during verification, rerun to confirm\n")
		}
	}
}

func runAuditVerify(args []string, out io.Writer) error {
	explicit, _, err := parseAuditArgs("verify", args, false)
	if errors.Is(err, errAuditHelp) {
		fmt.Fprint(out, auditUsage)
		return nil
	}
	if err != nil {
		return err
	}
	logPath, err := resolveAuditLogPath(explicit)
	if err != nil {
		return err
	}
	rep, err := security.VerifyAuditLogReadOnly(logPath)
	if err != nil {
		return fmt.Errorf("audit verify: %w", err)
	}
	printVerifyReport(out, logPath, rep)
	if !rep.OK {
		// Non-zero exit, loudly: main prints this to stderr.
		return fmt.Errorf("audit verify: FAILED: %s", rep.Reason)
	}
	return nil
}

func runAuditApprovals(args []string, out io.Writer) error {
	explicit, limit, err := parseAuditArgs("approvals", args, true)
	if errors.Is(err, errAuditHelp) {
		fmt.Fprint(out, auditUsage)
		return nil
	}
	if err != nil {
		return err
	}
	logPath, err := resolveAuditLogPath(explicit)
	if err != nil {
		return err
	}
	entries, rep, err := security.ReadVerifiedAuditEntries(logPath)
	if err != nil {
		return fmt.Errorf("audit approvals: %w", err)
	}
	if !rep.OK {
		// Never list decisions from an unverified log.
		printVerifyReport(out, logPath, rep)
		return fmt.Errorf("audit approvals: log failed verification: %s", rep.Reason)
	}
	decisions, skipped := security.RecentApprovalDecisions(entries, limit)
	fmt.Fprintf(out, "approval decisions in %s (%d entries verified, showing %d, newest last):\n",
		logPath, rep.EntriesChecked, len(decisions))
	if len(decisions) == 0 {
		fmt.Fprintf(out, "  (none recorded — gate decisions are audit-logged from this build onward)\n")
	}
	for _, d := range decisions {
		fmt.Fprintf(out, "  %s  chat=%d  tool=%s  decision=%s  source=%s  (seq %d)\n",
			d.Timestamp.UTC().Format(time.RFC3339), d.ChatID, d.Tool, d.Decision, d.Source, d.Seq)
	}
	if skipped > 0 {
		fmt.Fprintf(out, "note: skipped %d malformed approval_decision entries\n", skipped)
	}
	return nil
}
