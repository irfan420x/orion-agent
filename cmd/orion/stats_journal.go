//go:build !windows

package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// openJournalTurnLog reads the daemon's per-turn lines from the
// systemd journal. It is a var so tests can stub the journal
// without a live systemd. The returned string names the source
// for the report note.
var openJournalTurnLog = journalTurnLog

// journalTurnLog is the production journal reader: oriond logs
// to stderr, so under systemd (deploy/systemd/orion.service)
// the per-turn usage lines exist only in the journal — there is
// no <data_dir>/oriond.log unless run-oriond.sh created one.
// Try the user unit first (the laptop install), then the system
// unit (the VM install). -o cat yields the raw daemon lines the
// parser already understands; --grep keeps the export to turn
// records only. journalctl exits non-zero when nothing matches,
// which is the fall-through signal to the next unit.
func journalTurnLog() (io.ReadCloser, string, error) {
	var errs []string
	for _, args := range [][]string{
		{"--user", "-u", "orion"},
		{"-u", "orion"},
	} {
		full := append(append([]string{}, args...),
			"--no-pager", "-o", "cat", "--grep", `turn (usage|refused)`)
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		out, err := exec.CommandContext(ctx, resolveJournalctlPath1254(), full...).Output()
		cancel()
		if err != nil {
			errs = append(errs, fmt.Sprintf("journalctl %s: %v", strings.Join(args, " "), err))
			continue
		}
		if len(bytes.TrimSpace(out)) == 0 {
			errs = append(errs, fmt.Sprintf("journalctl %s: no turn records", strings.Join(args, " ")))
			continue
		}
		return io.NopCloser(bytes.NewReader(out)), "journalctl " + strings.Join(args, " "), nil
	}
	return nil, "", fmt.Errorf("%s", strings.Join(errs, "; "))
}

// journalctlSystemPaths1254 are the standard system locations
// tried when journalctl is not resolvable on the process PATH.
// Var so tests can point it at a fake; production never
// reassigns it.
var journalctlSystemPaths1254 = []string{"/usr/bin/journalctl", "/bin/journalctl"}

// resolveJournalctlPath1254 resolves journalctl: process PATH
// first (operator PATH wins), then the standard system
// locations, executable regular file only. A relative PATH
// entry (exec.ErrDot) can never shadow the system binary; a
// journalctl missing everywhere stays the bare name so the
// exec error remains honest.
func resolveJournalctlPath1254() string {
	if p, err := exec.LookPath("journalctl"); err == nil && filepath.IsAbs(p) {
		return p
	}
	for _, p := range journalctlSystemPaths1254 {
		if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() && fi.Mode()&0o111 != 0 {
			return p
		}
	}
	return "journalctl"
}
