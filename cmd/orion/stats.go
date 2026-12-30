//go:build !windows

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/irfan/orion/internal/config"
	"github.com/irfan/orion/internal/coststats"
	"github.com/irfan/orion/internal/errlog"
	"github.com/irfan/orion/internal/failstats"
)

// statsUsage is the `orion stats` help text, shared by the
// top-level command and the subcommand --help path so both print
// exactly the same text through the caller's writer.
const statsUsage = `Usage: orion stats failures [--log PATH]
       orion stats cost [--log PATH] [--json]

Failure-trace baseline (M-G1): judge every recorded turn pass/fail
from the daemon log's per-turn lines, and print first-error
categories with rates, sample size and date range. The error log
(<data_dir>/errors.log) is categorised as a separate table — it is
not per-turn. Aggregate only: no chat ids, no message text.

Cost baseline (M-H1): aggregate the same per-turn usage lines
into tokens/turn distribution (median, p90), steps/turn,
cache-hit rate per provider (same-provider, cache_reported
turns only; legacy turns excluded and counted), side-call
spend share (selector/extraction/compaction;
unknown for turns predating the side= tag, never assumed zero),
count-source split, and the top-10 expensive turn shapes.
--json prints the same report machine-readably.

  --log PATH   daemon log to read (default <data_dir>/oriond.log;
               if that file is absent, the systemd journal of the
               orion unit is read instead)
  --json       cost only: machine-readable output
`

// errStatsHelp is the sentinel loadTurnRecords returns for
// --help/-h after the subcommand (M-H1 fix round 1, P2-1): the
// caller prints usage to its own writer and returns — no report
// after help, and --json stdout stays pure. Previously it called
// cmdStats(["--help"]), which printed to real stdout and returned
// nil, so a full report followed the usage.
var errStatsHelp = errors.New("stats: help requested")

// cmdStats is `orion stats` (M-G1 failures, M-H1 cost): offline
// reports over the logs already on disk. Like `orion errors` it
// loads config only — no app build, no provider, no network — so
// it works while the daemon is down and never touches live state.
func cmdStats(args []string) error {
	if len(args) == 0 || isHelpArg(args[0]) {
		fmt.Print(statsUsage)
		if len(args) == 0 {
			return fmt.Errorf("stats: needs a subcommand (try: orion stats failures, orion stats cost)")
		}
		return nil
	}
	if args[0] != "failures" && args[0] != "cost" {
		return fmt.Errorf("stats: unknown subcommand %q (try: orion stats failures, orion stats cost)", args[0])
	}
	// LoadDataDir, not Load: stats needs only the data dir, so it
	// must not decode (or validate) the config's secrets — a
	// missing API key should not block an offline report.
	dataDir, err := config.LoadDataDir("")
	if err != nil {
		return err
	}
	if args[0] == "cost" {
		return runStatsCost(args[1:], dataDir, os.Stdout)
	}
	return runStatsFailures(args[1:], dataDir, os.Stdout)
}

// loadTurnRecords parses --log/--json-style arguments shared by
// the stats subcommands and reads the daemon log's per-turn
// records. A missing default log is a note, not an error (a
// systemd/journald install has no such file; the default path is
// a convention of run-oriond.sh, not a guarantee); an explicit
// --log that cannot be opened IS an error — the operator named
// that file. Notes are returned for the caller to surface (in
// --json mode they ride inside the JSON, keeping stdout pure).
func loadTurnRecords(cmd string, args []string, dataDir string, allowJSON bool) (turns []failstats.TurnRecord, notes []string, jsonOut bool, err error) {
	logPath := filepath.Join(dataDir, "oriond.log")
	explicitLog := false
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--log":
			if i+1 >= len(args) {
				return nil, nil, false, fmt.Errorf("stats %s: --log needs a value", cmd)
			}
			i++
			logPath = args[i]
			explicitLog = true
		case "--json":
			if !allowJSON {
				return nil, nil, false, fmt.Errorf("stats %s: unknown argument %q (try: orion stats --help)", cmd, args[i])
			}
			jsonOut = true
		default:
			if isHelpArg(args[i]) {
				return nil, nil, false, errStatsHelp
			}
			return nil, nil, false, fmt.Errorf("stats %s: unknown argument %q (try: orion stats --help)", cmd, args[i])
		}
	}
	// statecap30 r279: O_NONBLOCK + fd regular-only — a FIFO
	// plant at oriond.log/--log blocked plain os.Open forever
	// (ParseLog line cap never reached). Refusal rides the
	// existing explicit-error / journal-fallback legs.
	f, err := os.OpenFile(logPath, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err == nil {
		if info, serr := f.Stat(); serr != nil || !info.Mode().IsRegular() {
			_ = f.Close()
			if serr != nil {
				err = serr
			} else {
				err = fmt.Errorf("%s is not a regular file; refusing to read", logPath)
			}
		}
	}
	switch {
	case err == nil:
		var skipped int
		turns, skipped = failstats.ParseLog(f)
		_ = f.Close()
		if skipped > 0 {
			notes = append(notes, fmt.Sprintf("skipped %d oversized log line(s) (>1MiB) while parsing %s", skipped, logPath))
		}
	case explicitLog:
		return nil, nil, false, fmt.Errorf("stats %s: open daemon log: %w", cmd, err)
	default:
		// No default log file: under systemd oriond logs to
		// stderr -> journal, so the turn records live there,
		// not in a file only run-oriond.sh creates. Read them
		// from the journal before reporting an empty table.
		jf, source, jerr := openJournalTurnLog()
		if jerr != nil {
			notes = append(notes, fmt.Sprintf("no daemon log at %s and journal unavailable (%v) — turn table empty (use --log PATH for a journal export)", logPath, jerr))
			break
		}
		var skipped int
		turns, skipped = failstats.ParseLog(jf)
		_ = jf.Close()
		notes = append(notes, fmt.Sprintf("no daemon log at %s — read %d turn record(s) from systemd journal (%s)", logPath, len(turns), source))
		if skipped > 0 {
			notes = append(notes, fmt.Sprintf("skipped %d oversized log line(s) (>1MiB) while parsing journal", skipped))
		}
	}
	return turns, notes, jsonOut, nil
}

func runStatsFailures(args []string, dataDir string, out io.Writer) error {
	turns, notes, _, err := loadTurnRecords("failures", args, dataDir, false)
	if errors.Is(err, errStatsHelp) {
		_, err = io.WriteString(out, statsUsage)
		return err
	}
	if err != nil {
		return err
	}
	for _, note := range notes {
		fmt.Fprintf(out, "note: %s\n", note)
	}
	// ReadTail with a large n returns every entry across rotations
	// (its internal trimming only bounds memory at 2n).
	errs, err := errlog.ReadTail(dataDir, 100000, errlog.Filter{})
	if err != nil {
		return err
	}
	rep := failstats.Aggregate(turns, errs)
	var b strings.Builder
	failstats.Format(&b, rep)
	_, err = io.WriteString(out, b.String())
	return err
}

func runStatsCost(args []string, dataDir string, out io.Writer) error {
	turns, notes, jsonOut, err := loadTurnRecords("cost", args, dataDir, true)
	if errors.Is(err, errStatsHelp) {
		_, err = io.WriteString(out, statsUsage)
		return err
	}
	if err != nil {
		return err
	}
	rep := coststats.Aggregate(turns)
	rep.Notes = append(notes, rep.Notes...) // keep aggregate flags (e.g. joint clamp)
	if jsonOut {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(rep)
	}
	var b strings.Builder
	coststats.Format(&b, rep)
	_, err = io.WriteString(out, b.String())
	return err
}
