//go:build !windows

package main

import (
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/irfan/orion/internal/config"
	"github.com/irfan/orion/internal/errlog"
)

// cmdErrors is `orion errors` (M-F8): tail/filter the dedicated
// error log (<data_dir>/errors.log) without grepping the main
// journal. It loads config only — no app build, no MCP, no tee
// side effects — so it works even when the daemon is down.
func cmdErrors(args []string) error {
	if len(args) > 0 && isHelpArg(args[0]) {
		fmt.Print(`Usage: orion errors [--tail N] [--level error|warn] [--component NAME] [--grep TEXT]

Show the newest entries from the dedicated error log
(<data_dir>/errors.log, structured and secret-redacted; disable
with "error_log": {"disabled": true} in config). Default: last 50.
`)
		return nil
	}
	cfg, err := config.Load("")
	if err != nil {
		return err
	}
	return runErrors(args, cfg.DataDir, os.Stdout)
}

func runErrors(args []string, dataDir string, out io.Writer) error {
	n := 50
	var filter errlog.Filter
	for i := 0; i < len(args); i++ {
		next := func() (string, error) {
			if i+1 >= len(args) {
				return "", fmt.Errorf("errors: %s needs a value", args[i])
			}
			i++
			return args[i], nil
		}
		switch args[i] {
		case "--tail", "-n":
			v, err := next()
			if err != nil {
				return err
			}
			parsed, err := strconv.Atoi(v)
			if err != nil || parsed < 1 || parsed > 10000 {
				return fmt.Errorf("errors: --tail must be 1-10000, got %q", v)
			}
			n = parsed
		case "--level":
			v, err := next()
			if err != nil {
				return err
			}
			if v != "error" && v != "warn" {
				return fmt.Errorf("errors: --level must be error or warn, got %q", v)
			}
			filter.Level = v
		case "--component":
			v, err := next()
			if err != nil {
				return err
			}
			filter.Component = strings.ToLower(strings.TrimSpace(v))
		case "--grep":
			v, err := next()
			if err != nil {
				return err
			}
			filter.Contains = v
		default:
			return fmt.Errorf("errors: unknown argument %q (try: orion errors --help)", args[i])
		}
	}
	entries, err := errlog.ReadTail(dataDir, n, filter)
	if err != nil {
		return err
	}
	if len(entries) == 0 {
		fmt.Fprintf(out, "no errors recorded in %s\n", errlog.Path(dataDir))
		return nil
	}
	for _, e := range entries {
		suffix := ""
		if e.Suppressed > 0 {
			suffix = fmt.Sprintf(" (+%d suppressed repeats)", e.Suppressed)
		}
		fmt.Fprintf(out, "%s %-5s %s: %s%s\n",
			e.Time.Local().Format("2006-01-02 15:04:05"), e.Level, e.Component, e.Message, suffix)
	}
	return nil
}
