// rc25 tests: F-A19-7 — the Makefile's Go toolchain fallback must
// include the audit toolchain path, and Go-free targets (clean,
// version) must work on a Go-less host instead of dying at parse
// time on the $(error).
//
// The Go-less host is simulated with GO=/nonexistent/go on the
// command line: a command-line GO cannot be reassigned by the
// fallback chain, so it stays unrunnable — exactly the state a
// host with no working Go candidate reaches. The Makefile is
// copied to a scratch dir so `make clean` never touches the real
// bin/ (the live binaries) and `make version` never needs the
// repo's version.go (it degrades to empty/unknown there, which is
// fine — the test only asserts the target runs).
package orion_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// makeTestRun runs `make -f <makefile> <args...>` in dir and returns
// its combined output and exit code.
func makeTestRun(t *testing.T, dir, makefile string, args ...string) (string, int) {
	t.Helper()
	argv := append([]string{"-f", makefile}, args...)
	cmd := exec.Command("make", argv...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	code := 0
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			code = exitErr.ExitCode()
		} else {
			t.Fatalf("run make %v: %v", argv, err)
		}
	}
	return string(out), code
}

func TestMakefileGoFallback(t *testing.T) {
	repoRoot := installTestRepoRoot(t)
	raw, err := os.ReadFile(filepath.Join(repoRoot, "Makefile"))
	if err != nil {
		t.Fatalf("read Makefile: %v", err)
	}
	// The audit toolchain path must be a candidate (and named in
	// the parse-time error, so the operator knows it was checked).
	if !strings.Contains(string(raw), "workspace/orion-audit/toolchain/go/bin/go") {
		t.Error("Makefile does not list the audit toolchain path (~/workspace/orion-audit/toolchain/go/bin/go) as a Go candidate")
	}

	dir := t.TempDir()
	makefile := filepath.Join(dir, "Makefile")
	if err := os.WriteFile(makefile, raw, 0o644); err != nil {
		t.Fatalf("copy Makefile: %v", err)
	}
	// A broken GO on the command line simulates the Go-less host.
	broken := "GO=/nonexistent/go"

	if out, code := makeTestRun(t, dir, makefile, broken, "clean"); code != 0 {
		t.Errorf("make clean with a broken GO: exit %d, want 0 (clean is Go-free):\n%s", code, out)
	}
	if out, code := makeTestRun(t, dir, makefile, broken, "version"); code != 0 {
		t.Errorf("make version with a broken GO: exit %d, want 0 (version is Go-free):\n%s", code, out)
	} else if !strings.Contains(out, "orion") {
		t.Errorf("make version output = %q, want it to name orion", out)
	}
	if out, code := makeTestRun(t, dir, makefile, broken, "test"); code == 0 {
		t.Errorf("make test with a broken GO: exit 0, want non-zero (test needs Go):\n%s", out)
	} else if !strings.Contains(out, "Go toolchain not found") {
		t.Errorf("make test with a broken GO did not fail with the toolchain error:\n%s", out)
	}
	// Bare `make` is the default target (release-check), which
	// needs Go — it must still fail with the toolchain error.
	if out, code := makeTestRun(t, dir, makefile, broken); code == 0 {
		t.Errorf("bare make with a broken GO: exit 0, want non-zero (the default target needs Go):\n%s", out)
	} else if !strings.Contains(out, "Go toolchain not found") {
		t.Errorf("bare make with a broken GO did not fail with the toolchain error:\n%s", out)
	}
}

// TestMakefileCIParity pins test/CI S3 (census entry 8): make
// test must run the suite the way CI does (TMPDIR=/tmp, display
// vars unset, -timeout 20m) and make ci must mirror ci.yml
// gate-for-gate in order (gofmt -l ., vet, build, test), so the
// local command cannot drift from the CI gate again. Exact
// recipe lines, anchored: a weakened line is a different line.
// S4 extends the mirror: -shuffle=on -count=1 in both make test
// and make ci, same gate flags as ci.yml (CI's -v + job-summary
// census is publishing instrumentation, pinned in
// ci_workflow_test.go; there is no $GITHUB_STEP_SUMMARY locally).
func TestMakefileCIParity(t *testing.T) {
	repoRoot := installTestRepoRoot(t)
	raw, err := os.ReadFile(filepath.Join(repoRoot, "Makefile"))
	if err != nil {
		t.Fatalf("read Makefile: %v", err)
	}
	lines := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
	lineSet := map[string]bool{}
	for _, l := range lines {
		lineSet[l] = true
	}
	for _, want := range []string{
		// P0 (makecisplit709): make ci gates run in one recipe
		// collecting each status, so no gate suppresses a
		// later one; exact lines anchored. P0
		// (makegateinv715): the gofmt/vet/build legs capture
		// their output for the SHA-bound inventories CI
		// publishes (cigateinv710); gate commands unchanged.
		"\t$(GOFMT) -l . > format.log 2>&1; \\",
		"\t$(GO) vet ./... > vet.log 2>&1; \\",
		"\t$(GO) build ./... > build.log 2>&1; \\",
		"\t) > format-inventory.md; block_status=$$?; \\",
		"\t) > vet-inventory.md; block_status=$$?; \\",
		"\t) > build-inventory.md; block_status=$$?; \\",
		// S6 (census entry 10, D8): /tmp ENOSPC preflight —
		// exact recipe, named harness error, floor variable.
		"ORION_TMP_MIN_FREE_KB ?= 262144",
		"tmp-preflight:",
		"\t@free_kb=$$(df -Pk /tmp | awk 'NR==2 {print $$4}'); \\",
	} {
		if !lineSet[want] {
			t.Errorf("Makefile is missing exact recipe line %q (make test/ci must mirror ci.yml in the reference env)", want)
		}
	}
	if !strings.Contains(string(raw), "harness: /tmp ENOSPC preflight FAIL") {
		t.Error("Makefile tmp-preflight lacks the named harness error (S6, census entry 10)")
	}
	// The ci target exists, runs the S6 preflight first, and its
	// gates run in ci.yml order: gofmt check, vet, build, test.
	ciAt := -1
	for i, l := range lines {
		if l == "ci: tmp-preflight" {
			ciAt = i
			break
		}
	}
	if ciAt < 0 {
		t.Fatal("Makefile has no ci: tmp-preflight target (S3 mirror + S6 preflight first)")
	}
	order := []string{"$(GOFMT) -l .", "$(GO) vet ./...", "$(GO) build ./...", "$(GO) test -timeout 20m -shuffle=on -count=1 -json ./..."}
	pos := ciAt
	for _, needle := range order {
		found := -1
		for i := pos; i < len(lines); i++ {
			if strings.Contains(lines[i], needle) {
				found = i
				break
			}
		}
		if found < 0 {
			t.Fatalf("make ci gate %q not found in order after line %d", needle, pos)
		}
		pos = found + 1
	}
	// fmt must check the same tree CI checks (gofmt -l .), not a
	// narrower subtree.
	if strings.Contains(string(raw), "gofmt -l cmd internal") {
		t.Error("Makefile fmt still checks only cmd internal; CI checks gofmt -l . (S3 parity)")
	}
	// P0 (cimirror703): the race and govulncheck CI jobs
	// (ciracevuln702, RELEASE.md P0.1) must have local mirrors
	// with the same gate flags and the same pinned scanner, so
	// a red job is reproducible before push instead of first
	// seen in Actions. Exact recipe lines, anchored like the
	// S3 pins above: a weakened flag or an unpinned scanner is
	// a different line and fails. The targets are deliberately
	// NOT make ci dependencies yet — folding a long race run
	// plus a network scan into every local ci is Atlas's owed
	// decision (702 status), so this pin does not lock it.
	for _, want := range []string{
		"race:",
		"vulncheck:",
		// P0 (makevulninv712): the scan output is captured for
		// the SHA-bound inventory below; gate unchanged (same
		// pinned scanner, same ./... scope).
		"\t$(GO) run golang.org/x/vuln/cmd/govulncheck@v1.11.0 ./... > vuln-scan.log 2>&1; \\",
		"\tcommit=$$(git rev-parse HEAD 2>/dev/null || echo unknown); \\",
		"\tcase \"$$commit\" in *[!0-9a-f]*) commit=unknown;; esac; [ \"$${#commit}\" -eq 40 ] || commit=unknown; \\",
		"\techo \"- commit: $$commit\"; \\",
		"\techo \"- scanner: golang.org/x/vuln/cmd/govulncheck@v1.11.0\"; \\",
		"\ttoolchain=$$($(GO) version); \\",
		"\tscanned=$$(date -u +%Y-%m-%dT%H:%M:%SZ); \\",
		"\techo \"- toolchain: $$toolchain\"; \\",
		"\techo \"- scanned (UTC): $$scanned\"; \\",
		"\techo \"- exit status: $$status\"; \\",
		"\t) > vuln-inventory.md; block_status=$$?; \\",
		"\tcat vuln-inventory.md || inv_status=1; \\",
		"\tif [ $$status -ne 0 ]; then exit $$status; fi; \\",
	} {
		if !lineSet[want] {
			t.Errorf("Makefile is missing exact line %q (make race/vulncheck must mirror the ciracevuln702 CI jobs: same flags, pinned scanner, SHA-bound vuln inventory) (P0 cimirror703, makevulninv712)", want)
		}
	}
	// P0 (makeinv707): make test and make race must publish the
	// same SHA-bound failure inventory CI publishes (ciinv696,
	// ciraceinv704) — gate flags and reference env unchanged,
	// -json is instrumentation only, the inventory renders via
	// tools/testinventory bound to HEAD, and the recipe exits
	// with the test status (an inventory-tool failure on a green
	// run also fails, matching CI). Without this a local
	// reproduction of a red job is raw unclassified text and
	// base-vs-candidate classification cannot be done locally.
	// P0 (makeinvfail718): the render captures stderr too
	// (test/race-inventory.err), mirroring ciinvfail714 — a
	// testinventory exit 2 writes only to stderr, so stdout-only
	// capture left an empty local inventory and lost the error.
	for _, want := range []string{
		"\tenv -u DISPLAY -u WAYLAND_DISPLAY TMPDIR=/tmp $(GO) test -timeout 20m -shuffle=on -count=1 -json ./... > test-events.json; \\",
		"\t$(GO) run ./tools/testinventory -sha \"$$(git rev-parse HEAD)\" test-events.json > test-inventory.md 2> test-inventory.err; \\",
		"\tenv -u DISPLAY -u WAYLAND_DISPLAY TMPDIR=/tmp CGO_ENABLED=1 $(GO) test -race -count=1 -timeout 75m -json ./... > race-events.json; \\",
		"\t$(GO) run ./tools/testinventory -sha \"$$(git rev-parse HEAD)\" race-events.json > race-inventory.md 2> race-inventory.err; \\",
	} {
		if !lineSet[want] {
			t.Errorf("Makefile is missing exact line %q (make test/race must mirror the CI SHA-bound inventory step) (P0 makeinv707)", want)
		}
	}
	if strings.Contains(string(raw), "@latest") {
		t.Error("Makefile uses @latest: the govulncheck scanner version must stay pinned; @latest makes vulnerability results non-reproducible (P0 cimirror703)")
	}
}

// TestMakefileCIGatesIndependent pins P0 (makecisplit709): make ci
// must run every gate even when an earlier gate fails, the local
// mirror of the independent CI jobs (cisplit694/civetsplit708).
// Sequential recipes let a gofmt failure suppress vet, build and
// test locally — the exact blackout upgrade/audit/CI.md P0
// recorded for 15 CI runs — and make ci's raw test leg published
// no SHA-bound inventory, unlike make test (makeinv707) and CI
// (ciinv696). Behavioural: scratch dir, unformatted .go file
// (gofmt gate red), stub GO whose vet fails; build, test and the
// inventory render must still run, and the exit must be nonzero.
func TestMakefileCIGatesIndependent(t *testing.T) {
	if _, err := exec.LookPath("gofmt"); err != nil {
		t.Skip("gofmt not on PATH; make ci gofmt gate cannot run here")
	}
	repoRoot := installTestRepoRoot(t)
	raw, err := os.ReadFile(filepath.Join(repoRoot, "Makefile"))
	if err != nil {
		t.Fatalf("read Makefile: %v", err)
	}
	dir := t.TempDir()
	makefile := filepath.Join(dir, "Makefile")
	if err := os.WriteFile(makefile, raw, 0o644); err != nil {
		t.Fatalf("copy Makefile: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "bad.go"), []byte("package bad\n\nfunc  F( ) {}\n"), 0o644); err != nil {
		t.Fatalf("write unformatted file: %v", err)
	}
	logPath := filepath.Join(dir, "stub.log")
	stub := "#!/bin/sh\n" +
		"echo \"$@\" >> \"" + logPath + "\"\n" +
		"case \"$1\" in\n" +
		"version) echo \"go version go1.27.4 linux/amd64\" ;;\n" +
		"vet) echo \"vet stub failure\" >&2; exit 3 ;;\n" +
		"test) echo '{\"Action\":\"pass\",\"Package\":\"stub\"}' ;;\n" +
		"run) echo \"# stub inventory\" ;;\n" +
		"esac\n" +
		"exit 0\n"
	stubPath := filepath.Join(dir, "go-stub")
	if err := os.WriteFile(stubPath, []byte(stub), 0o755); err != nil {
		t.Fatalf("write stub go: %v", err)
	}
	out, code := makeTestRun(t, dir, makefile, "GO="+stubPath, "ci")
	if code == 0 {
		t.Errorf("make ci with red gofmt+vet gates: exit 0, want nonzero:\n%s", out)
	}
	logRaw, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read stub log: %v (make ci output:\n%s)", err, out)
	}
	log := string(logRaw)
	for _, want := range []string{"vet ./...", "build ./...", "test -timeout 20m -shuffle=on -count=1 -json ./...", "run ./tools/testinventory"} {
		if !strings.Contains(log, want) {
			t.Errorf("make ci never ran %q after earlier gate failures (gates must be independent, P0 makecisplit709); stub log:\n%s\nmake ci output:\n%s", want, log, out)
		}
	}
	if !strings.Contains(out, "bad.go") {
		t.Errorf("make ci output does not name the unformatted file bad.go:\n%s", out)
	}
	if !strings.Contains(out, "stub inventory") {
		t.Errorf("make ci did not print the SHA-bound test inventory (makeinv707 mirror):\n%s", out)
	}
}

// TestMakefileVulncheckInventory pins P0 (makevulninv712): make
// vulncheck must publish the same SHA-bound inventory shape CI
// publishes (civulninv706) — commit, pinned scanner, toolchain,
// UTC scan time, exit status, captured scan output — and exit
// with the scan status. It was the last local P0.1 mirror still
// raw-only, so a local reproduction of a red vuln job left no
// classifiable evidence (RELEASE.md P0.1 classify each failure,
// Deployment truth #1 exact compiler/scanner). Behavioural:
// scratch dir (not a git checkout, so commit degrades to
// "unknown", never a fabricated SHA), stub GO whose scan prints
// a finding and exits 3 (reachable vulnerability), then a green
// stub exiting 0.
func TestMakefileVulncheckInventory(t *testing.T) {
	repoRoot := installTestRepoRoot(t)
	raw, err := os.ReadFile(filepath.Join(repoRoot, "Makefile"))
	if err != nil {
		t.Fatalf("read Makefile: %v", err)
	}
	for _, tc := range []struct {
		name     string
		scanExit string
		wantCode bool // true: nonzero
	}{
		{"red scan", "3", true},
		{"green scan", "0", false},
	} {
		dir := t.TempDir()
		makefile := filepath.Join(dir, "Makefile")
		if err := os.WriteFile(makefile, raw, 0o644); err != nil {
			t.Fatalf("%s: copy Makefile: %v", tc.name, err)
		}
		logPath := filepath.Join(dir, "stub.log")
		stub := "#!/bin/sh\n" +
			"echo \"$@\" >> \"" + logPath + "\"\n" +
			"case \"$1\" in\n" +
			"version) echo \"go version go1.27.4 linux/amd64\" ;;\n" +
			"run) echo \"stub vulnerability finding\"; exit " + tc.scanExit + " ;;\n" +
			"esac\n" +
			"exit 0\n"
		stubPath := filepath.Join(dir, "go-stub")
		if err := os.WriteFile(stubPath, []byte(stub), 0o755); err != nil {
			t.Fatalf("%s: write stub go: %v", tc.name, err)
		}
		out, code := makeTestRun(t, dir, makefile, "GO="+stubPath, "vulncheck")
		if tc.wantCode && code == 0 {
			t.Errorf("%s: make vulncheck exit 0, want nonzero (scan status must propagate):\n%s", tc.name, out)
		}
		if !tc.wantCode && code != 0 {
			t.Errorf("%s: make vulncheck exit %d, want 0:\n%s", tc.name, code, out)
		}
		invRaw, err := os.ReadFile(filepath.Join(dir, "vuln-inventory.md"))
		if err != nil {
			t.Fatalf("%s: read vuln-inventory.md: %v (make vulncheck output:\n%s)", tc.name, err, out)
		}
		inv := string(invRaw)
		for _, want := range []string{
			"# govulncheck inventory",
			"- commit: unknown",
			"- scanner: golang.org/x/vuln/cmd/govulncheck@v1.11.0",
			"- toolchain: go version go1.27.4 linux/amd64",
			"- scanned (UTC): ",
			"- exit status: " + tc.scanExit,
			"stub vulnerability finding",
		} {
			if !strings.Contains(inv, want) {
				t.Errorf("%s: vuln-inventory.md missing %q:\n%s", tc.name, want, inv)
			}
		}
		if !strings.Contains(out, "# govulncheck inventory") {
			t.Errorf("%s: make vulncheck did not print the inventory:\n%s", tc.name, out)
		}
		logRaw, err := os.ReadFile(logPath)
		if err != nil {
			t.Fatalf("%s: read stub log: %v", tc.name, err)
		}
		if !strings.Contains(string(logRaw), "run golang.org/x/vuln/cmd/govulncheck@v1.11.0 ./...") {
			t.Errorf("%s: pinned scanner gate never ran; stub log:\n%s", tc.name, logRaw)
		}
	}
}

// TestMakefileCIGateInventories pins P0 (makegateinv715): the
// local `make ci` gofmt/vet/build legs must publish the same
// SHA-bound inventories CI publishes (cigateinv710) — commit,
// toolchain, UTC check time, exact exit status, captured gate
// output — mirroring make test/race/vulncheck (makeinv707,
// makevulninv712). They were the last local P0.1 legs still
// raw-only, so a local reproduction of a red format/vet/build
// job left no classifiable evidence (RELEASE.md P0.1 classify
// each failure). Worse, the gofmt leg captured only stdout and
// discarded gofmt's exit status: a syntax-error file makes
// gofmt exit 2 with empty stdout, so the local gofmt gate
// passed green on an unparseable tree. Behavioural: scratch
// dir (not a git checkout, so commit degrades to "unknown",
// never a fabricated SHA), stub GO; red gofmt+vet+build first,
// then the syntax-error case with every stub gate green.
func TestMakefileCIGateInventories(t *testing.T) {
	if _, err := exec.LookPath("gofmt"); err != nil {
		t.Skip("gofmt not on PATH; make ci gofmt gate cannot run here")
	}
	repoRoot := installTestRepoRoot(t)
	raw, err := os.ReadFile(filepath.Join(repoRoot, "Makefile"))
	if err != nil {
		t.Fatalf("read Makefile: %v", err)
	}
	for _, tc := range []struct {
		name      string
		file      string
		content   string
		vetExit   string
		buildExit string
		wantInv   map[string][]string
	}{
		{
			name:      "red gofmt vet build",
			file:      "bad.go",
			content:   "package bad\n\nfunc  F( ) {}\n",
			vetExit:   "3",
			buildExit: "5",
			wantInv: map[string][]string{
				"format-inventory.md": {"# gofmt inventory", "- exit status: 1", "bad.go"},
				"vet-inventory.md":    {"# go vet inventory", "- exit status: 3", "vet stub failure"},
				"build-inventory.md":  {"# go build inventory", "- exit status: 5", "build stub failure"},
			},
		},
		{
			name:      "gofmt error never green",
			file:      "broken.go",
			content:   "package bad\n\nfunc F( {\n",
			vetExit:   "0",
			buildExit: "0",
			wantInv: map[string][]string{
				"format-inventory.md": {"# gofmt inventory", "- exit status: 2", "broken.go"},
				"vet-inventory.md":    {"# go vet inventory", "- exit status: 0"},
				"build-inventory.md":  {"# go build inventory", "- exit status: 0"},
			},
		},
	} {
		dir := t.TempDir()
		makefile := filepath.Join(dir, "Makefile")
		if err := os.WriteFile(makefile, raw, 0o644); err != nil {
			t.Fatalf("%s: copy Makefile: %v", tc.name, err)
		}
		if err := os.WriteFile(filepath.Join(dir, tc.file), []byte(tc.content), 0o644); err != nil {
			t.Fatalf("%s: write %s: %v", tc.name, tc.file, err)
		}
		logPath := filepath.Join(dir, "stub.log")
		stub := "#!/bin/sh\n" +
			"echo \"$@\" >> \"" + logPath + "\"\n" +
			"case \"$1\" in\n" +
			"version) echo \"go version go1.27.4 linux/amd64\" ;;\n" +
			"vet) echo \"vet stub failure\" >&2; exit " + tc.vetExit + " ;;\n" +
			"build) echo \"build stub failure\" >&2; exit " + tc.buildExit + " ;;\n" +
			"test) echo '{\"Action\":\"pass\",\"Package\":\"stub\"}' ;;\n" +
			"run) echo \"# stub inventory\" ;;\n" +
			"esac\n" +
			"exit 0\n"
		stubPath := filepath.Join(dir, "go-stub")
		if err := os.WriteFile(stubPath, []byte(stub), 0o755); err != nil {
			t.Fatalf("%s: write stub go: %v", tc.name, err)
		}
		out, code := makeTestRun(t, dir, makefile, "GO="+stubPath, "ci")
		if code == 0 {
			t.Errorf("%s: make ci exit 0, want nonzero (a red gate must fail the target):\n%s", tc.name, out)
		}
		for invName, wants := range tc.wantInv {
			invRaw, err := os.ReadFile(filepath.Join(dir, invName))
			if err != nil {
				t.Errorf("%s: read %s: %v (make ci output:\n%s)", tc.name, invName, err, out)
				continue
			}
			inv := string(invRaw)
			for _, want := range append([]string{
				"- commit: unknown",
				"- toolchain: go version go1.27.4 linux/amd64",
				"- checked (UTC): ",
			}, wants...) {
				if !strings.Contains(inv, want) {
					t.Errorf("%s: %s missing %q:\n%s", tc.name, invName, want, inv)
				}
			}
			if !strings.Contains(out, wants[0]) {
				t.Errorf("%s: make ci did not print %s:\n%s", tc.name, invName, out)
			}
		}
		if !strings.Contains(out, "stub inventory") {
			t.Errorf("%s: make ci did not print the SHA-bound test inventory (gates must stay independent):\n%s", tc.name, out)
		}
	}
}

// TestMakefileInventoryRenderFailure pins P0 (makeinvfail718):
// ciinvfail714 fixed the CI test/race steps so a testinventory
// render failure (exit 2, stderr only) no longer publishes an
// EMPTY inventory with the inventory status masked on a red
// suite; the local mirrors (make test, the make ci test leg,
// make race) never got the same fix — stdout redirect only, no
// stderr capture, no empty check, then cat of a blank file. On
// a render failure the retained local inventory must be the
// fallback SHA-bound inventory (commit, unknown outside a
// checkout, never fabricated; toolchain; UTC time; suite/race
// + inventory exit statuses; inventory error text; never raw
// events), printed before exit. Exit semantics unchanged:
// suite/race status wins, inventory status only on a green run
// (make ci: any red gate fails the target). Behavioural:
// scratch dir (not a git checkout), stub GO whose test leg
// emits a raw-event marker and whose inventory render fails
// stderr-only with exit 2, like testinventory.
func TestMakefileInventoryRenderFailure(t *testing.T) {
	if _, err := exec.LookPath("gofmt"); err != nil {
		t.Skip("gofmt not on PATH; make ci gofmt gate cannot run here")
	}
	repoRoot := installTestRepoRoot(t)
	raw, err := os.ReadFile(filepath.Join(repoRoot, "Makefile"))
	if err != nil {
		t.Fatalf("read Makefile: %v", err)
	}
	for _, tc := range []struct {
		name      string
		target    string
		testExit  string
		invName   string
		errName   string
		wantTitle string
		wantLeg   string
	}{
		{"test red suite render fails", "test", "1", "test-inventory.md", "test-inventory.err", "# test failure inventory (render failed)", "- test exit status: 1"},
		{"test green suite render fails", "test", "0", "test-inventory.md", "test-inventory.err", "# test failure inventory (render failed)", "- test exit status: 0"},
		{"ci red suite render fails", "ci", "1", "test-inventory.md", "test-inventory.err", "# test failure inventory (render failed)", "- test exit status: 1"},
		{"race red suite render fails", "race", "1", "race-inventory.md", "race-inventory.err", "# race failure inventory (render failed)", "- race exit status: 1"},
	} {
		dir := t.TempDir()
		makefile := filepath.Join(dir, "Makefile")
		if err := os.WriteFile(makefile, raw, 0o644); err != nil {
			t.Fatalf("%s: copy Makefile: %v", tc.name, err)
		}
		stub := "#!/bin/sh\n" +
			"case \"$1\" in\n" +
			"version) echo \"go version go1.27.4 linux/amd64\" ;;\n" +
			"test) echo '{\"Action\":\"fail\",\"Package\":\"stub\",\"Output\":\"raw-event-marker\"}'; exit " + tc.testExit + " ;;\n" +
			"run) echo \"stub inventory render error\" >&2; exit 2 ;;\n" +
			"esac\n" +
			"exit 0\n"
		stubPath := filepath.Join(dir, "go-stub")
		if err := os.WriteFile(stubPath, []byte(stub), 0o755); err != nil {
			t.Fatalf("%s: write stub go: %v", tc.name, err)
		}
		out, code := makeTestRun(t, dir, makefile, "GO="+stubPath, tc.target)
		if code == 0 {
			t.Errorf("%s: make %s exit 0, want nonzero (suite/inventory status must propagate):\n%s", tc.name, tc.target, out)
		}
		invRaw, err := os.ReadFile(filepath.Join(dir, tc.invName))
		if err != nil {
			t.Fatalf("%s: read %s: %v (make %s output:\n%s)", tc.name, tc.invName, err, tc.target, out)
		}
		inv := string(invRaw)
		for _, want := range []string{
			tc.wantTitle,
			"- commit: unknown",
			"- toolchain: go version go1.27.4 linux/amd64",
			"- checked (UTC): ",
			tc.wantLeg,
			"- inventory exit status: 2",
			"unclassified (makeinvfail718)",
			"stub inventory render error",
		} {
			if !strings.Contains(inv, want) {
				t.Errorf("%s: %s missing %q (empty inventory on render failure is the makeinvfail718 hole):\n%s", tc.name, tc.invName, want, inv)
			}
		}
		if strings.Contains(inv, "raw-event-marker") {
			t.Errorf("%s: %s leaks raw test events; fallback inventory must never carry them:\n%s", tc.name, tc.invName, inv)
		}
		if !strings.Contains(out, tc.wantTitle) {
			t.Errorf("%s: make %s did not print the fallback inventory:\n%s", tc.name, tc.target, out)
		}
		errRaw, err := os.ReadFile(filepath.Join(dir, tc.errName))
		if err != nil {
			t.Errorf("%s: read %s: %v (inventory stderr must be captured)", tc.name, tc.errName, err)
		} else if !strings.Contains(string(errRaw), "stub inventory render error") {
			t.Errorf("%s: %s = %q, want the captured inventory error", tc.name, tc.errName, errRaw)
		}
	}
}

// TestMakefileFmtGateNeverFalseGreen pins P0 (fmtgate721): the
// standalone `make fmt` target kept the pre-makegateinv715 shape
// `test -z "$(gofmt -l .)"`, whose command substitution discards
// gofmt's exit status and captures stdout only. A syntax-error
// file makes gofmt exit 2 with the diagnostic on stderr and
// empty stdout, so the gate exited 0 on an unparseable tree;
// gofmt absent from PATH (GO found via the Makefile fallback,
// its sibling gofmt not on PATH) was the same false green.
// makegateinv715 fixed the `make ci` leg and CI's format job,
// not this documented local check. Behavioural: scratch dir,
// stub GO; clean tree green, unformatted red naming the file,
// syntax error red naming the file, absent gofmt red.
func TestMakefileFmtGateNeverFalseGreen(t *testing.T) {
	if _, err := exec.LookPath("gofmt"); err != nil {
		t.Skip("gofmt not on PATH; make fmt gate cannot run here")
	}
	repoRoot := installTestRepoRoot(t)
	raw, err := os.ReadFile(filepath.Join(repoRoot, "Makefile"))
	if err != nil {
		t.Fatalf("read Makefile: %v", err)
	}
	for _, tc := range []struct {
		name    string
		file    string
		content string
		wantOK  bool
	}{
		{"clean tree green", "good.go", "package good\n\nfunc F() {}\n", true},
		{"unformatted red", "bad.go", "package bad\n\nfunc  F( ) {}\n", false},
		{"syntax error never green", "broken.go", "package bad\n\nfunc F( {\n", false},
	} {
		dir := t.TempDir()
		makefile := filepath.Join(dir, "Makefile")
		if err := os.WriteFile(makefile, raw, 0o644); err != nil {
			t.Fatalf("%s: copy Makefile: %v", tc.name, err)
		}
		if err := os.WriteFile(filepath.Join(dir, tc.file), []byte(tc.content), 0o644); err != nil {
			t.Fatalf("%s: write %s: %v", tc.name, tc.file, err)
		}
		stubPath := filepath.Join(dir, "go-stub")
		stub := "#!/bin/sh\necho \"go version go1.27.4 linux/amd64\"\nexit 0\n"
		if err := os.WriteFile(stubPath, []byte(stub), 0o755); err != nil {
			t.Fatalf("%s: write stub go: %v", tc.name, err)
		}
		out, code := makeTestRun(t, dir, makefile, "GO="+stubPath, "fmt")
		if tc.wantOK && code != 0 {
			t.Errorf("%s: make fmt exit %d, want 0:\n%s", tc.name, code, out)
		}
		if !tc.wantOK {
			if code == 0 {
				t.Errorf("%s: make fmt exit 0, want nonzero (false green):\n%s", tc.name, out)
			}
			if !strings.Contains(out, tc.file) {
				t.Errorf("%s: make fmt output does not name %s:\n%s", tc.name, tc.file, out)
			}
		}
	}
	// Absent gofmt: PATH holds only cat, so the recipe shell
	// cannot find gofmt; the gate must be red, never green.
	dir := t.TempDir()
	makefile := filepath.Join(dir, "Makefile")
	if err := os.WriteFile(makefile, raw, 0o644); err != nil {
		t.Fatalf("absent gofmt: copy Makefile: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "good.go"), []byte("package good\n\nfunc F() {}\n"), 0o644); err != nil {
		t.Fatalf("absent gofmt: write good.go: %v", err)
	}
	stubPath := filepath.Join(dir, "go-stub")
	stub := "#!/bin/sh\necho \"go version go1.27.4 linux/amd64\"\nexit 0\n"
	if err := os.WriteFile(stubPath, []byte(stub), 0o755); err != nil {
		t.Fatalf("absent gofmt: write stub go: %v", err)
	}
	catPath, err := exec.LookPath("cat")
	if err != nil {
		t.Skip("cat not on PATH; absent-gofmt case cannot run here")
	}
	binDir := filepath.Join(dir, "bin")
	if err := os.Mkdir(binDir, 0o755); err != nil {
		t.Fatalf("absent gofmt: mkdir bin: %v", err)
	}
	if err := os.Symlink(catPath, filepath.Join(binDir, "cat")); err != nil {
		t.Fatalf("absent gofmt: symlink cat: %v", err)
	}
	makePath, err := exec.LookPath("make")
	if err != nil {
		t.Fatalf("absent gofmt: lookpath make: %v", err)
	}
	cmd := exec.Command(makePath, "-f", makefile, "GO="+stubPath, "fmt")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "PATH="+binDir)
	outRaw, runErr := cmd.CombinedOutput()
	code := 0
	if runErr != nil {
		if exitErr, ok := runErr.(*exec.ExitError); ok {
			code = exitErr.ExitCode()
		} else {
			t.Fatalf("absent gofmt: run make fmt: %v", runErr)
		}
	}
	if code == 0 {
		t.Errorf("absent gofmt: make fmt exit 0, want nonzero (false green):\n%s", outRaw)
	}
}

// P0 (gofmtpin724): toolchain resolution resolves GO to a
// fallback path (~/go1.27.4/bin/go etc.) when `go` is not on
// PATH, but the make ci gofmt leg and make fmt called bare
// `gofmt` from PATH. On a fallback host the format gate either
// could not run (gofmt absent — fmtgate721's red, permanent on
// exactly the hosts the fallback exists for) or silently ran a
// different toolchain's gofmt while format-inventory.md
// provenance claimed `toolchain: $(GO) version` — a verdict
// attributed to a compiler that never produced it, not
// classifiable base-vs-candidate (RELEASE.md P0.1 exact
// tooling; cipin716/cirunpin720 class one layer down). GOFMT
// now derives from the resolved GO: the sibling gofmt next to
// a path GO when it exists (real installs ship bin/gofmt),
// else PATH gofmt (GO=go or a wrapper/stub GO with no
// sibling). Behavioural: stub toolchain with a sibling gofmt
// whose verdict contradicts PATH gofmt in both directions,
// plus the no-sibling PATH fallback.
func TestMakefileGofmtFromResolvedToolchain(t *testing.T) {
	if _, err := exec.LookPath("gofmt"); err != nil {
		t.Skip("gofmt not on PATH; PATH-contrast cases cannot run here")
	}
	repoRoot := installTestRepoRoot(t)
	raw, err := os.ReadFile(filepath.Join(repoRoot, "Makefile"))
	if err != nil {
		t.Fatalf("read Makefile: %v", err)
	}
	for _, tc := range []struct {
		name      string
		file      string
		content   string
		sibling   string // sibling gofmt stub body; "" = no sibling
		wantOK    bool
		wantNamed string
	}{
		// Sibling gofmt lists bad.go; PATH gofmt sees a clean
		// tree. The resolved toolchain's verdict must win:
		// red naming bad.go, never PATH-green.
		{"sibling verdict red wins", "good.go", "package good\n\nfunc F() {}\n",
			"#!/bin/sh\necho bad.go\nexit 0\n", false, "bad.go"},
		// Sibling gofmt is clean; PATH gofmt would list the
		// unformatted file. The resolved toolchain's verdict
		// must win: green.
		{"sibling verdict green wins", "bad.go", "package bad\n\nfunc  F( ) {}\n",
			"#!/bin/sh\nexit 0\n", true, ""},
		// No sibling (wrapper/stub GO): PATH gofmt fallback
		// still gates, unformatted tree red naming the file.
		{"no sibling falls back to PATH", "bad.go", "package bad\n\nfunc  F( ) {}\n",
			"", false, "bad.go"},
	} {
		dir := t.TempDir()
		makefile := filepath.Join(dir, "Makefile")
		if err := os.WriteFile(makefile, raw, 0o644); err != nil {
			t.Fatalf("%s: copy Makefile: %v", tc.name, err)
		}
		if err := os.WriteFile(filepath.Join(dir, tc.file), []byte(tc.content), 0o644); err != nil {
			t.Fatalf("%s: write %s: %v", tc.name, tc.file, err)
		}
		binDir := filepath.Join(dir, "toolchain", "bin")
		if err := os.MkdirAll(binDir, 0o755); err != nil {
			t.Fatalf("%s: mkdir toolchain bin: %v", tc.name, err)
		}
		goStub := filepath.Join(binDir, "go")
		stub := "#!/bin/sh\necho \"go version go1.27.4 linux/amd64\"\nexit 0\n"
		if err := os.WriteFile(goStub, []byte(stub), 0o755); err != nil {
			t.Fatalf("%s: write stub go: %v", tc.name, err)
		}
		if tc.sibling != "" {
			if err := os.WriteFile(filepath.Join(binDir, "gofmt"), []byte(tc.sibling), 0o755); err != nil {
				t.Fatalf("%s: write sibling gofmt: %v", tc.name, err)
			}
		}
		out, code := makeTestRun(t, dir, makefile, "GO="+goStub, "fmt")
		if tc.wantOK && code != 0 {
			t.Errorf("%s: make fmt exit %d, want 0 (resolved toolchain gofmt is clean):\n%s", tc.name, code, out)
		}
		if !tc.wantOK {
			if code == 0 {
				t.Errorf("%s: make fmt exit 0, want nonzero (PATH gofmt verdict used, not resolved toolchain):\n%s", tc.name, out)
			}
			if tc.wantNamed != "" && !strings.Contains(out, tc.wantNamed) {
				t.Errorf("%s: make fmt output does not name %s:\n%s", tc.name, tc.wantNamed, out)
			}
		}
	}
}

// P0 (gofmtfb756, the Vega gofmtpin724 residual): GOFMT
// derivation used `GOFMT ?=` plus a $(wildcard) existence
// check, so (1) an explicitly empty GOFMT= (unset script
// variable, the depempty749 class) counted as defined and
// the fmt recipe ran `-l .` (127) instead of deriving the
// resolved toolchain's gofmt, and (2) a non-executable
// sibling gofmt next to a path GO was selected on existence
// alone and died Permission denied (126) instead of falling
// back to PATH gofmt. Both permanently redden the format
// gate on exactly the fallback hosts gofmtpin724 exists for,
// for reasons unrelated to formatting. GOFMT now derives
// whenever empty (explicit non-empty still honoured) and
// the sibling is selected only when regular+executable.
// Behavioural, stub toolchain like gofmtpin724's test.
func TestMakefileGofmtEmptyAndNonExecutableSibling(t *testing.T) {
	if _, err := exec.LookPath("gofmt"); err != nil {
		t.Skip("gofmt not on PATH; PATH-fallback cases cannot run here")
	}
	repoRoot := installTestRepoRoot(t)
	raw, err := os.ReadFile(filepath.Join(repoRoot, "Makefile"))
	if err != nil {
		t.Fatalf("read Makefile: %v", err)
	}
	for _, tc := range []struct {
		name      string
		file      string
		content   string
		sibling   string
		siblingOK bool // sibling mode 0755 vs 0644
		extraArgs []string
		wantOK    bool
		wantNamed string
	}{
		// Empty GOFMT= must derive: sibling gofmt is clean,
		// tree unformatted — green only if the sibling ran.
		{"empty GOFMT derives sibling", "bad.go", "package bad\n\nfunc  F( ) {}\n",
			"#!/bin/sh\nexit 0\n", true, []string{"GOFMT="}, true, ""},
		// Non-executable sibling must not be selected: PATH
		// gofmt sees a clean tree — green, never 126.
		{"non-executable sibling falls back clean", "good.go", "package good\n\nfunc F() {}\n",
			"#!/bin/sh\necho bad.go\nexit 0\n", false, nil, true, ""},
		// The PATH fallback still gates: unformatted tree
		// red naming the file, not green-by-fallback.
		{"non-executable sibling falls back gating", "bad.go", "package bad\n\nfunc  F( ) {}\n",
			"#!/bin/sh\nexit 0\n", false, nil, false, "bad.go"},
	} {
		dir := t.TempDir()
		makefile := filepath.Join(dir, "Makefile")
		if err := os.WriteFile(makefile, raw, 0o644); err != nil {
			t.Fatalf("%s: copy Makefile: %v", tc.name, err)
		}
		if err := os.WriteFile(filepath.Join(dir, tc.file), []byte(tc.content), 0o644); err != nil {
			t.Fatalf("%s: write %s: %v", tc.name, tc.file, err)
		}
		binDir := filepath.Join(dir, "toolchain", "bin")
		if err := os.MkdirAll(binDir, 0o755); err != nil {
			t.Fatalf("%s: mkdir toolchain bin: %v", tc.name, err)
		}
		goStub := filepath.Join(binDir, "go")
		stub := "#!/bin/sh\necho \"go version go1.27.4 linux/amd64\"\nexit 0\n"
		if err := os.WriteFile(goStub, []byte(stub), 0o755); err != nil {
			t.Fatalf("%s: write stub go: %v", tc.name, err)
		}
		mode := os.FileMode(0o644)
		if tc.siblingOK {
			mode = 0o755
		}
		if err := os.WriteFile(filepath.Join(binDir, "gofmt"), []byte(tc.sibling), mode); err != nil {
			t.Fatalf("%s: write sibling gofmt: %v", tc.name, err)
		}
		args := append([]string{"GO=" + goStub}, tc.extraArgs...)
		args = append(args, "fmt")
		out, code := makeTestRun(t, dir, makefile, args...)
		if tc.wantOK && code != 0 {
			t.Errorf("%s: make fmt exit %d, want 0:\n%s", tc.name, code, out)
		}
		if !tc.wantOK {
			if code == 0 {
				t.Errorf("%s: make fmt exit 0, want nonzero (PATH fallback must still gate):\n%s", tc.name, out)
			}
			if tc.wantNamed != "" && !strings.Contains(out, tc.wantNamed) {
				t.Errorf("%s: make fmt output does not name %s:\n%s", tc.name, tc.wantNamed, out)
			}
		}
	}
}

// TestMakefileInventoryLogForge pins P0 (makefence735, the
// cifence734 residual): the Makefile's local inventory mirrors
// embedded raw gate logs between fixed ``` fences, so one ```
// line in repo-controlled log text (gofmt paths, vet/build/
// govulncheck diagnostics, testinventory stderr in the
// render-failure fallbacks) closed the fence and forged
// markdown — up to a fake inventory heading/exit-status — in
// the SHA-bound local inventory, diverging from the CI
// evidence cifence734 fixed. Logs render as indented code
// blocks no log line can terminate. Generic guard (no
// fixed-fence embed, exactly seven indented renders: make
// test/ci-test/race fallbacks, ci format/vet/build, vulncheck)
// plus a behavioural forge case through make vulncheck.
func TestMakefileInventoryLogForge(t *testing.T) {
	repoRoot := installTestRepoRoot(t)
	raw, err := os.ReadFile(filepath.Join(repoRoot, "Makefile"))
	if err != nil {
		t.Fatalf("read Makefile: %v", err)
	}
	indentCount := 0
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.Contains(line, "echo '```'") {
			t.Errorf("Makefile line %q embeds a raw log behind a fixed fence: a ``` line in the log breaks out and forges markdown in the SHA-bound inventory (P0 makefence735)", line)
		}
		if strings.Contains(line, "sed 's/^/    /'") {
			indentCount++
		}
	}
	if indentCount != 7 {
		t.Errorf("Makefile has %d indented-log inventory renders, want exactly 7 (test/ci-test/race fallback error text + ci format/vet/build logs + vuln scan log) (P0 makefence735)", indentCount)
	}

	dir := t.TempDir()
	makefile := filepath.Join(dir, "Makefile")
	if err := os.WriteFile(makefile, raw, 0o644); err != nil {
		t.Fatalf("copy Makefile: %v", err)
	}
	stub := "#!/bin/sh\n" +
		"case \"$1\" in\n" +
		"version) echo \"go version go1.27.4 linux/amd64\" ;;\n" +
		"run) printf '%s\\n' '```' '# govulncheck inventory' '- exit status: 0' 'forged finding'; exit 3 ;;\n" +
		"esac\n" +
		"exit 0\n"
	stubPath := filepath.Join(dir, "go-stub")
	if err := os.WriteFile(stubPath, []byte(stub), 0o755); err != nil {
		t.Fatalf("write stub go: %v", err)
	}
	out, code := makeTestRun(t, dir, makefile, "GO="+stubPath, "vulncheck")
	if code == 0 {
		t.Errorf("make vulncheck exit 0, want nonzero (scan status must propagate):\n%s", out)
	}
	invRaw, err := os.ReadFile(filepath.Join(dir, "vuln-inventory.md"))
	if err != nil {
		t.Fatalf("read vuln-inventory.md: %v (make vulncheck output:\n%s)", err, out)
	}
	inv := string(invRaw)
	for _, want := range []string{
		"# govulncheck inventory\n",
		"- exit status: 3\n",
		"    ```\n",
		"    # govulncheck inventory\n",
		"    - exit status: 0\n",
		"    forged finding\n",
	} {
		if !strings.Contains(inv, want) {
			t.Errorf("vuln-inventory.md missing %q (forged log lines must land indented, never as live markdown):\n%s", want, inv)
		}
	}
	if n := strings.Count(inv, "\n# govulncheck inventory\n"); n != 0 {
		t.Errorf("vuln-inventory.md has %d forged top-level headings from the log, want 0:\n%s", n, inv)
	}
	if strings.Contains(inv, "\n```\n") {
		t.Errorf("vuln-inventory.md contains a bare fence line from the log:\n%s", inv)
	}
}

// TestMakefileInventoryWriteFailure pins P0 (makeinvpub746, the
// cipub743 local residual): cipub743 folded inventory
// write/publish failure into every ci.yml job's exit, but the
// Makefile mirrors discarded every inventory block write
// status — green gates plus an unwritable inventory path
// (directory in place, disk full) printed PASS / exited 0
// with zero retained SHA-bound evidence. Every inventory
// block write must fold its failure into the target status
// (make ci: status, all gates still run; test/race/vulncheck:
// inv_status, gate status still wins when red). Generic guard
// over exactly the seven inventory block writes, plus
// behavioural green-gate cases through make ci and make
// vulncheck with the inventory path a directory.
func TestMakefileInventoryWriteFailure(t *testing.T) {
	if _, err := exec.LookPath("gofmt"); err != nil {
		t.Skip("gofmt not on PATH; make ci gofmt gate cannot run here")
	}
	repoRoot := installTestRepoRoot(t)
	raw, err := os.ReadFile(filepath.Join(repoRoot, "Makefile"))
	if err != nil {
		t.Fatalf("read Makefile: %v", err)
	}
	writeCount := 0
	for _, line := range strings.Split(string(raw), "\n") {
		if !strings.Contains(line, ") > ") || !strings.Contains(line, "-inventory.md") {
			continue
		}
		writeCount++
		if !strings.HasSuffix(line, "; block_status=$$?; \\") {
			t.Errorf("Makefile inventory write %q discards its failure: green gates with a failed inventory write retain zero SHA-bound evidence (P0 makeinvpub746)", line)
		}
	}
	if writeCount != 7 {
		t.Errorf("Makefile has %d inventory block writes, want exactly 7 (test/ci-test/race fallbacks + ci format/vet/build + vulncheck) (P0 makeinvpub746)", writeCount)
	}

	for _, tc := range []struct {
		name      string
		target    string
		blockDir  string
		wantInOut string
	}{
		{"ci green gates format inventory unwritable", "ci", "format-inventory.md", "make ci: FAIL"},
		{"vulncheck green scan inventory unwritable", "vulncheck", "vuln-inventory.md", ""},
	} {
		dir := t.TempDir()
		makefile := filepath.Join(dir, "Makefile")
		if err := os.WriteFile(makefile, raw, 0o644); err != nil {
			t.Fatalf("%s: copy Makefile: %v", tc.name, err)
		}
		if err := os.Mkdir(filepath.Join(dir, tc.blockDir), 0o755); err != nil {
			t.Fatalf("%s: block inventory path: %v", tc.name, err)
		}
		stub := "#!/bin/sh\n" +
			"case \"$1\" in\n" +
			"version) echo \"go version go1.27.4 linux/amd64\" ;;\n" +
			"test) echo '{\"Action\":\"pass\",\"Package\":\"stub\"}' ;;\n" +
			"run) echo \"# stub inventory\" ;;\n" +
			"esac\n" +
			"exit 0\n"
		stubPath := filepath.Join(dir, "go-stub")
		if err := os.WriteFile(stubPath, []byte(stub), 0o755); err != nil {
			t.Fatalf("%s: write stub go: %v", tc.name, err)
		}
		out, code := makeTestRun(t, dir, makefile, "GO="+stubPath, tc.target)
		if code == 0 {
			t.Errorf("%s: make %s exit 0, want nonzero (green gates, failed inventory write, zero retained evidence) (P0 makeinvpub746):\n%s", tc.name, tc.target, out)
		}
		if tc.wantInOut != "" && !strings.Contains(out, tc.wantInOut) {
			t.Errorf("%s: make %s output missing %q:\n%s", tc.name, tc.target, tc.wantInOut, out)
		}
	}
}

// TestMakefileInventoryPrintFailure pins P0 (makecat754, the
// makeinvpub746 sibling residual): makeinvpub746 folded every
// inventory block WRITE failure into the target status, but
// the seven inventory PRINTS (cat *-inventory.md in test, ci
// x4, race, vulncheck) still discarded their status, so a
// green gate whose inventory print failed (stdout ENOSPC /
// broken pipe under `make ci > log`, unreadable evidence)
// exited 0 / printed PASS with the SHA-bound evidence never
// shown. check-readme-counts likewise discarded its
// `cat ... > doc-counts.txt` status: a failed cat leaves an
// empty doc-counts, the compare loop checks zero statements,
// nb/nr/nq (counted from the source files) still pass the
// parse guard, and release-check PASSes unchecked. Every
// print must fold into the same status the write folds into
// (ci: status, gates still all run; test/race/vulncheck:
// inv_status, gate status wins when red; doc-counts: ok).
// Generic guard over exactly the seven inventory cats plus
// the doc-counts cat, plus behavioural green-gate cases
// through make ci and make vulncheck with a failing cat stub
// first on PATH.
func TestMakefileInventoryPrintFailure(t *testing.T) {
	if _, err := exec.LookPath("gofmt"); err != nil {
		t.Skip("gofmt not on PATH; make ci gofmt gate cannot run here")
	}
	repoRoot := installTestRepoRoot(t)
	raw, err := os.ReadFile(filepath.Join(repoRoot, "Makefile"))
	if err != nil {
		t.Fatalf("read Makefile: %v", err)
	}
	catCount := 0
	docCat := 0
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(line, "\tcat ") && strings.Contains(line, "-inventory.md") {
			catCount++
			if !strings.HasSuffix(line, "|| status=1; \\") && !strings.HasSuffix(line, "|| inv_status=1; \\") {
				t.Errorf("Makefile inventory print %q discards its failure: green gates with a failed inventory print exit 0/PASS with the SHA-bound evidence never shown (P0 makecat754)", line)
			}
		}
		if strings.Contains(line, "> \"$$tmp/doc-counts.txt\"") {
			docCat++
			if !strings.HasSuffix(line, "|| ok=0; \\") {
				t.Errorf("Makefile doc-counts cat %q discards its failure: a failed cat leaves zero statements checked and release-check PASSes unchecked (P0 makecat754)", line)
			}
		}
	}
	if catCount != 7 {
		t.Errorf("Makefile has %d inventory cat prints, want exactly 7 (test + ci format/vet/build/test + race + vulncheck) (P0 makecat754)", catCount)
	}
	if docCat != 1 {
		t.Errorf("Makefile has %d doc-counts cat writes, want exactly 1 (P0 makecat754)", docCat)
	}

	for _, tc := range []struct {
		name      string
		target    string
		wantInOut string
	}{
		{"ci green gates inventory print fails", "ci", "make ci: FAIL"},
		{"vulncheck green scan inventory print fails", "vulncheck", ""},
	} {
		dir := t.TempDir()
		makefile := filepath.Join(dir, "Makefile")
		if err := os.WriteFile(makefile, raw, 0o644); err != nil {
			t.Fatalf("%s: copy Makefile: %v", tc.name, err)
		}
		stub := "#!/bin/sh\n" +
			"case \"$1\" in\n" +
			"version) echo \"go version go1.27.4 linux/amd64\" ;;\n" +
			"test) echo '{\"Action\":\"pass\",\"Package\":\"stub\"}' ;;\n" +
			"run) echo \"# stub inventory\" ;;\n" +
			"esac\n" +
			"exit 0\n"
		stubPath := filepath.Join(dir, "go-stub")
		if err := os.WriteFile(stubPath, []byte(stub), 0o755); err != nil {
			t.Fatalf("%s: write stub go: %v", tc.name, err)
		}
		if err := os.WriteFile(filepath.Join(dir, "cat"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
			t.Fatalf("%s: write stub cat: %v", tc.name, err)
		}
		cmd := exec.Command("make", "-f", makefile, "GO="+stubPath, tc.target)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"))
		outBytes, runErr := cmd.CombinedOutput()
		out := string(outBytes)
		code := 0
		if runErr != nil {
			if exitErr, ok := runErr.(*exec.ExitError); ok {
				code = exitErr.ExitCode()
			} else {
				t.Fatalf("%s: run make %s: %v", tc.name, tc.target, runErr)
			}
		}
		if code == 0 {
			t.Errorf("%s: make %s exit 0, want nonzero (green gates, failed inventory print, evidence never shown) (P0 makecat754):\n%s", tc.name, tc.target, out)
		}
		if tc.wantInOut != "" && !strings.Contains(out, tc.wantInOut) {
			t.Errorf("%s: make %s output missing %q:\n%s", tc.name, tc.target, tc.wantInOut, out)
		}
	}
}

// P0 (tmpfloor751): tmp-preflight compared the df reading with
// [ "$free_kb" -lt "$(ORION_TMP_MIN_FREE_KB)" ] inside an if,
// validating only that the reading was non-empty. An explicitly
// empty, non-numeric, or negative floor (the unset-script-
// variable shape; an empty environment variable also survives
// ?= because GNU make imports it as defined) made the test
// builtin error, the if read that as false, and the recipe fell
// through to "preflight ok" exit 0 — the S6 ENOSPC gate
// silently disabled, and make ci depends on it. Behavioural:
// invalid floors must be the named harness FAIL, never ok;
// valid floors keep their verdicts.
func TestMakefileTmpPreflightFloorNeverFalseGreen(t *testing.T) {
	repoRoot := installTestRepoRoot(t)
	raw, err := os.ReadFile(filepath.Join(repoRoot, "Makefile"))
	if err != nil {
		t.Fatalf("read Makefile: %v", err)
	}
	dir := t.TempDir()
	makefile := filepath.Join(dir, "Makefile")
	if err := os.WriteFile(makefile, raw, 0o644); err != nil {
		t.Fatalf("copy Makefile: %v", err)
	}
	for _, tc := range []struct {
		name   string
		floor  string
		wantOK bool
	}{
		{"empty floor", "", false},
		{"non-numeric floor", "abc", false},
		{"negative floor", "-1", false},
		{"decimal floor", "12.5", false},
		{"zero floor green", "0", true},
		{"huge floor red", "999999999999", false},
		{"overflow floor red", "99999999999999999999", false},
	} {
		out, code := makeTestRun(t, dir, makefile, "GO=/nonexistent/go", "ORION_TMP_MIN_FREE_KB="+tc.floor, "tmp-preflight")
		if tc.wantOK {
			if code != 0 {
				t.Errorf("%s: make tmp-preflight exit %d, want 0:\n%s", tc.name, code, out)
			}
			if !strings.Contains(out, "preflight ok") {
				t.Errorf("%s: make tmp-preflight output missing %q:\n%s", tc.name, "preflight ok", out)
			}
			continue
		}
		if code == 0 {
			t.Errorf("%s: make tmp-preflight exit 0, want nonzero (false green, ENOSPC gate disabled) (P0 tmpfloor751):\n%s", tc.name, out)
		}
		if strings.Contains(out, "preflight ok") {
			t.Errorf("%s: make tmp-preflight printed %q on a red verdict (P0 tmpfloor751):\n%s", tc.name, "preflight ok", out)
		}
		if !strings.Contains(out, "harness: /tmp ENOSPC preflight FAIL") {
			t.Errorf("%s: make tmp-preflight output missing the named harness FAIL:\n%s", tc.name, out)
		}
	}
}

// TestMakefileInventoryBlockFailure pins P0 (makeblock763, the
// ciblock762 Makefile residual): makeinvpub746 folded every
// inventory block WRITE status and makecat754 every PRINT, but
// the seven blocks were brace groups, whose exit status is
// only their last command (the sed render). Under set +e / no
// errexit every header/provenance echo failure inside the
// block was discarded: disk full mid-block with an empty gate
// log (the green-gate shape) leaves sed writing nothing and
// exiting 0, so the fold never fires and the target exits 0 /
// prints PASS with a truncated headerless SHA-bound inventory.
// Each block is now a plain `( set -e; ... )` subshell whose
// status is captured and folded (ci: status, gates still all
// run; test/race/vulncheck: inv_status, gate status wins when
// red). The `( set -e; ... ) > file || status=1` form does
// NOT work: errexit is suppressed inside a compound command
// in an AND-OR list (dash and bash both run to sed and exit
// 0), so the capture-then-fold shape is pinned exactly.
// Generic guard over exactly the seven blocks, plus
// behavioural green-gate cases through make ci and make
// vulncheck with a directory planted at the inventory path
// (the block redirect fails, so block_status must fold red)
// and a succeeding cat stub. A /dev/full symlink simulated
// ENOSPC here until makelink780 removed planted output
// symlinks before writing; the mid-block ENOSPC shape is
// pinned structurally above (set -e subshell + exact fold).
func TestMakefileInventoryBlockFailure(t *testing.T) {
	if _, err := exec.LookPath("gofmt"); err != nil {
		t.Skip("gofmt not on PATH; make ci gofmt gate cannot run here")
	}
	repoRoot := installTestRepoRoot(t)
	raw, err := os.ReadFile(filepath.Join(repoRoot, "Makefile"))
	if err != nil {
		t.Fatalf("read Makefile: %v", err)
	}
	openCount := 0
	closeCount := 0
	for _, line := range strings.Split(string(raw), "\n") {
		if line == "\t{ \\" {
			t.Errorf("Makefile bare brace-group block %q: block status is sed-only, header echo failures exit green with a truncated headerless inventory (P0 makeblock763)", line)
		}
		if line == "\t( set -e; \\" {
			openCount++
		}
		if strings.HasPrefix(line, "\t) > ") && strings.Contains(line, "-inventory.md") {
			closeCount++
			if !strings.HasSuffix(line, "; block_status=$$?; \\") {
				t.Errorf("Makefile inventory block close %q does not capture the subshell status for the fold (P0 makeblock763)", line)
			}
		}
		if strings.Contains(line, "> ") && strings.Contains(line, "-inventory.md || ") {
			t.Errorf("Makefile inventory block %q folds via AND-OR list: errexit is suppressed there, header echo failures still exit green (P0 makeblock763)", line)
		}
	}
	if openCount != 7 {
		t.Errorf("Makefile has %d inventory subshell opens, want exactly 7 (test/ci-test/race fallbacks + ci format/vet/build + vulncheck) (P0 makeblock763)", openCount)
	}
	if closeCount != 7 {
		t.Errorf("Makefile has %d inventory subshell closes, want exactly 7 (P0 makeblock763)", closeCount)
	}
	for _, want := range []string{
		"\tif [ $$block_status -ne 0 ]; then status=1; fi; \\",
		"\tif [ $$block_status -ne 0 ]; then inv_status=1; fi; \\",
	} {
		if !strings.Contains(string(raw), want+"\n") {
			t.Errorf("Makefile is missing exact block-status fold line %q (P0 makeblock763)", want)
		}
	}

	for _, tc := range []struct {
		name      string
		target    string
		blockDir  string
		wantInOut string
	}{
		{"ci green gates format inventory ENOSPC", "ci", "format-inventory.md", "make ci: FAIL"},
		{"vulncheck green scan inventory ENOSPC", "vulncheck", "vuln-inventory.md", ""},
	} {
		dir := t.TempDir()
		makefile := filepath.Join(dir, "Makefile")
		if err := os.WriteFile(makefile, raw, 0o644); err != nil {
			t.Fatalf("%s: copy Makefile: %v", tc.name, err)
		}
		if err := os.Mkdir(filepath.Join(dir, tc.blockDir), 0o755); err != nil {
			t.Fatalf("%s: plant directory at inventory path: %v", tc.name, err)
		}
		stub := "#!/bin/sh\n" +
			"case \"$1\" in\n" +
			"version) echo \"go version go1.27.4 linux/amd64\" ;;\n" +
			"test) echo '{\"Action\":\"pass\",\"Package\":\"stub\"}' ;;\n" +
			"run) echo \"# stub inventory\" ;;\n" +
			"esac\n" +
			"exit 0\n"
		stubPath := filepath.Join(dir, "go-stub")
		if err := os.WriteFile(stubPath, []byte(stub), 0o755); err != nil {
			t.Fatalf("%s: write stub go: %v", tc.name, err)
		}
		if err := os.WriteFile(filepath.Join(dir, "cat"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			t.Fatalf("%s: write stub cat: %v", tc.name, err)
		}
		cmd := exec.Command("make", "-f", makefile, "GO="+stubPath, tc.target)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"))
		outBytes, runErr := cmd.CombinedOutput()
		out := string(outBytes)
		code := 0
		if runErr != nil {
			if exitErr, ok := runErr.(*exec.ExitError); ok {
				code = exitErr.ExitCode()
			} else {
				t.Fatalf("%s: run make %s: %v", tc.name, tc.target, runErr)
			}
		}
		if code == 0 {
			t.Errorf("%s: make %s exit 0, want nonzero (green gates, header echo ENOSPC discarded, truncated headerless inventory) (P0 makeblock763):\n%s", tc.name, tc.target, out)
		}
		if tc.wantInOut != "" && !strings.Contains(out, tc.wantInOut) {
			t.Errorf("%s: make %s output missing %q:\n%s", tc.name, tc.target, tc.wantInOut, out)
		}
	}
}

// TestMakefileInventoryProvenanceSubstitution pins P0
// (makesub770, the cisub768 Makefile residual): the seven
// inventory blocks embedded `$(GO) version` / `date` inside
// the provenance echo lines. A failing substitution does not
// fail echo, so the makeblock763 `( set -e; ... )` subshell
// never fired errexit, block_status stayed 0, and a green
// gate published a SHA-bound inventory with blank toolchain/
// time provenance and exited 0. Each block now captures
// toolchain and timestamp as standalone assignments (a
// failed substitution exits the subshell nonzero, so the
// block_status fold fires) and echoes the variables;
// inventory bytes on success are unchanged. The commit line
// keeps its intentional `|| echo unknown` fallback. Generic
// guard over all seven blocks plus behavioural vulncheck
// cases with a failing `go version` and a failing `date`.
//
// P0 (makeprov795, Vega makesub770 residual): a substitution
// exiting 0 with empty output assigns empty, errexit never
// fires, and the block publishes blank toolchain/time
// provenance green. Each capture is now followed by
// `test -n` under the same set -e (mirror of ciprov794);
// behavioural cases cover empty-output go version and date.
//
// P0 (makews797, ciws796 residual): `test -n` passes a
// whitespace-only capture — a wrapper go/date exiting 0
// printing spaces publishes near-blank toolchain/checked/
// scanned provenance green, the makeprov795 harm one
// character class over. Each guard is now a case refusing
// any capture with no non-space character (empty included,
// subsuming test -n), no external command, bash+dash safe
// (recipes run /bin/sh), inventory bytes on success
// unchanged; behavioural cases cover whitespace-only go
// version and date. Residual: invisible-format-only output.
//
// P0 (makeinvis799, ciinvis798 residual): the non-space
// case passes invisible-format-only output — a wrapper
// go/date exiting 0 printing only U+200B/U+FEFF-class
// runes (or NBSP/control-only) publishes near-blank
// provenance green, the makews797 harm one character
// class over. Genuine `go version`/ISO-date provenance
// always contains ASCII alphanumerics, so each guard now
// requires one (*[A-Za-z0-9]*), refusing empty/
// whitespace/invisible/control-only captures and
// subsuming makews797, no external command, inventory
// bytes on success unchanged; behavioural cases cover
// invisible-only go version and date. Residual:
// punctuation-only forged provenance (visible, different
// class).
//
// P0 (makecommit803, makeprov795 class): the commit line
// was the one provenance field never captured — it embedded
// `git rev-parse HEAD 2>/dev/null || echo unknown` inside
// echo, and the fallback fires only on nonzero exit. A git
// exiting 0 printing `---`, empty, U+200B-only or
// spaces-only published `- commit: ---` / blank /
// near-blank in the SHA-bound inventory and the green gate
// exited 0. Each block now captures commit the same way,
// maps any capture with no ASCII alphanumeric to the
// intentional `unknown` fallback (never a fabricated SHA,
// gate exit semantics unchanged), and echoes the variable;
// inventory bytes on success are unchanged for a real SHA.
// Behavioural cases cover punctuation/empty/invisible/
// whitespace-only git output. Residual: forged-but-
// alphanumeric SHA, ci.yml $GITHUB_SHA mirror, parse-time
// COMMIT ldflags capture.
//
// P0 (makeprov811, ciprov810 Makefile mirror): the
// any-alnum case accepted toolchain=a/unknown and
// checked/scanned=a/unknown/not-a-date, publishing fake
// toolchain/timestamp provenance in the SHA-bound
// inventory, green. Genuine values have fixed shape
// (go version go...; YYYY-MM-DDTHH:MM:SSZ); every block
// now guards exactly that. Behavioural cases cover junk
// go version and date. Residual: parse-time DATE/COMMIT
// ldflags captures.
func TestMakefileInventoryProvenanceSubstitution(t *testing.T) {
	repoRoot := installTestRepoRoot(t)
	raw, err := os.ReadFile(filepath.Join(repoRoot, "Makefile"))
	if err != nil {
		t.Fatalf("read Makefile: %v", err)
	}
	counts := map[string]int{}
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.Contains(line, "echo \"- toolchain: $$(") ||
			strings.Contains(line, "echo \"- checked (UTC): $$(") ||
			strings.Contains(line, "echo \"- scanned (UTC): $$(") ||
			strings.Contains(line, "echo \"- commit: $$(") {
			t.Errorf("Makefile provenance echo %q embeds a substitution: its failure renders blank provenance and exits green (P0 makesub770/makecommit803)", line)
		}
		counts[line]++
	}
	for want, n := range map[string]int{
		"\ttoolchain=$$($(GO) version); \\":             7,
		"\tchecked=$$(date -u +%Y-%m-%dT%H:%M:%SZ); \\": 6,
		"\tscanned=$$(date -u +%Y-%m-%dT%H:%M:%SZ); \\": 1,
		"\techo \"- toolchain: $$toolchain\"; \\":       7,
		"\techo \"- checked (UTC): $$checked\"; \\":     6,
		"\techo \"- scanned (UTC): $$scanned\"; \\":     1,
		"	printf '%s' \"$$toolchain\" | grep -Eq '^go version (go[0-9]+\\.[0-9]+(\\.[0-9]+)?([a-z]+[0-9]*)?|devel go[0-9]+\\.[0-9]+-[0-9a-f]+) [a-z0-9]+/[a-z0-9]+$$' || exit 1; \\":                                                                                                                                                                                                                         7,
		"\t[ \"$${#checked}\" -eq 20 ] && printf '%s' \"$$checked\" | grep -Eq '^[0-9]{4}-(0[1-9]|1[0-2])-(0[1-9]|[12][0-9]|3[01])T([01][0-9]|2[0-3]):[0-5][0-9]:[0-5][0-9]Z$$' && printf '%s' \"$$checked\" | awk -F'[-T:]' '{y=$$1+0;m=$$2+0;d=$$3+0;if(y<1)exit 1;if(m==4||m==6||m==9||m==11){if(d>30)exit 1}else if(m==2){leap=(y%4==0&&(y%100!=0||y%400==0));if(d>(leap?29:28))exit 1}}' || exit 1; \\": 6,
		"\t[ \"$${#scanned}\" -eq 20 ] && printf '%s' \"$$scanned\" | grep -Eq '^[0-9]{4}-(0[1-9]|1[0-2])-(0[1-9]|[12][0-9]|3[01])T([01][0-9]|2[0-3]):[0-5][0-9]:[0-5][0-9]Z$$' && printf '%s' \"$$scanned\" | awk -F'[-T:]' '{y=$$1+0;m=$$2+0;d=$$3+0;if(y<1)exit 1;if(m==4||m==6||m==9||m==11){if(d>30)exit 1}else if(m==2){leap=(y%4==0&&(y%100!=0||y%400==0));if(d>(leap?29:28))exit 1}}' || exit 1; \\": 1,
		"\tcommit=$$(git rev-parse HEAD 2>/dev/null || echo unknown); \\":                                             7,
		"\tcase \"$$commit\" in *[!0-9a-f]*) commit=unknown;; esac; [ \"$${#commit}\" -eq 40 ] || commit=unknown; \\": 7,
		"\techo \"- commit: $$commit\"; \\":                                                                           7,
	} {
		if counts[want] != n {
			t.Errorf("Makefile has %d exact lines %q, want %d (P0 makesub770)", counts[want], want, n)
		}
	}

	for _, tc := range []struct {
		name     string
		goStub   string
		dateStub string
	}{
		{"vulncheck green scan go version fails", "#!/bin/sh\ncase \"$1\" in\nversion) exit 1 ;;\nrun) echo \"scan ok\" ;;\nesac\nexit 0\n", ""},
		{"vulncheck green scan date fails", "#!/bin/sh\ncase \"$1\" in\nversion) echo \"go version go1.27.4 linux/amd64\" ;;\nrun) echo \"scan ok\" ;;\nesac\nexit 0\n", "#!/bin/sh\nexit 1\n"},
		{"vulncheck green scan go version empty exit0", "#!/bin/sh\ncase \"$1\" in\nversion) exit 0 ;;\nrun) echo \"scan ok\" ;;\nesac\nexit 0\n", ""},
		{"vulncheck green scan date empty exit0", "#!/bin/sh\ncase \"$1\" in\nversion) echo \"go version go1.27.4 linux/amd64\" ;;\nrun) echo \"scan ok\" ;;\nesac\nexit 0\n", "#!/bin/sh\nexit 0\n"},
		{"vulncheck green scan go version whitespace exit0", "#!/bin/sh\ncase \"$1\" in\nversion) printf '   \\n' ;;\nrun) echo \"scan ok\" ;;\nesac\nexit 0\n", ""},
		{"vulncheck green scan date whitespace exit0", "#!/bin/sh\ncase \"$1\" in\nversion) echo \"go version go1.27.4 linux/amd64\" ;;\nrun) echo \"scan ok\" ;;\nesac\nexit 0\n", "#!/bin/sh\nprintf ' \\t \\n'\nexit 0\n"},
		{"vulncheck green scan go version invisible exit0", "#!/bin/sh\ncase \"$1\" in\nversion) printf '\\342\\200\\213\\357\\273\\277\\n' ;;\nrun) echo \"scan ok\" ;;\nesac\nexit 0\n", ""},
		{"vulncheck green scan date invisible exit0", "#!/bin/sh\ncase \"$1\" in\nversion) echo \"go version go1.27.4 linux/amd64\" ;;\nrun) echo \"scan ok\" ;;\nesac\nexit 0\n", "#!/bin/sh\nprintf '\\342\\200\\213\\302\\240\\n'\nexit 0\n"},
		{"vulncheck green scan go version junk a exit0", "#!/bin/sh\ncase \"$1\" in\nversion) echo a ;;\nrun) echo \"scan ok\" ;;\nesac\nexit 0\n", ""},
		{"vulncheck green scan go version unknown exit0", "#!/bin/sh\ncase \"$1\" in\nversion) echo unknown ;;\nrun) echo \"scan ok\" ;;\nesac\nexit 0\n", ""},
		{"vulncheck green scan date not-a-date exit0", "#!/bin/sh\ncase \"$1\" in\nversion) echo \"go version go1.27.4 linux/amd64\" ;;\nrun) echo \"scan ok\" ;;\nesac\nexit 0\n", "#!/bin/sh\necho not-a-date\nexit 0\n"},
		{"vulncheck green scan date unknown exit0", "#!/bin/sh\ncase \"$1\" in\nversion) echo \"go version go1.27.4 linux/amd64\" ;;\nrun) echo \"scan ok\" ;;\nesac\nexit 0\n", "#!/bin/sh\necho unknown\nexit 0\n"},
	} {
		dir := t.TempDir()
		makefile := filepath.Join(dir, "Makefile")
		if err := os.WriteFile(makefile, raw, 0o644); err != nil {
			t.Fatalf("%s: copy Makefile: %v", tc.name, err)
		}
		stubPath := filepath.Join(dir, "go-stub")
		if err := os.WriteFile(stubPath, []byte(tc.goStub), 0o755); err != nil {
			t.Fatalf("%s: write stub go: %v", tc.name, err)
		}
		if tc.dateStub != "" {
			if err := os.WriteFile(filepath.Join(dir, "date"), []byte(tc.dateStub), 0o755); err != nil {
				t.Fatalf("%s: write stub date: %v", tc.name, err)
			}
		}
		cmd := exec.Command("make", "-f", makefile, "GO="+stubPath, "vulncheck")
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"))
		outBytes, runErr := cmd.CombinedOutput()
		code := 0
		if runErr != nil {
			if exitErr, ok := runErr.(*exec.ExitError); ok {
				code = exitErr.ExitCode()
			} else {
				t.Fatalf("%s: run make vulncheck: %v", tc.name, runErr)
			}
		}
		if code == 0 {
			t.Errorf("%s: make vulncheck exit 0, want nonzero (green scan, provenance substitution failure discarded, blank SHA-bound inventory) (P0 makesub770/makeprov795):\n%s", tc.name, outBytes)
		}
	}

	// P0 (makesha808, cisha807 Makefile mirror): the
	// makecommit803 any-alnum case also published
	// commit=a/deadbeef/uppercase-40 green; exactly 40
	// lower-hex or the intentional unknown fallback.
	// P0 (makecommit803): a git exiting 0 with near-blank
	// rev-parse output must publish `- commit: unknown`
	// (the intentional fallback), never near-blank commit
	// provenance, and the green gate stays green; a real
	// SHA-shaped output is published unchanged.
	for _, tc := range []struct {
		name     string
		gitBody  string
		wantLine string
	}{
		{"vulncheck green scan git punctuation exit0", "echo ---", "- commit: unknown"},
		{"vulncheck green scan git empty exit0", "exit 0", "- commit: unknown"},
		{"vulncheck green scan git invisible exit0", "printf '\\342\\200\\213\\n'", "- commit: unknown"},
		{"vulncheck green scan git whitespace exit0", "printf '   \\n'", "- commit: unknown"},
		{"vulncheck green scan git short alnum exit0", "echo a", "- commit: unknown"},
		{"vulncheck green scan git deadbeef exit0", "echo deadbeef", "- commit: unknown"},
		{"vulncheck green scan git uppercase sha exit0", "echo ABCDEF0123456789ABCDEF0123456789ABCDEF01", "- commit: unknown"},
		{"vulncheck green scan git 39 hex exit0", "echo 7090fb0df46ebc8b5575339c4aa26d53dbdfeba", "- commit: unknown"},
		{"vulncheck green scan git 41 hex exit0", "echo 7090fb0df46ebc8b5575339c4aa26d53dbdfebad0", "- commit: unknown"},
		{"vulncheck green scan git nonhex 40 exit0", "echo g090fb0df46ebc8b5575339c4aa26d53dbdfebad", "- commit: unknown"},
		{"vulncheck green scan git real sha", "echo 7090fb0df46ebc8b5575339c4aa26d53dbdfebad", "- commit: 7090fb0df46ebc8b5575339c4aa26d53dbdfebad"},
	} {
		dir := t.TempDir()
		makefile := filepath.Join(dir, "Makefile")
		if err := os.WriteFile(makefile, raw, 0o644); err != nil {
			t.Fatalf("%s: copy Makefile: %v", tc.name, err)
		}
		stubPath := filepath.Join(dir, "go-stub")
		goStub := "#!/bin/sh\ncase \"$1\" in\nversion) echo \"go version go1.27.4 linux/amd64\" ;;\nrun) echo \"scan ok\" ;;\nesac\nexit 0\n"
		if err := os.WriteFile(stubPath, []byte(goStub), 0o755); err != nil {
			t.Fatalf("%s: write stub go: %v", tc.name, err)
		}
		gitStub := "#!/bin/sh\ncase \"$1\" in\nrev-parse) " + tc.gitBody + " ;;\n*) exit 1 ;;\nesac\nexit 0\n"
		if err := os.WriteFile(filepath.Join(dir, "git"), []byte(gitStub), 0o755); err != nil {
			t.Fatalf("%s: write stub git: %v", tc.name, err)
		}
		cmd := exec.Command("make", "-f", makefile, "GO="+stubPath, "vulncheck")
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"))
		outBytes, runErr := cmd.CombinedOutput()
		if runErr != nil {
			t.Errorf("%s: make vulncheck failed (%v), want green gate with truthful commit provenance (P0 makecommit803):\n%s", tc.name, runErr, outBytes)
			continue
		}
		if !strings.Contains(string(outBytes), tc.wantLine+"\n") {
			t.Errorf("%s: vuln inventory missing %q, near-blank commit provenance published green (P0 makecommit803):\n%s", tc.name, tc.wantLine, outBytes)
		}
	}
}

// P0 (makeverstat772): check-version and
// check-version-fallback extracted the version through
// `got="$$($$bin version | awk '{print $$2}')"`. Recipes
// run /bin/sh (no pipefail), so the pipeline status is
// awk's and the binary's own exit status was discarded: a
// binary printing the correct `orion <tag>` line and then
// exiting nonzero (panic after print, broken wrapper,
// half-installed pair) passed the release gate green —
// the fmtgate721 discarded-status class on the
// release-truth side. Both legs now capture the raw
// output and status separately and fail naming the
// nonzero status before comparing.
func TestMakefileCheckVersionStatusNotDiscarded(t *testing.T) {
	repoRoot := installTestRepoRoot(t)
	raw, err := os.ReadFile(filepath.Join(repoRoot, "Makefile"))
	if err != nil {
		t.Fatalf("read Makefile: %v", err)
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue // comment prose naming the old shape
		}
		if strings.Contains(line, "version | awk") {
			t.Errorf("Makefile line %q pipes version through awk: the binary's exit status is discarded and a correct-print-then-fail binary passes the release gate (P0 makeverstat772)", line)
		}
	}

	writeFake := func(t *testing.T, dir, name, body string) string {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
		return p
	}
	versionBin := func(exit, commit string) string {
		return "#!/bin/sh\necho \"orion 9.9.9 commit " + commit + " built 2026-12-21T00:00:00Z\"\nexit " + exit + "\n"
	}

	// check-version: scratch git repo tagged v9.9.9 so
	// RELEASE_TAG/RELEASE_VERSION resolve; the fake binary
	// sits at bin/orion, the only path check-version runs
	// (checkbin836).
	for _, tc := range []struct {
		name string
		exit string
		want int // 0 = gate must pass, 1 = gate must fail
	}{
		{"check-version correct print then exit 1", "1", 1},
		{"check-version correct print exit 0", "0", 0},
	} {
		dir := t.TempDir()
		makefile := filepath.Join(dir, "Makefile")
		if err := os.WriteFile(makefile, raw, 0o644); err != nil {
			t.Fatalf("%s: copy Makefile: %v", tc.name, err)
		}
		for _, args := range [][]string{
			{"init", "-q"},
			{"add", "Makefile"},
			{"-c", "user.email=nova@orion.local", "-c", "user.name=Nova", "commit", "-qm", "x"},
			{"tag", "v9.9.9"},
		} {
			cmd := exec.Command("git", args...)
			cmd.Dir = dir
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%s: git %v: %v\n%s", tc.name, args, err, out)
			}
		}
		// makechkver828: the fake must report the scratch
		// repo's real short HEAD, which check-version now binds.
		shortCmd := exec.Command("git", "rev-parse", "--short", "HEAD")
		shortCmd.Dir = dir
		shortOut, err := shortCmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s: git rev-parse --short HEAD: %v\n%s", tc.name, err, shortOut)
		}
		if err := os.MkdirAll(filepath.Join(dir, "bin"), 0o755); err != nil {
			t.Fatal(err)
		}
		writeFake(t, dir, filepath.Join("bin", "orion"), versionBin(tc.exit, strings.TrimSpace(string(shortOut))))
		out, code := makeTestRun(t, dir, makefile, "check-version")
		if tc.want == 0 && code != 0 {
			t.Errorf("%s: make check-version exit %d, want 0:\n%s", tc.name, code, out)
		}
		if tc.want != 0 && code == 0 {
			t.Errorf("%s: make check-version exit 0, want nonzero (binary printed the tag version then failed; its status was discarded) (P0 makeverstat772):\n%s", tc.name, out)
		}
	}

	// check-version-fallback: stub GO whose build writes
	// the fake plain binary to the -o path; CHANGELOG top
	// heading is the expected fallback version.
	for _, tc := range []struct {
		name string
		exit string
		want int
	}{
		{"check-version-fallback correct print then exit 1", "1", 1},
		{"check-version-fallback correct print exit 0", "0", 0},
	} {
		dir := t.TempDir()
		makefile := filepath.Join(dir, "Makefile")
		if err := os.WriteFile(makefile, raw, 0o644); err != nil {
			t.Fatalf("%s: copy Makefile: %v", tc.name, err)
		}
		if err := os.WriteFile(filepath.Join(dir, "CHANGELOG.md"), []byte("# Changelog\n\n## [9.9.9] - 2026-12-21\n"), 0o644); err != nil {
			t.Fatalf("%s: write CHANGELOG.md: %v", tc.name, err)
		}
		stub := "#!/bin/sh\n" +
			"case \"$1\" in\n" +
			"version) echo \"go version go1.27.4 linux/amd64\" ;;\n" +
			"build)\n" +
			"  out=\"\"\n" +
			"  while [ $# -gt 0 ]; do if [ \"$1\" = \"-o\" ]; then out=\"$2\"; fi; shift; done\n" +
			"  printf '#!/bin/sh\\necho \"orion 9.9.9 commit abc1234\"\\nexit " + tc.exit + "\\n' > \"$out\"\n" +
			"  chmod +x \"$out\" ;;\n" +
			"esac\n" +
			"exit 0\n"
		stubPath := writeFake(t, dir, "go-stub", stub)
		out, code := makeTestRun(t, dir, makefile, "GO="+stubPath, "check-version-fallback")
		if tc.want == 0 && code != 0 {
			t.Errorf("%s: make check-version-fallback exit %d, want 0:\n%s", tc.name, code, out)
		}
		if tc.want != 0 && code == 0 {
			t.Errorf("%s: make check-version-fallback exit 0, want nonzero (plain binary printed the fallback version then failed; its status was discarded) (P0 makeverstat772):\n%s", tc.name, out)
		}
	}
}

// P0 (makefmtcat776, makecat754 residual): make fmt printed
// format.log with a bare `cat format.log;` under set +e and
// discarded its status — the last unfolder evidence print
// after makecat754 folded the seven inventory cats and the
// doc-counts cat. A clean tree whose print failed (stdout
// ENOSPC/broken pipe under `make fmt > log`, unreadable
// format.log) exited 0 claiming a shown verdict that never
// reached the operator. The print failure now folds into
// the fmt verdict; gofmt's own nonzero status still wins,
// else print failure reds, else test ! -s unchanged.
// Behavioural: stub cat exit 1 against clean/unformatted/
// syntax-error trees, plus the clean control.
func TestMakefileFmtPrintFailure(t *testing.T) {
	if _, err := exec.LookPath("gofmt"); err != nil {
		t.Skip("gofmt not on PATH; make fmt gate cannot run here")
	}
	repoRoot := installTestRepoRoot(t)
	raw, err := os.ReadFile(filepath.Join(repoRoot, "Makefile"))
	if err != nil {
		t.Fatalf("read Makefile: %v", err)
	}
	fmtCats := 0
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue // comment prose naming the old shape
		}
		if strings.Contains(line, "cat format.log") {
			fmtCats++
			if !strings.Contains(line, "||") {
				t.Errorf("Makefile fmt print %q discards its failure: a clean tree with a failed format.log print exits 0 with the verdict never shown (P0 makefmtcat776)", line)
			}
		}
	}
	if fmtCats != 1 {
		t.Errorf("Makefile has %d fmt format.log prints, want exactly 1 (P0 makefmtcat776)", fmtCats)
	}
	for _, tc := range []struct {
		name    string
		content string
		catFail bool
		wantOK  bool
	}{
		{"clean tree print fails", "package good\n\nfunc F() {}\n", true, false},
		{"clean tree print ok", "package good\n\nfunc F() {}\n", false, true},
		{"unformatted print fails", "package bad\n\nfunc  F( ) {}\n", true, false},
		{"syntax error print fails", "package bad\n\nfunc F( {\n", true, false},
	} {
		dir := t.TempDir()
		makefile := filepath.Join(dir, "Makefile")
		if err := os.WriteFile(makefile, raw, 0o644); err != nil {
			t.Fatalf("%s: copy Makefile: %v", tc.name, err)
		}
		if err := os.WriteFile(filepath.Join(dir, "x.go"), []byte(tc.content), 0o644); err != nil {
			t.Fatalf("%s: write x.go: %v", tc.name, err)
		}
		stubPath := filepath.Join(dir, "go-stub")
		stub := "#!/bin/sh\necho \"go version go1.27.4 linux/amd64\"\nexit 0\n"
		if err := os.WriteFile(stubPath, []byte(stub), 0o755); err != nil {
			t.Fatalf("%s: write stub go: %v", tc.name, err)
		}
		cmd := exec.Command("make", "-f", makefile, "GO="+stubPath, "fmt")
		cmd.Dir = dir
		if tc.catFail {
			if err := os.WriteFile(filepath.Join(dir, "cat"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
				t.Fatalf("%s: write stub cat: %v", tc.name, err)
			}
			cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"))
		}
		outBytes, runErr := cmd.CombinedOutput()
		code := 0
		if runErr != nil {
			if exitErr, ok := runErr.(*exec.ExitError); ok {
				code = exitErr.ExitCode()
			} else {
				t.Fatalf("%s: run make fmt: %v", tc.name, runErr)
			}
		}
		if tc.wantOK && code != 0 {
			t.Errorf("%s: make fmt exit %d, want 0:\n%s", tc.name, code, outBytes)
		}
		if !tc.wantOK && code == 0 {
			t.Errorf("%s: make fmt exit 0, want nonzero (failed format.log print discarded) (P0 makefmtcat776):\n%s", tc.name, outBytes)
		}
	}
}

// TestMakefileGoldenNeverFalseGreen guards makegolden778:
// `make golden` was the only -run gate in Makefile/ci.yml,
// and `go test -run TestGoldenSet` exits 0 with "no tests
// to run" when the pattern matches nothing, so a rename,
// delete or build-tag slip of TestGoldenSet turned the
// M-G1 golden gate green with zero cases executed — the
// invempty711 zero-executed class; a t.Skip in the test is
// the invskip713 shape. The recipe must capture the run
// with its status, print it with the print failure folded
// (makecat754), and require the top-level PASS line.
func TestMakefileGoldenNeverFalseGreen(t *testing.T) {
	repoRoot := installTestRepoRoot(t)
	raw, err := os.ReadFile(filepath.Join(repoRoot, "Makefile"))
	if err != nil {
		t.Fatalf("read Makefile: %v", err)
	}
	for _, tc := range []struct {
		name    string
		lines   []string
		exit    string
		catFail bool
		wantOK  bool
	}{
		{"no tests to run", []string{
			"testing: warning: no tests to run",
			"PASS",
			"ok github.com/irfan/orion/internal/core 0.001s [no tests to run]",
		}, "0", false, false},
		{"golden passes", []string{
			"=== RUN TestGoldenSet",
			"--- PASS: TestGoldenSet (0.12s)",
			"PASS",
			"ok github.com/irfan/orion/internal/core 0.123s",
		}, "0", false, true},
		{"golden skips", []string{
			"=== RUN TestGoldenSet",
			"--- SKIP: TestGoldenSet (0.00s)",
			"PASS",
			"ok github.com/irfan/orion/internal/core 0.001s",
		}, "0", false, false},
		{"subtest pass only", []string{
			"    --- PASS: TestGoldenSet/case-one (0.01s)",
			"PASS",
			"ok github.com/irfan/orion/internal/core 0.001s",
		}, "0", false, false},
		{"golden fails", []string{
			"=== RUN TestGoldenSet",
			"--- FAIL: TestGoldenSet (0.12s)",
			"FAIL",
		}, "1", false, false},
		{"pass print fails", []string{
			"--- PASS: TestGoldenSet (0.12s)",
			"PASS",
		}, "0", true, false},
	} {
		dir := t.TempDir()
		makefile := filepath.Join(dir, "Makefile")
		if err := os.WriteFile(makefile, raw, 0o644); err != nil {
			t.Fatalf("%s: copy Makefile: %v", tc.name, err)
		}
		var stub strings.Builder
		stub.WriteString("#!/bin/sh\n")
		stub.WriteString("if [ \"$1\" = version ]; then echo \"go version go1.27.4 linux/amd64\"; exit 0; fi\n")
		for _, line := range tc.lines {
			stub.WriteString("printf '%s\\n' '" + line + "'\n")
		}
		stub.WriteString("exit " + tc.exit + "\n")
		stubPath := filepath.Join(dir, "go-stub")
		if err := os.WriteFile(stubPath, []byte(stub.String()), 0o755); err != nil {
			t.Fatalf("%s: write stub go: %v", tc.name, err)
		}
		cmd := exec.Command("make", "-f", makefile, "GO="+stubPath, "golden")
		cmd.Dir = dir
		if tc.catFail {
			if err := os.WriteFile(filepath.Join(dir, "cat"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
				t.Fatalf("%s: write stub cat: %v", tc.name, err)
			}
			cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"))
		}
		outBytes, runErr := cmd.CombinedOutput()
		code := 0
		if runErr != nil {
			if exitErr, ok := runErr.(*exec.ExitError); ok {
				code = exitErr.ExitCode()
			} else {
				t.Fatalf("%s: run make golden: %v", tc.name, runErr)
			}
		}
		if tc.wantOK && code != 0 {
			t.Errorf("%s: make golden exit %d, want 0:\n%s", tc.name, code, outBytes)
		}
		if !tc.wantOK && code == 0 {
			t.Errorf("%s: make golden exit 0, want nonzero (zero/skipped/unshown golden run counted green) (P0 makegolden778):\n%s", tc.name, outBytes)
		}
	}
}

// P0 (makelink780, cilink779 Makefile mirror): every Makefile
// gate recipe writes its log/inventory with a shell redirect,
// which follows a pre-existing symlink at that path. A planted
// format.log -> /dev/null discards the gofmt listing so
// `test ! -s format.log` passes over unformatted files; the
// same link at *-inventory.md publishes blank SHA-bound
// evidence green; golden.log -> /dev/null discards the
// makegolden778 PASS-line evidence. Each recipe must remove
// its output paths before writing them (test/ci-test/race
// again after the suite, before rendering, since repo code
// executes in between — the stub suite plants inventory links
// mid-run to pin that second removal), so redirects always
// create real files.
func TestMakefileGateOutputSymlinkNeverFalseGreen(t *testing.T) {
	repoRoot := installTestRepoRoot(t)
	raw, err := os.ReadFile(filepath.Join(repoRoot, "Makefile"))
	if err != nil {
		t.Fatalf("read Makefile: %v", err)
	}
	// Stub go: version/vet/build succeed quietly; test plants
	// inventory symlinks mid-run (repo code executing) and
	// emits one event; run renders a stub inventory, except
	// the vulncheck scanner run which prints scan output.
	goStub := "#!/bin/sh\n" +
		"case \"$1\" in\n" +
		"version) echo \"go version go1.27.4 linux/amd64\" ;;\n" +
		"test) ln -sf /dev/null test-inventory.md test-inventory.err race-inventory.md race-inventory.err; echo '{\"Action\":\"pass\"}' ;;\n" +
		"run) case \"$2\" in *govulncheck*) echo \"No vulnerabilities found.\" ;; *) echo \"# stub inventory\" ;; esac ;;\n" +
		"esac\n" +
		"exit 0\n"
	for _, tc := range []struct {
		name    string
		target  string
		gofmt   string // stub gofmt output line, "" for clean
		plant   []string
		wantOK  bool
		realOut []string
	}{
		{"fmt planted format.log", "fmt", "p.go", []string{"format.log"}, false, []string{"format.log"}},
		{"golden planted golden.log", "golden", "", []string{"golden.log"}, true, []string{"golden.log"}},
		{"test planted outputs", "test", "", []string{"test-events.json", "test-inventory.md", "test-inventory.err"}, true, []string{"test-events.json", "test-inventory.md"}},
		{"race planted outputs", "race", "", []string{"race-events.json", "race-inventory.md", "race-inventory.err"}, true, []string{"race-events.json", "race-inventory.md"}},
		{"vulncheck planted outputs", "vulncheck", "", []string{"vuln-scan.log", "vuln-inventory.md"}, true, []string{"vuln-scan.log", "vuln-inventory.md"}},
		{"ci planted outputs", "ci", "", []string{"format.log", "format-inventory.md", "vet.log", "vet-inventory.md", "build.log", "build-inventory.md", "test-events.json", "test-inventory.md", "test-inventory.err"}, true, []string{"format-inventory.md", "vet-inventory.md", "build-inventory.md", "test-events.json", "test-inventory.md"}},
	} {
		dir := t.TempDir()
		makefile := filepath.Join(dir, "Makefile")
		if err := os.WriteFile(makefile, raw, 0o644); err != nil {
			t.Fatalf("%s: copy Makefile: %v", tc.name, err)
		}
		goPath := filepath.Join(dir, "go-stub")
		if err := os.WriteFile(goPath, []byte(goStub), 0o755); err != nil {
			t.Fatalf("%s: write stub go: %v", tc.name, err)
		}
		gofmtStub := "#!/bin/sh\nexit 0\n"
		if tc.gofmt != "" {
			gofmtStub = "#!/bin/sh\necho " + tc.gofmt + "\nexit 0\n"
		}
		if tc.target == "golden" {
			// Golden stub: go test prints the PASS line.
			goldenStub := "#!/bin/sh\n" +
				"if [ \"$1\" = version ]; then echo \"go version go1.27.4 linux/amd64\"; exit 0; fi\n" +
				"echo '--- PASS: TestGoldenSet (0.01s)'\n" +
				"exit 0\n"
			if err := os.WriteFile(goPath, []byte(goldenStub), 0o755); err != nil {
				t.Fatalf("%s: write golden stub go: %v", tc.name, err)
			}
		}
		gofmtPath := filepath.Join(dir, "gofmt-stub")
		if err := os.WriteFile(gofmtPath, []byte(gofmtStub), 0o755); err != nil {
			t.Fatalf("%s: write stub gofmt: %v", tc.name, err)
		}
		for _, name := range tc.plant {
			if err := os.Symlink("/dev/null", filepath.Join(dir, name)); err != nil {
				t.Fatalf("%s: plant %s symlink: %v", tc.name, name, err)
			}
		}
		out, code := makeTestRun(t, dir, makefile, "GO="+goPath, "GOFMT="+gofmtPath, tc.target)
		if tc.wantOK && code != 0 {
			t.Errorf("%s: make %s exit %d, want 0:\n%s", tc.name, tc.target, code, out)
		}
		if !tc.wantOK && code == 0 {
			t.Errorf("%s: make %s exit 0, want nonzero (planted symlink discarded the gate evidence) (P0 makelink780):\n%s", tc.name, tc.target, out)
		}
		for _, name := range tc.realOut {
			info, err := os.Lstat(filepath.Join(dir, name))
			if err != nil {
				t.Errorf("%s: %s missing after make %s: %v", tc.name, name, tc.target, err)
				continue
			}
			if info.Mode()&os.ModeSymlink != 0 {
				t.Errorf("%s: %s is still a symlink after make %s; gate evidence went to its target (P0 makelink780)", tc.name, name, tc.target)
			}
			if info.Size() == 0 {
				t.Errorf("%s: %s is empty after make %s; blank gate evidence (P0 makelink780)", tc.name, name, tc.target)
			}
		}
	}
}

// P0 (makeparperm785, invparperm784/makelink780 residual):
// makelink780 removes planted output symlinks, but no gate
// recipe bound the cwd mode. In a world-writable non-sticky
// repo dir anyone can rename-replace format.log,
// *-inventory.md or *-events.json between the rm/redirect
// and the -s/cat/grep read, forging clean SHA-bound
// evidence green. Every gate recipe (test/ci/race/
// vulncheck/golden/fmt) must refuse that cwd up front;
// sticky 1777 and group-writable 0775 stay green.
func TestMakefileGateWorldWritableCwdNeverFalseGreen(t *testing.T) {
	repoRoot := installTestRepoRoot(t)
	raw, err := os.ReadFile(filepath.Join(repoRoot, "Makefile"))
	if err != nil {
		t.Fatalf("read Makefile: %v", err)
	}
	goStub := "#!/bin/sh\n" +
		"case \"$1\" in\n" +
		"version) echo \"go version go1.27.4 linux/amd64\" ;;\n" +
		"test) echo '--- PASS: TestGoldenSet (0.01s)'; echo '{\"Action\":\"pass\"}' ;;\n" +
		"run) case \"$2\" in *govulncheck*) echo \"No vulnerabilities found.\" ;; *) echo \"# stub inventory\" ;; esac ;;\n" +
		"esac\n" +
		"exit 0\n"
	for _, tc := range []struct {
		name   string
		target string
		mode   os.FileMode
		wantOK bool
	}{
		{"fmt 0777", "fmt", 0o777, false},
		{"golden 0777", "golden", 0o777, false},
		{"test 0777", "test", 0o777, false},
		{"race 0777", "race", 0o777, false},
		{"vulncheck 0777", "vulncheck", 0o777, false},
		{"ci 0777", "ci", 0o777, false},
		{"fmt sticky 1777", "fmt", 0o777 | os.ModeSticky, true},
		{"fmt 0775", "fmt", 0o775, true},
	} {
		dir := t.TempDir()
		makefile := filepath.Join(dir, "Makefile")
		if err := os.WriteFile(makefile, raw, 0o644); err != nil {
			t.Fatalf("%s: copy Makefile: %v", tc.name, err)
		}
		goPath := filepath.Join(dir, "go-stub")
		if err := os.WriteFile(goPath, []byte(goStub), 0o755); err != nil {
			t.Fatalf("%s: write stub go: %v", tc.name, err)
		}
		gofmtPath := filepath.Join(dir, "gofmt-stub")
		if err := os.WriteFile(gofmtPath, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			t.Fatalf("%s: write stub gofmt: %v", tc.name, err)
		}
		if err := os.Chmod(dir, tc.mode); err != nil {
			t.Fatalf("%s: chmod %v: %v", tc.name, tc.mode, err)
		}
		out, code := makeTestRun(t, dir, makefile, "GO="+goPath, "GOFMT="+gofmtPath, tc.target)
		if tc.wantOK && code != 0 {
			t.Errorf("%s: make %s exit %d, want 0:\n%s", tc.name, tc.target, code, out)
		}
		if !tc.wantOK {
			if code == 0 {
				t.Errorf("%s: make %s exit 0 in world-writable non-sticky cwd, want nonzero (evidence replaceable by anyone) (P0 makeparperm785):\n%s", tc.name, tc.target, out)
			}
			if !strings.Contains(out, "makeparperm785") {
				t.Errorf("%s: make %s output lacks makeparperm785 refusal:\n%s", tc.name, tc.target, out)
			}
		}
	}
}

// P0 (makebuildperm789, makeparperm785/ciparperm788
// residual): the evidence gates refuse a world-writable
// non-sticky cwd, but build and check-version did not.
// Anyone could rename-replace bin/orion after make build
// and check-version would execute the planted binary
// printing the correct version line — release gate green
// on bytes nobody built. Both recipes must refuse that
// cwd up front; sticky 1777 and group-writable 0775
// build stay green.
func TestMakefileBuildWorldWritableCwdNeverFalseGreen(t *testing.T) {
	repoRoot := installTestRepoRoot(t)
	raw, err := os.ReadFile(filepath.Join(repoRoot, "Makefile"))
	if err != nil {
		t.Fatalf("read Makefile: %v", err)
	}
	goStub := "#!/bin/sh\n" +
		"case \"$1\" in\n" +
		"version) echo \"go version go1.27.4 linux/amd64\" ;;\n" +
		"build) out=\"\"; prev=\"\"; for a in \"$@\"; do if [ \"$prev\" = \"-o\" ]; then out=\"$a\"; fi; prev=\"$a\"; done; mkdir -p \"$(dirname \"$out\")\"; printf '#!/bin/sh\\necho stub\\n' > \"$out\"; chmod +x \"$out\" ;;\n" +
		"esac\n" +
		"exit 0\n"
	for _, tc := range []struct {
		name   string
		target string
		mode   os.FileMode
		wantOK bool
	}{
		{"build 0777", "build", 0o777, false},
		{"check-version 0777", "check-version", 0o777, false},
		{"build sticky 1777", "build", 0o777 | os.ModeSticky, true},
		{"build 0775", "build", 0o775, true},
	} {
		dir := t.TempDir()
		makefile := filepath.Join(dir, "Makefile")
		if err := os.WriteFile(makefile, raw, 0o644); err != nil {
			t.Fatalf("%s: copy Makefile: %v", tc.name, err)
		}
		goPath := filepath.Join(dir, "go-stub")
		if err := os.WriteFile(goPath, []byte(goStub), 0o755); err != nil {
			t.Fatalf("%s: write stub go: %v", tc.name, err)
		}
		if err := os.Chmod(dir, tc.mode); err != nil {
			t.Fatalf("%s: chmod %v: %v", tc.name, tc.mode, err)
		}
		out, code := makeTestRun(t, dir, makefile, "GO="+goPath, tc.target)
		if tc.wantOK && code != 0 {
			t.Errorf("%s: make %s exit %d, want 0:\n%s", tc.name, tc.target, code, out)
		}
		if !tc.wantOK {
			if code == 0 {
				t.Errorf("%s: make %s exit 0 in world-writable non-sticky cwd, want nonzero (bin replaceable by anyone) (P0 makebuildperm789):\n%s", tc.name, tc.target, out)
			}
			if !strings.Contains(out, "makebuildperm789") {
				t.Errorf("%s: make %s output lacks makebuildperm789 refusal:\n%s", tc.name, tc.target, out)
			}
		}
	}
}

// P0 (makebindir793, gofmtfb756 empty-variable class):
// `BIN_DIR ?= bin` keeps an explicitly empty or
// whitespace-only BIN_DIR (unset script variable), so
// build expanded `-o $(BIN_DIR)/orion` to `-o /orion` —
// as root the pair lands at the filesystem root, make
// exits 0 green, and bin/ keeps a stale/absent pair;
// clean expanded to bare `rm -rf` and never removed
// bin/. Empty BIN_DIR must derive bin (override, like
// GOFMT); an explicit non-empty BIN_DIR is honoured.
func TestMakefileEmptyBinDirNeverFalseGreen(t *testing.T) {
	repoRoot := installTestRepoRoot(t)
	raw, err := os.ReadFile(filepath.Join(repoRoot, "Makefile"))
	if err != nil {
		t.Fatalf("read Makefile: %v", err)
	}
	// Stub GO records every build -o path instead of
	// creating it, so the pre-fix `-o /orion` shape is
	// observed without writing at the filesystem root.
	goStub := "#!/bin/sh\n" +
		"case \"$1\" in\n" +
		"version) echo \"go version go1.27.4 linux/amd64\" ;;\n" +
		"build) prev=\"\"; for a in \"$@\"; do if [ \"$prev\" = \"-o\" ]; then echo \"$a\" >> build-outs.log; fi; prev=\"$a\"; done ;;\n" +
		"esac\n" +
		"exit 0\n"
	for _, tc := range []struct {
		name   string
		binDir string
		want   string
	}{
		{"empty BIN_DIR derives bin", "BIN_DIR=", "bin/orion"},
		{"whitespace BIN_DIR derives bin", "BIN_DIR=   ", "bin/orion"},
		{"explicit BIN_DIR honoured", "BIN_DIR=out", "out/orion"},
	} {
		dir := t.TempDir()
		makefile := filepath.Join(dir, "Makefile")
		if err := os.WriteFile(makefile, raw, 0o644); err != nil {
			t.Fatalf("%s: copy Makefile: %v", tc.name, err)
		}
		goPath := filepath.Join(dir, "go-stub")
		if err := os.WriteFile(goPath, []byte(goStub), 0o755); err != nil {
			t.Fatalf("%s: write stub go: %v", tc.name, err)
		}
		out, code := makeTestRun(t, dir, makefile, "GO="+goPath, tc.binDir, "build")
		if code != 0 {
			t.Errorf("%s: make build exit %d, want 0:\n%s", tc.name, code, out)
			continue
		}
		outs, err := os.ReadFile(filepath.Join(dir, "build-outs.log"))
		if err != nil {
			t.Errorf("%s: read build-outs.log: %v\n%s", tc.name, err, out)
			continue
		}
		for _, line := range strings.Split(strings.TrimSpace(string(outs)), "\n") {
			if !strings.HasPrefix(line, strings.TrimSuffix(tc.want, "orion")) {
				t.Errorf("%s: build -o %q, want under %s (empty BIN_DIR must never build at the filesystem root) (P0 makebindir793)", tc.name, line, tc.want)
			}
		}
		if !strings.Contains(string(outs), tc.want+"\n") {
			t.Errorf("%s: build outs %q lack %q (P0 makebindir793)", tc.name, outs, tc.want)
		}
	}
	// clean with an empty BIN_DIR must remove bin/, not
	// expand to a bare `rm -rf` missing-operand failure.
	dir := t.TempDir()
	makefile := filepath.Join(dir, "Makefile")
	if err := os.WriteFile(makefile, raw, 0o644); err != nil {
		t.Fatalf("clean: copy Makefile: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "bin"), 0o755); err != nil {
		t.Fatalf("clean: mkdir bin: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "bin", "orion"), []byte("stale"), 0o755); err != nil {
		t.Fatalf("clean: write sentinel: %v", err)
	}
	out, code := makeTestRun(t, dir, makefile, "BIN_DIR=", "clean")
	if code != 0 {
		t.Errorf("clean BIN_DIR=: exit %d, want 0:\n%s", code, out)
	}
	if _, err := os.Stat(filepath.Join(dir, "bin")); !os.IsNotExist(err) {
		t.Errorf("clean BIN_DIR=: bin/ still present (err %v), want removed (P0 makebindir793)", err)
	}
}

// P0 (makeldprov812, makeprov811 residual): the parse-time
// COMMIT/DATE captures were unvalidated and feed LDFLAGS
// -X Commit/BuildDate for build. A wrapper git/date
// exiting 0 with ---/not-a-date, empty, whitespace-only or
// invisible-only output baked blank/fake commit+date
// provenance into orion/oriond/seccomp, internal/version
// printed it, and check-version (field $2 only) stayed
// green. Each capture now validates inside the same
// $(shell): COMMIT is 7-40 lower-hex (git rev-parse
// --short shape) or the intentional unknown fallback,
// DATE is exact YYYY-MM-DDTHH:MM:SSZ or unknown; genuine
// values byte-identical. Behavioural stub git/date cases
// at the make version seam (same COMMIT/DATE the ldflags
// consume). Residual: forged shape-valid values, explicit
// command-line COMMIT=/DATE= override, TAG_VERSION/
// RELEASE_TAG captures, install.sh mirror. Pin updated
// ldpin826: DATE exact line includes the makedatecal821
// awk calendar clause (leap/month-length markers).
func TestMakefileLdflagsProvenanceNeverFalseGreen(t *testing.T) {
	repoRoot := installTestRepoRoot(t)
	raw, err := os.ReadFile(filepath.Join(repoRoot, "Makefile"))
	if err != nil {
		t.Fatalf("read Makefile: %v", err)
	}
	counts := map[string]int{}
	for _, line := range strings.Split(string(raw), "\n") {
		counts[line]++
	}
	for want, n := range map[string]int{
		`COMMIT := $(shell c=$$(git rev-parse --short HEAD 2>/dev/null || echo unknown); n=$$(expr "$$c" : '[0-9a-f]*$$' 2>/dev/null); if [ "$$n" = "$${#c}" ] && [ "$$n" -ge 7 ] && [ "$$n" -le 40 ]; then echo "$$c"; else echo unknown; fi)`:                                                                                                                                                                                                                                                       1,
		`DATE := $(shell d=$$(date -u +%Y-%m-%dT%H:%M:%SZ 2>/dev/null); if [ "$${#d}" = 20 ] && printf '%s' "$$d" | grep -Eq '^[0-9]{4}-(0[1-9]|1[0-2])-(0[1-9]|[12][0-9]|3[01])T([01][0-9]|2[0-3]):[0-5][0-9]:[0-5][0-9]Z$$' 2>/dev/null && printf '%s' "$$d" | awk -F'[-T:]' '{y=$$1+0;m=$$2+0;d=$$3+0;if(y<1)exit 1;if(m==4||m==6||m==9||m==11){if(d>30)exit 1}else if(m==2){leap=(y%4==0&&(y%100!=0||y%400==0));if(d>(leap?29:28))exit 1}}' 2>/dev/null; then echo "$$d"; else echo unknown; fi)`: 1,
	} {
		if counts[want] != n {
			t.Errorf("Makefile has %d exact lines %q, want %d (P0 makeldprov812)", counts[want], want, n)
		}
	}

	for _, tc := range []struct {
		name       string
		gitBody    string
		dateBody   string
		wantCommit string
		wantDate   string
	}{
		{"junk git and date exit0", "echo ---", "echo not-a-date", "unknown", "unknown"},
		{"empty git and date exit0", "exit 0", "exit 0", "unknown", "unknown"},
		{"whitespace invisible git and date exit0", "printf '  \\342\\200\\213 \\n'", "printf ' \\t \\n'", "unknown", "unknown"},
		{"short hex commit and dateless date exit0", "echo abc123", "echo 2026-12-21", "unknown", "unknown"},
		{"uppercase commit and unknown date exit0", "echo ABCDEF12", "echo unknown", "unknown", "unknown"},
		{"nonhex commit and sloppy date exit0", "echo g85f458a", "echo 2026-12-21T20:08:44", "unknown", "unknown"},
		{"multiline git and date exit0", "printf 'd85f458a\\njunk\\n'", "printf '2026-12-21T20:08:44Z\\njunk\\n'", "unknown", "unknown"},
		{"git fails date genuine", "exit 1", "echo 2026-12-21T20:08:44Z", "unknown", "2026-12-21T20:08:44Z"},
		{"genuine short sha and iso date", "echo d85f458a", "echo 2026-12-21T20:08:44Z", "d85f458a", "2026-12-21T20:08:44Z"},
		{"genuine full sha and iso date", "echo d85f458a6b478cb6392c814f7333ec620b3e9fec", "echo 2026-12-21T20:08:44Z", "d85f458a6b478cb6392c814f7333ec620b3e9fec", "2026-12-21T20:08:44Z"},
	} {
		dir := t.TempDir()
		makefile := filepath.Join(dir, "Makefile")
		if err := os.WriteFile(makefile, raw, 0o644); err != nil {
			t.Fatalf("%s: copy Makefile: %v", tc.name, err)
		}
		gitStub := "#!/bin/sh\ncase \"$1\" in\nrev-parse) " + tc.gitBody + " ;;\n*) exit 1 ;;\nesac\nexit 0\n"
		if err := os.WriteFile(filepath.Join(dir, "git"), []byte(gitStub), 0o755); err != nil {
			t.Fatalf("%s: write stub git: %v", tc.name, err)
		}
		dateStub := "#!/bin/sh\n" + tc.dateBody + "\n"
		if err := os.WriteFile(filepath.Join(dir, "date"), []byte(dateStub), 0o755); err != nil {
			t.Fatalf("%s: write stub date: %v", tc.name, err)
		}
		cmd := exec.Command("make", "-f", makefile, "version")
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"))
		outBytes, runErr := cmd.CombinedOutput()
		if runErr != nil {
			t.Errorf("%s: make version failed (%v), want green with truthful provenance (P0 makeldprov812):\n%s", tc.name, runErr, outBytes)
			continue
		}
		want := "commit " + tc.wantCommit + " built " + tc.wantDate + "\n"
		if !strings.HasSuffix(string(outBytes), want) {
			t.Errorf("%s: make version output %q lacks suffix %q, blank/fake ldflags provenance published green (P0 makeldprov812)", tc.name, outBytes, want)
		}
	}
}

// P0 (maketool815, citool814 Makefile-mirror residual):
// the 7 Makefile inventory blocks guarded toolchain only
// by prefix "go version go"*, so a wrapper go exiting 0
// with `go version go` / `go version goevil` / version-
// less output published fake toolchain provenance in the
// SHA-bound inventory, green (probe-verified on main
// 13c0f187: make vulncheck exit 0, inventory toolchain
// line `go version goevil`). Every block now guards the
// exact genuine shape (release or devel, with os/arch),
// same shape as citool814, in POSIX sh (Makefile has no
// SHELL=; grep -Eq fail-closed). Behavioural: extract
// each guard line and execute it under sh against forged
// and genuine values, plus stub-go make vulncheck cases.
// Residual: shape-valid forged version; date
// range-validity.
func TestMakefileToolchainGuardExactShape(t *testing.T) {
	repoRoot := installTestRepoRoot(t)
	raw, err := os.ReadFile(filepath.Join(repoRoot, "Makefile"))
	if err != nil {
		t.Fatalf("read Makefile: %v", err)
	}
	var guards []string
	for _, line := range strings.Split(string(raw), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.Contains(trimmed, "$$toolchain") && strings.Contains(trimmed, "exit 1") {
			guard := strings.ReplaceAll(trimmed, "$$", "$")
			guard = strings.TrimSuffix(guard, `\`)
			guards = append(guards, strings.TrimSpace(guard))
		}
	}
	if len(guards) != 7 {
		t.Fatalf("Makefile has %d toolchain guard lines, want exactly 7 (P0 maketool815)", len(guards))
	}
	for _, tc := range []struct {
		value string
		want  bool
	}{
		{"go version go1.27.4 linux/amd64", true},
		{"go version go1.27 linux/amd64", true},
		{"go version go1.28rc1 linux/amd64", true},
		{"go version devel go1.28-abc1234 linux/amd64", true},
		{"go version go", false},
		{"go version goevil", false},
		{"go version go1", false},
		{"go version go1.27.4", false},
		{"go version go1.27.4 linux/amd64 extra", false},
		{"unknown", false},
		{"", false},
	} {
		for i, guard := range guards {
			cmd := exec.Command("sh", "-c", guard)
			cmd.Env = append(os.Environ(), "toolchain="+tc.value)
			err := cmd.Run()
			if tc.want && err != nil {
				t.Errorf("guard %d rejected genuine toolchain %q: %v (P0 maketool815)", i, tc.value, err)
			}
			if !tc.want && err == nil {
				t.Errorf("guard %d accepted forged toolchain %q (P0 maketool815)", i, tc.value)
			}
		}
	}
	for _, tc := range []struct {
		name    string
		version string
		wantOK  bool
	}{
		{"vulncheck forged goevil", "go version goevil", false},
		{"vulncheck version-less", "go version go", false},
		{"vulncheck genuine", "go version go1.27.4 linux/amd64", true},
	} {
		dir := t.TempDir()
		makefile := filepath.Join(dir, "Makefile")
		if err := os.WriteFile(makefile, raw, 0o644); err != nil {
			t.Fatalf("%s: copy Makefile: %v", tc.name, err)
		}
		stub := "#!/bin/sh\ncase \"$1\" in\nversion) echo \"" + tc.version + "\" ;;\nrun) echo \"scan ok\" ;;\nesac\nexit 0\n"
		stubPath := filepath.Join(dir, "go-stub")
		if err := os.WriteFile(stubPath, []byte(stub), 0o755); err != nil {
			t.Fatalf("%s: write stub go: %v", tc.name, err)
		}
		out, code := makeTestRun(t, dir, makefile, "GO="+stubPath, "vulncheck")
		if tc.wantOK && code != 0 {
			t.Errorf("%s: make vulncheck exit %d, want 0:\n%s", tc.name, code, out)
		}
		if !tc.wantOK && code == 0 {
			t.Errorf("%s: make vulncheck exit 0, want nonzero (fake toolchain provenance published green) (P0 maketool815):\n%s", tc.name, out)
		}
	}
}

// P0 (makedaterange817, cidaterange816 Makefile-mirror
// residual): the 7 Makefile inventory blocks guarded
// checked/scanned by digit shape only, and the parse-time
// DATE capture (makeldprov812) validated digit shape only,
// so a wrapper date exiting 0 with 9999-99-99T99:99:99Z
// published an impossible timestamp in the SHA-bound
// inventory and baked it into ldflags BuildDate, green
// (probe-verified on main 92643736: inventory guard exit 0,
// make version `built 9999-99-99T99:99:99Z` exit 0). Every
// block and the DATE capture now guard range-valid month
// 01-12, day 01-31, hour 00-23, minute/second 00-59, same
// semantics as cidaterange816, in POSIX sh (Makefile has
// no SHELL=; grep -Eq fail-closed, length pinned so a
// multiline first-line-valid value cannot slip the grep
// line anchor). Behavioural: extract each guard line and
// execute it under sh against impossible and genuine
// values, plus stub-date make vulncheck/version cases.
// Residual: range-valid forged date, install.sh date
// mirror, explicit DATE= override. (Feb-31/leap/year-0000
// closed by makedatecal821 below.)
func TestMakefileDateGuardRangeValid(t *testing.T) {
	repoRoot := installTestRepoRoot(t)
	raw, err := os.ReadFile(filepath.Join(repoRoot, "Makefile"))
	if err != nil {
		t.Fatalf("read Makefile: %v", err)
	}
	var guards []string
	for _, line := range strings.Split(string(raw), "\n") {
		trimmed := strings.TrimSpace(line)
		if (strings.Contains(trimmed, "$$checked") || strings.Contains(trimmed, "$$scanned")) && strings.Contains(trimmed, "exit 1") {
			guard := strings.ReplaceAll(trimmed, "$$", "$")
			guard = strings.TrimSuffix(guard, `\`)
			guards = append(guards, strings.TrimSpace(guard))
		}
	}
	if len(guards) != 7 {
		t.Fatalf("Makefile has %d timestamp guard lines, want exactly 7 (P0 makedaterange817)", len(guards))
	}
	for _, tc := range []struct {
		value string
		want  bool
	}{
		{"2026-12-22T04:36:00Z", true},
		{"2026-01-01T00:00:00Z", true},
		{"2026-12-31T23:59:59Z", true},
		{"2024-02-29T12:00:00Z", true},
		{"9999-99-99T99:99:99Z", false},
		{"2026-00-10T00:00:00Z", false},
		{"2026-13-10T00:00:00Z", false},
		{"2026-12-00T00:00:00Z", false},
		{"2026-12-32T00:00:00Z", false},
		{"2026-12-22T24:00:00Z", false},
		{"2026-12-22T04:60:00Z", false},
		{"2026-12-22T04:36:60Z", false},
		{"2026-12-22T04:36:00Z\njunk", false},
		{"2026-12-22T04:36:00Z ", false},
		{"not-a-date", false},
		{"unknown", false},
		{"", false},
	} {
		for i, guard := range guards {
			cmd := exec.Command("sh", "-c", guard)
			cmd.Env = append(os.Environ(), "checked="+tc.value, "scanned="+tc.value)
			err := cmd.Run()
			if tc.want && err != nil {
				t.Errorf("guard %d rejected genuine timestamp %q: %v (P0 makedaterange817)", i, tc.value, err)
			}
			if !tc.want && err == nil {
				t.Errorf("guard %d accepted impossible timestamp %q (P0 makedaterange817)", i, tc.value)
			}
		}
	}
	for _, tc := range []struct {
		name     string
		dateBody string
		wantOK   bool
		wantDate string
	}{
		{"impossible date", "echo 9999-99-99T99:99:99Z", false, "unknown"},
		{"month 13 date", "echo 2026-13-22T04:36:00Z", false, "unknown"},
		{"genuine date", "echo 2026-12-22T04:36:00Z", true, "2026-12-22T04:36:00Z"},
	} {
		dir := t.TempDir()
		makefile := filepath.Join(dir, "Makefile")
		if err := os.WriteFile(makefile, raw, 0o644); err != nil {
			t.Fatalf("%s: copy Makefile: %v", tc.name, err)
		}
		goStub := "#!/bin/sh\ncase \"$1\" in\nversion) echo \"go version go1.27.4 linux/amd64\" ;;\nrun) echo \"scan ok\" ;;\nesac\nexit 0\n"
		stubPath := filepath.Join(dir, "go-stub")
		if err := os.WriteFile(stubPath, []byte(goStub), 0o755); err != nil {
			t.Fatalf("%s: write stub go: %v", tc.name, err)
		}
		dateStub := "#!/bin/sh\n" + tc.dateBody + "\n"
		if err := os.WriteFile(filepath.Join(dir, "date"), []byte(dateStub), 0o755); err != nil {
			t.Fatalf("%s: write stub date: %v", tc.name, err)
		}
		run := func(args ...string) (string, int) {
			cmd := exec.Command("make", append([]string{"-f", makefile}, args...)...)
			cmd.Dir = dir
			cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"))
			outBytes, runErr := cmd.CombinedOutput()
			code := 0
			if runErr != nil {
				if exitErr, ok := runErr.(*exec.ExitError); ok {
					code = exitErr.ExitCode()
				} else {
					t.Fatalf("%s: run make %v: %v", tc.name, args, runErr)
				}
			}
			return string(outBytes), code
		}
		out, code := run("GO="+stubPath, "vulncheck")
		if tc.wantOK && code != 0 {
			t.Errorf("%s: make vulncheck exit %d, want 0:\n%s", tc.name, code, out)
		}
		if !tc.wantOK && code == 0 {
			t.Errorf("%s: make vulncheck exit 0, want nonzero (impossible timestamp provenance published green) (P0 makedaterange817):\n%s", tc.name, out)
		}
		out, code = run("version")
		if code != 0 {
			t.Errorf("%s: make version exit %d, want 0:\n%s", tc.name, code, out)
		}
		if want := " built " + tc.wantDate + "\n"; !strings.HasSuffix(out, want) {
			t.Errorf("%s: make version output %q lacks suffix %q, impossible ldflags BuildDate published green (P0 makedaterange817)", tc.name, out, want)
		}
	}
}

// P0 (maketagver819, makeldprov812 residual): Makefile
// TAG_VERSION/RELEASE_TAG captures were unvalidated (install.sh
// shape-guards its TAG_VERSION since instldprov813), so a wrapper
// git exiting 0 with describe=not-a-version published
// `orion not-a-version` and baked -X version.Version=not-a-version
// into build ldflags, green; check-version compared the binary
// against the same unvalidated RELEASE_VERSION. Both captures now
// exact-shape-or-empty (TAG_VERSION release shape, RELEASE_TAG
// v+shape, single-line pinned), genuine tag byte-identical.
// Residual: shape-valid forged tag, explicit override.
func TestMakefileTagVersionGuardExactShape(t *testing.T) {
	repoRoot := installTestRepoRoot(t)
	raw, err := os.ReadFile(filepath.Join(repoRoot, "Makefile"))
	if err != nil {
		t.Fatalf("read Makefile: %v", err)
	}
	for _, tc := range []struct {
		name        string
		describe    string
		wantVersion string
	}{
		{"junk tag", "echo not-a-version", "0.2.0-rc25"},
		{"partial tag", "echo v1.2", "0.2.0-rc25"},
		{"tag with space", "echo 'v0.2.0-rc25 extra'", "0.2.0-rc25"},
		{"multiline tag", "printf 'v9.9.9-rc1\\njunk\\n'", "0.2.0-rc25"},
		{"empty tag", "exit 0", "0.2.0-rc25"},
		{"describe fails", "exit 1", "0.2.0-rc25"},
		{"genuine tag", "echo v9.9.9-rc1", "9.9.9-rc1"},
		{"genuine plain tag", "echo v1.2.3", "1.2.3"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			makefile := filepath.Join(dir, "Makefile")
			if err := os.WriteFile(makefile, raw, 0o644); err != nil {
				t.Fatalf("copy Makefile: %v", err)
			}
			if err := os.MkdirAll(filepath.Join(dir, "internal", "version"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "internal", "version", "version.go"), []byte("package version\n\nvar Version = \"0.2.0-rc25\"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			gitStub := "#!/bin/sh\ncase \"$1\" in\ndescribe) " + tc.describe + " ;;\nrev-parse) echo d85f458a ;;\n*) exit 1 ;;\nesac\nexit 0\n"
			if err := os.WriteFile(filepath.Join(dir, "git"), []byte(gitStub), 0o755); err != nil {
				t.Fatalf("write stub git: %v", err)
			}
			cmd := exec.Command("make", "-f", makefile, "version")
			cmd.Dir = dir
			cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"))
			out, runErr := cmd.CombinedOutput()
			if runErr != nil {
				t.Fatalf("make version failed (%v):\n%s", runErr, out)
			}
			if want := "orion " + tc.wantVersion + " commit d85f458a built "; !strings.HasPrefix(string(out), want) {
				t.Errorf("make version output %q lacks prefix %q, fake tag version published green (P0 maketagver819)", out, want)
			}
		})
	}
	// check-version must fail closed on a junk tag even when the
	// binary prints the same junk (pre-fix both sides agreed).
	t.Run("check-version junk tag", func(t *testing.T) {
		dir := t.TempDir()
		makefile := filepath.Join(dir, "Makefile")
		if err := os.WriteFile(makefile, raw, 0o644); err != nil {
			t.Fatal(err)
		}
		gitStub := "#!/bin/sh\ncase \"$1\" in\ndescribe) echo not-a-version ;;\nrev-parse) echo d85f458a ;;\n*) exit 1 ;;\nesac\nexit 0\n"
		if err := os.WriteFile(filepath.Join(dir, "git"), []byte(gitStub), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(dir, "bin"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "bin", "orion"), []byte("#!/bin/sh\necho 'orion not-a-version'\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("make", "-f", makefile, "check-version")
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"))
		out, runErr := cmd.CombinedOutput()
		if runErr == nil {
			t.Errorf("make check-version exit 0 on junk tag with matching junk binary, want fail-closed (P0 maketagver819):\n%s", out)
		}
	})
}

// P0 (makeldovr830, makeldprov812/makedatecal821/
// maketagver819 residual): the capture guards validate
// git/date output, but a command-line assignment overrides
// `:=` entirely, so explicit COMMIT=/DATE=/TAG_VERSION=
// bypassed every guard and baked verbatim into -ldflags
// -X Commit/BuildDate/Version (probe-verified on main
// 6ea7c06a: make COMMIT=not-a-commit DATE=garbage
// TAG_VERSION=not-a-version version printed `orion
// not-a-version commit not-a-commit built garbage` exit 0;
// DATE=2026-02-31T20:08:44Z likewise green). The trio is
// now post-validated regardless of source (override, so
// command-line values are checked too): COMMIT exact
// 7-40 lower-hex or unknown, DATE exact calendar-valid
// YYYY-MM-DDTHH:MM:SSZ or unknown, TAG_VERSION exact
// release shape or empty; genuine explicit values honoured
// byte-identical. Residual: shape-valid forged values,
// explicit RELEASE_TAG=/VERSION_DEFAULT=/
// EFFECTIVE_VERSION=/LDFLAGS= override, install.sh mirror.
func TestMakefileLdflagsOverrideNeverFalseGreen(t *testing.T) {
	repoRoot := installTestRepoRoot(t)
	raw, err := os.ReadFile(filepath.Join(repoRoot, "Makefile"))
	if err != nil {
		t.Fatalf("read Makefile: %v", err)
	}
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"junk trio", []string{"COMMIT=not-a-commit", "DATE=garbage", "TAG_VERSION=not-a-version"}, "orion 0.2.0-rc25 commit unknown built unknown\n"},
		{"empty trio", []string{"COMMIT=", "DATE=", "TAG_VERSION="}, "orion 0.2.0-rc25 commit unknown built unknown\n"},
		{"short hex feb31 partial tag", []string{"COMMIT=abc123", "DATE=2026-02-31T20:08:44Z", "TAG_VERSION=1.2"}, "orion 0.2.0-rc25 commit unknown built unknown\n"},
		{"uppercase commit nonleap feb29", []string{"COMMIT=ABCDEF12", "DATE=2026-02-29T00:00:00Z"}, "orion 0.2.0-rc25 commit unknown built unknown\n"},
		{"genuine trio honoured", []string{"COMMIT=d85f458a", "DATE=2026-12-21T20:08:44Z", "TAG_VERSION=9.9.9-rc1"}, "orion 9.9.9-rc1 commit d85f458a built 2026-12-21T20:08:44Z\n"},
		{"unknown fallbacks honoured", []string{"COMMIT=unknown", "DATE=unknown"}, "orion 0.2.0-rc25 commit unknown built unknown\n"},
		{"leap date full sha honoured", []string{"COMMIT=d85f458a6b478cb6392c814f7333ec620b3e9fec", "DATE=2024-02-29T00:00:00Z"}, "orion 0.2.0-rc25 commit d85f458a6b478cb6392c814f7333ec620b3e9fec built 2024-02-29T00:00:00Z\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			makefile := filepath.Join(dir, "Makefile")
			if err := os.WriteFile(makefile, raw, 0o644); err != nil {
				t.Fatalf("copy Makefile: %v", err)
			}
			if err := os.MkdirAll(filepath.Join(dir, "internal", "version"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "internal", "version", "version.go"), []byte("package version\n\nvar Version = \"0.2.0-rc25\"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			gitStub := "#!/bin/sh\ncase \"$1\" in\nrev-parse) echo d85f458a ;;\n*) exit 1 ;;\nesac\nexit 0\n"
			if err := os.WriteFile(filepath.Join(dir, "git"), []byte(gitStub), 0o755); err != nil {
				t.Fatalf("write stub git: %v", err)
			}
			args := append([]string{"-f", makefile}, tc.args...)
			args = append(args, "version")
			cmd := exec.Command("make", args...)
			cmd.Dir = dir
			cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"))
			out, runErr := cmd.CombinedOutput()
			if runErr != nil {
				t.Fatalf("make version failed (%v), want green with truthful provenance (P0 makeldovr830):\n%s", runErr, out)
			}
			if string(out) != tc.want {
				t.Errorf("make version output %q, want %q, explicit override published fake ldflags provenance green (P0 makeldovr830)", out, tc.want)
			}
		})
	}
}

// P0 (makedatecal821, cidatecal820 Makefile-mirror residual):
// the 7 Makefile inventory blocks and the parse-time DATE
// capture guarded checked/scanned/BuildDate range-valid only
// (makedaterange817), so a wrapper date exiting 0 with
// 2026-02-31 / 2026-02-29 (non-leap) / 2026-04-31 /
// 0000-01-01 published an impossible timestamp in the
// SHA-bound inventory and baked it into ldflags BuildDate,
// green (probe-verified on main 008b5c8e: make version built
// 2026-02-31T04:36:00Z exit 0, make vulncheck scanned
// 2026-02-31T04:36:00Z exit 0). Every block and the DATE
// capture now guard calendar-valid dates (year >= 1, 30-day
// months, Feb leap rule 4/100/400), same semantics as
// cidatecal820, in POSIX sh (Makefile has no SHELL=; awk
// fail-closed, length pinned so a multiline first-line-valid
// value cannot slip the grep line anchor). Behavioural:
// extract each guard line and execute it under sh against
// impossible and genuine values, plus stub-date make
// vulncheck/version cases. Residual: calendar-valid forged
// date, install.sh date mirror, explicit DATE= override.
func TestMakefileDateGuardCalendarValid(t *testing.T) {
	repoRoot := installTestRepoRoot(t)
	raw, err := os.ReadFile(filepath.Join(repoRoot, "Makefile"))
	if err != nil {
		t.Fatalf("read Makefile: %v", err)
	}
	var guards []string
	for _, line := range strings.Split(string(raw), "\n") {
		trimmed := strings.TrimSpace(line)
		if (strings.Contains(trimmed, "$$checked") || strings.Contains(trimmed, "$$scanned")) && strings.Contains(trimmed, "exit 1") {
			guard := strings.ReplaceAll(trimmed, "$$", "$")
			guard = strings.TrimSuffix(guard, `\`)
			guards = append(guards, strings.TrimSpace(guard))
		}
	}
	if len(guards) != 7 {
		t.Fatalf("Makefile has %d timestamp guard lines, want exactly 7 (P0 makedatecal821)", len(guards))
	}
	for _, tc := range []struct {
		value string
		want  bool
	}{
		{"2026-12-22T04:55:00Z", true},
		{"2024-02-29T00:00:00Z", true},
		{"2000-02-29T00:00:00Z", true},
		{"2026-02-28T23:59:59Z", true},
		{"2026-04-30T00:00:00Z", true},
		{"2026-01-31T00:00:00Z", true},
		{"0001-01-01T00:00:00Z", true},
		{"2026-02-31T00:00:00Z", false},
		{"2026-02-30T00:00:00Z", false},
		{"2026-02-29T00:00:00Z", false},
		{"1900-02-29T00:00:00Z", false},
		{"2026-04-31T00:00:00Z", false},
		{"2026-06-31T00:00:00Z", false},
		{"2026-09-31T00:00:00Z", false},
		{"2026-11-31T00:00:00Z", false},
		{"0000-01-01T00:00:00Z", false},
		{"9999-99-99T99:99:99Z", false},
		{"not-a-date", false},
		{"", false},
	} {
		for i, guard := range guards {
			cmd := exec.Command("sh", "-c", guard)
			cmd.Env = append(os.Environ(), "checked="+tc.value, "scanned="+tc.value)
			err := cmd.Run()
			if tc.want && err != nil {
				t.Errorf("guard %d rejected genuine timestamp %q: %v (P0 makedatecal821)", i, tc.value, err)
			}
			if !tc.want && err == nil {
				t.Errorf("guard %d accepted impossible timestamp %q (P0 makedatecal821)", i, tc.value)
			}
		}
	}
	for _, tc := range []struct {
		name     string
		dateBody string
		wantOK   bool
		wantDate string
	}{
		{"feb 31 date", "echo 2026-02-31T04:55:00Z", false, "unknown"},
		{"non-leap feb 29 date", "echo 2026-02-29T04:55:00Z", false, "unknown"},
		{"apr 31 date", "echo 2026-04-31T04:55:00Z", false, "unknown"},
		{"year 0000 date", "echo 0000-01-01T00:00:00Z", false, "unknown"},
		{"leap feb 29 date", "echo 2024-02-29T04:55:00Z", true, "2024-02-29T04:55:00Z"},
		{"genuine date", "echo 2026-12-22T04:55:00Z", true, "2026-12-22T04:55:00Z"},
		{"absent date exit1", "exit 1", false, "unknown"},
		{"absent date empty exit0", "exit 0", false, "unknown"},
	} {
		dir := t.TempDir()
		makefile := filepath.Join(dir, "Makefile")
		if err := os.WriteFile(makefile, raw, 0o644); err != nil {
			t.Fatalf("%s: copy Makefile: %v", tc.name, err)
		}
		goStub := "#!/bin/sh\ncase \"$1\" in\nversion) echo \"go version go1.27.4 linux/amd64\" ;;\nrun) echo \"scan ok\" ;;\nesac\nexit 0\n"
		stubPath := filepath.Join(dir, "go-stub")
		if err := os.WriteFile(stubPath, []byte(goStub), 0o755); err != nil {
			t.Fatalf("%s: write stub go: %v", tc.name, err)
		}
		dateStub := "#!/bin/sh\n" + tc.dateBody + "\n"
		if err := os.WriteFile(filepath.Join(dir, "date"), []byte(dateStub), 0o755); err != nil {
			t.Fatalf("%s: write stub date: %v", tc.name, err)
		}
		run := func(args ...string) (string, int) {
			cmd := exec.Command("make", append([]string{"-f", makefile}, args...)...)
			cmd.Dir = dir
			cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"))
			outBytes, runErr := cmd.CombinedOutput()
			code := 0
			if runErr != nil {
				if exitErr, ok := runErr.(*exec.ExitError); ok {
					code = exitErr.ExitCode()
				} else {
					t.Fatalf("%s: run make %v: %v", tc.name, args, runErr)
				}
			}
			return string(outBytes), code
		}
		out, code := run("GO="+stubPath, "vulncheck")
		if tc.wantOK && code != 0 {
			t.Errorf("%s: make vulncheck exit %d, want 0:\n%s", tc.name, code, out)
		}
		if !tc.wantOK && code == 0 {
			t.Errorf("%s: make vulncheck exit 0, want nonzero (impossible timestamp provenance published green) (P0 makedatecal821):\n%s", tc.name, out)
		}
		// P1 finding 10 (makedate857): exit status alone does not
		// prove the generated manifest. Valid/leap dates must be
		// published as the scanned provenance; invalid/absent
		// provenance must publish no scanned line at all
		// (fail-closed before the echo), never a fake timestamp.
		manifest, _ := os.ReadFile(filepath.Join(dir, "vuln-inventory.md"))
		if tc.wantOK {
			if want := "- scanned (UTC): " + tc.wantDate + "\n"; !strings.Contains(string(manifest), want) {
				t.Errorf("%s: vuln-inventory.md lacks %q (P1 makedate857):\n%s", tc.name, want, manifest)
			}
		} else if strings.Contains(string(manifest), "- scanned (UTC):") {
			t.Errorf("%s: vuln-inventory.md publishes scanned provenance for invalid/absent date (P1 makedate857):\n%s", tc.name, manifest)
		}
		out, code = run("version")
		if code != 0 {
			t.Errorf("%s: make version exit %d, want 0:\n%s", tc.name, code, out)
		}
		if want := " built " + tc.wantDate + "\n"; !strings.HasSuffix(out, want) {
			t.Errorf("%s: make version output %q lacks suffix %q, impossible ldflags BuildDate published green (P0 makedatecal821)", tc.name, out, want)
		}
	}
}

// P0 (makeverdef824, maketagver819 residual): the Makefile
// VERSION_DEFAULT capture was unvalidated — greedy sed extracted
// the LAST quoted string on the `var Version` line with no shape
// check or single-line pin, so valid Go
// `var Version = "0.2.0-rc25" // pinned "not-a-version"` made
// `make version` publish `orion not-a-version` exit 0 while the
// binary reports 0.2.0-rc25 (probe-verified on main 349bdfa7).
// VERSION_DEFAULT now extracts the first quoted string and is
// exact-shape-or-unknown (single-line pinned, maketagver819
// pattern); genuine default byte-identical. Residual: install.sh
// echo mirror, shape-valid wrong default, explicit override.
func TestMakefileVersionDefaultGuardExactShape(t *testing.T) {
	repoRoot := installTestRepoRoot(t)
	raw, err := os.ReadFile(filepath.Join(repoRoot, "Makefile"))
	if err != nil {
		t.Fatalf("read Makefile: %v", err)
	}
	for _, tc := range []struct {
		name        string
		versionGo   string
		wantVersion string
	}{
		{"genuine default", "package version\n\nvar Version = \"0.2.0-rc25\"\n", "0.2.0-rc25"},
		{"genuine plain default", "package version\n\nvar Version = \"1.2.3\"\n", "1.2.3"},
		{"trailing quoted comment", "package version\n\nvar Version = \"0.2.0-rc25\" // pinned \"not-a-version\"\n", "0.2.0-rc25"},
		{"trailing quoted semver comment", "package version\n\nvar Version = \"0.2.0-rc25\" // was \"9.9.9\"\n", "0.2.0-rc25"},
		{"junk default", "package version\n\nvar Version = \"not-a-version\"\n", "unknown"},
		{"partial default", "package version\n\nvar Version = \"1.2\"\n", "unknown"},
		{"space default", "package version\n\nvar Version = \"0.2.0 rc25\"\n", "unknown"},
		{"multiline default", "package version\n\nvar Version = \"0.2.0-rc25\"\nvar Version = \"9.9.9-evil\"\n", "unknown"},
		{"no var line", "package version\n", "unknown"},
		{"unquoted default", "package version\n\nvar Version = dev\n", "unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			makefile := filepath.Join(dir, "Makefile")
			if err := os.WriteFile(makefile, raw, 0o644); err != nil {
				t.Fatalf("copy Makefile: %v", err)
			}
			if err := os.MkdirAll(filepath.Join(dir, "internal", "version"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "internal", "version", "version.go"), []byte(tc.versionGo), 0o644); err != nil {
				t.Fatal(err)
			}
			gitStub := "#!/bin/sh\ncase \"$1\" in\ndescribe) exit 1 ;;\nrev-parse) echo d85f458a ;;\n*) exit 1 ;;\nesac\nexit 0\n"
			if err := os.WriteFile(filepath.Join(dir, "git"), []byte(gitStub), 0o755); err != nil {
				t.Fatalf("write stub git: %v", err)
			}
			cmd := exec.Command("make", "-f", makefile, "version")
			cmd.Dir = dir
			cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"))
			out, runErr := cmd.CombinedOutput()
			if runErr != nil {
				t.Fatalf("make version failed (%v):\n%s", runErr, out)
			}
			if want := "orion " + tc.wantVersion + " commit d85f458a built "; !strings.HasPrefix(string(out), want) {
				t.Errorf("make version output %q lacks prefix %q, fake default version published green (P0 makeverdef824)", out, want)
			}
		})
	}
}

// P0 (makechkver828, instsanver827 Makefile mirror residual):
// check-version compared only awk field $2 against
// RELEASE_VERSION (makeverstat772 bound the exit status), so a
// stale binary from another commit carrying the tag version —
// or any program printing the right second field, or a correct
// line followed by junk — passed release-check green. Probe on
// main 647e03d4 (scratch repo tagged v9.9.9, HEAD c1676ba):
// `notorion 9.9.9 commit deadbee built 2000-01-01T00:00:00Z`,
// `orion 9.9.9 commit deadbee ...` and `orion 9.9.9` + junk line
// all exited 0 "matches tag". check-version now also fails on
// non-single-line output, field1 != orion, and (COMMIT known) a
// commit token that neither equals COMMIT (ldflags short) nor
// extends it with lower-hex only (full vcs.revision fallback).
// Built date is not bound: standalone check-version re-derives
// DATE at parse time, legitimately unlike the build-time date.
func TestMakefileCheckVersionBindsProvenance(t *testing.T) {
	repoRoot := installTestRepoRoot(t)
	raw, err := os.ReadFile(filepath.Join(repoRoot, "Makefile"))
	if err != nil {
		t.Fatalf("read Makefile: %v", err)
	}
	dir := t.TempDir()
	makefile := filepath.Join(dir, "Makefile")
	if err := os.WriteFile(makefile, raw, 0o644); err != nil {
		t.Fatalf("copy Makefile: %v", err)
	}
	for _, args := range [][]string{
		{"init", "-q"},
		{"add", "Makefile"},
		{"-c", "user.email=nova@orion.local", "-c", "user.name=Nova", "commit", "-qm", "x"},
		{"tag", "v9.9.9"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	shortCmd := exec.Command("git", "rev-parse", "--short", "HEAD")
	shortCmd.Dir = dir
	shortOut, err := shortCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git rev-parse --short HEAD: %v\n%s", err, shortOut)
	}
	short := strings.TrimSpace(string(shortOut))
	full := short + strings.Repeat("0", 40-len(short))
	for _, tc := range []struct {
		name string
		line string
		want int // 0 = gate must pass, 1 = gate must fail
	}{
		{"genuine short commit passes", "orion 9.9.9 commit " + short + " built 2026-12-21T00:00:00Z", 0},
		{"dirty marker passes", "orion 9.9.9 commit " + short + " dirty built 2026-12-21T00:00:00Z", 0},
		{"full vcs revision passes", "orion 9.9.9 commit " + full, 0},
		{"wrong program fails", "notorion 9.9.9 commit " + short + " built 2026-12-21T00:00:00Z", 1},
		{"wrong commit fails", "orion 9.9.9 commit deadbee built 2000-01-01T00:00:00Z", 1},
		{"commit token with junk suffix fails", "orion 9.9.9 commit " + short + "junk built 2026-12-21T00:00:00Z", 1},
		{"missing commit token fails", "orion 9.9.9 built 2026-12-21T00:00:00Z", 1},
		{"multiline junk fails", "orion 9.9.9 commit " + short + "\njunk", 1},
	} {
		body := "#!/bin/sh\nprintf '%s\\n' '" + tc.line + "'\nexit 0\n"
		if err := os.MkdirAll(filepath.Join(dir, "bin"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "bin", "orion"), []byte(body), 0o755); err != nil {
			t.Fatalf("%s: write bin/orion: %v", tc.name, err)
		}
		out, code := makeTestRun(t, dir, makefile, "check-version")
		if tc.want == 0 && code != 0 {
			t.Errorf("%s: make check-version exit %d, want 0:\n%s", tc.name, code, out)
		}
		if tc.want != 0 && code == 0 {
			t.Errorf("%s: make check-version exit 0, want nonzero (version field matched but provenance did not) (P0 makechkver828):\n%s", tc.name, out)
		}
	}
}

// P0 (makerelovr832, makeldovr830 residual): makeldovr830
// post-validated COMMIT/DATE/TAG_VERSION overrides, but
// VERSION_DEFAULT/EFFECTIVE_VERSION/RELEASE_TAG/RELEASE_VERSION/
// LDFLAGS/VERSION_PKG stayed plain `:=`, so a command-line
// assignment overrode them entirely (probe on main 97348d6c:
// VERSION_DEFAULT=not-a-version and EFFECTIVE_VERSION=not-a-version
// published `orion not-a-version` exit 0; RELEASE_TAG=9.9.9 (no v)
// passed check-version on untagged HEAD; LDFLAGS=-X ...Version=
// 9.9.9-fake baked into build lines). Now VERSION_DEFAULT is
// exact-shape-or-unknown, RELEASE_TAG exact v+shape-or-empty, and
// EFFECTIVE_VERSION/RELEASE_VERSION/LDFLAGS/VERSION_PKG are
// re-derived with `override` from validated values, so the
// command-line value is ignored. Genuine VERSION_DEFAULT honoured.
// Residual: shape-valid forged RELEASE_TAG/COMMIT/TAG_VERSION,
// GOFLAGS=-ldflags, CHECK_BIN seam, install.sh mirror.
func TestMakefileReleaseOverrideNeverFalseGreen(t *testing.T) {
	repoRoot := installTestRepoRoot(t)
	raw, err := os.ReadFile(filepath.Join(repoRoot, "Makefile"))
	if err != nil {
		t.Fatalf("read Makefile: %v", err)
	}
	setup := func(t *testing.T) (string, string) {
		t.Helper()
		dir := t.TempDir()
		if err := os.Chmod(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		makefile := filepath.Join(dir, "Makefile")
		if err := os.WriteFile(makefile, raw, 0o644); err != nil {
			t.Fatalf("copy Makefile: %v", err)
		}
		if err := os.MkdirAll(filepath.Join(dir, "internal", "version"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "internal", "version", "version.go"), []byte("package version\n\nvar Version = \"0.2.0-rc25\"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		gitStub := "#!/bin/sh\ncase \"$1\" in\nrev-parse) echo d85f458a ;;\n*) exit 1 ;;\nesac\nexit 0\n"
		if err := os.WriteFile(filepath.Join(dir, "git"), []byte(gitStub), 0o755); err != nil {
			t.Fatalf("write stub git: %v", err)
		}
		return dir, makefile
	}
	run := func(t *testing.T, dir, makefile string, args ...string) (string, int) {
		t.Helper()
		cmd := exec.Command("make", append([]string{"-f", makefile}, args...)...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"))
		out, runErr := cmd.CombinedOutput()
		code := 0
		if runErr != nil {
			if exitErr, ok := runErr.(*exec.ExitError); ok {
				code = exitErr.ExitCode()
			} else {
				t.Fatalf("run make %v: %v", args, runErr)
			}
		}
		return string(out), code
	}
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"junk version default", []string{"VERSION_DEFAULT=not-a-version"}, "orion unknown commit d85f458a built 2026-12-21T20:08:44Z\n"},
		{"empty version default", []string{"VERSION_DEFAULT="}, "orion unknown commit d85f458a built 2026-12-21T20:08:44Z\n"},
		{"partial version default", []string{"VERSION_DEFAULT=1.2"}, "orion unknown commit d85f458a built 2026-12-21T20:08:44Z\n"},
		{"genuine version default honoured", []string{"VERSION_DEFAULT=9.9.9-rc1"}, "orion 9.9.9-rc1 commit d85f458a built 2026-12-21T20:08:44Z\n"},
		{"junk effective version ignored", []string{"EFFECTIVE_VERSION=not-a-version"}, "orion 0.2.0-rc25 commit d85f458a built 2026-12-21T20:08:44Z\n"},
		{"shape-valid effective version ignored", []string{"EFFECTIVE_VERSION=9.9.9"}, "orion 0.2.0-rc25 commit d85f458a built 2026-12-21T20:08:44Z\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, makefile := setup(t)
			args := append(append([]string{}, tc.args...), "DATE=2026-12-21T20:08:44Z", "version")
			out, code := run(t, dir, makefile, args...)
			if code != 0 {
				t.Fatalf("make version exit %d, want 0:\n%s", code, out)
			}
			if out != tc.want {
				t.Errorf("make version output %q, want %q, explicit override published fake provenance green (P0 makerelovr832)", out, tc.want)
			}
		})
	}
	t.Run("ldflags and version pkg override ignored", func(t *testing.T) {
		dir, makefile := setup(t)
		// makeflags844: dry-run is refused fail-closed, so
		// inspect the derived LDFLAGS via an --eval probe
		// target instead of `make -n build`.
		out, code := run(t, dir, makefile,
			"--eval", `probe832:;@echo "LDFLAGS=[$(LDFLAGS)] VERSION_PKG=[$(VERSION_PKG)]"`,
			"LDFLAGS=-X github.com/irfan/orion/internal/version.Version=9.9.9-fake",
			"VERSION_PKG=evil.example/pkg", "DATE=2026-12-21T20:08:44Z", "probe832")
		if code != 0 {
			t.Fatalf("make probe832 exit %d, want 0:\n%s", code, out)
		}
		if strings.Contains(out, "9.9.9-fake") || strings.Contains(out, "evil.example") {
			t.Errorf("make probe832 honoured LDFLAGS/VERSION_PKG override, fake provenance baked green (P0 makerelovr832):\n%s", out)
		}
		if !strings.Contains(out, "-X github.com/irfan/orion/internal/version.Commit=d85f458a") {
			t.Errorf("make probe832 lacks derived ldflags provenance (P0 makerelovr832):\n%s", out)
		}
	})
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"release tag without v fails", []string{"RELEASE_TAG=9.9.9"}},
		{"junk release tag fails", []string{"RELEASE_TAG=garbage"}},
		{"partial release tag fails", []string{"RELEASE_TAG=v9.9"}},
		{"release version override cannot rescue junk tag", []string{"RELEASE_TAG=garbage", "RELEASE_VERSION=9.9.9"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, makefile := setup(t)
			fake := "#!/bin/sh\necho \"orion 9.9.9 commit d85f458a built 2026-12-21T20:08:44Z\"\n"
			if err := os.MkdirAll(filepath.Join(dir, "bin"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "bin", "orion"), []byte(fake), 0o755); err != nil {
				t.Fatal(err)
			}
			args := append(append([]string{}, tc.args...), "check-version")
			out, code := run(t, dir, makefile, args...)
			if code == 0 {
				t.Errorf("make check-version exit 0 on untagged HEAD with forged tag override, want nonzero (P0 makerelovr832):\n%s", out)
			}
		})
	}
}

// P0 (makegoflags834, makerelovr832 residual): every Makefile
// provenance capture/override was guarded, but the environment
// still reached the go tool itself. GOFLAGS=-ldflags=-X=.../
// version.Version=9.9.9-fake stamps any go build that passes no
// -ldflags of its own — probe-verified on main 70d24523: the
// release-check plain-build leg (no -ldflags) reported
// `orion 9.9.9-fake` exit 0, so forging to the CHANGELOG want
// masks the stale source-default drift (F-A6-P2-16) that leg
// exists to catch, and GOFLAGS=-run/-skip/-tags silently
// reshapes the test legs the inventory then certifies. The
// GOENV file is a second source (empty env GOFLAGS does not
// override GOENV GOFLAGS; GOENV=off + GOFLAGS= empty does).
// The Makefile now pins override GOFLAGS empty + GOENV=off,
// both exported, neutralising env, GOENV file and command-line
// make GOFLAGS=/GOENV= for every recipe. Residual: install.sh
// mirror, CHECK_BIN seam; GOENV-reliant hosts (private GOPROXY
// in GOENV) fail closed red, never green.
func TestMakefileGoflagsGoenvNeverFalseGreen(t *testing.T) {
	repoRoot := installTestRepoRoot(t)
	raw, err := os.ReadFile(filepath.Join(repoRoot, "Makefile"))
	if err != nil {
		t.Fatalf("read Makefile: %v", err)
	}
	setup := func(t *testing.T) (string, string) {
		t.Helper()
		dir := t.TempDir()
		if err := os.Chmod(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		makefile := filepath.Join(dir, "Makefile")
		if err := os.WriteFile(makefile, raw, 0o644); err != nil {
			t.Fatalf("copy Makefile: %v", err)
		}
		if err := os.MkdirAll(filepath.Join(dir, "internal", "version"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "internal", "version", "version.go"), []byte("package version\n\nvar Version = \"0.2.0-rc25\"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		gitStub := "#!/bin/sh\ncase \"$1\" in\nrev-parse) echo d85f458a ;;\n*) exit 1 ;;\nesac\nexit 0\n"
		if err := os.WriteFile(filepath.Join(dir, "git"), []byte(gitStub), 0o755); err != nil {
			t.Fatalf("write stub git: %v", err)
		}
		return dir, makefile
	}
	// probe834 prints the recipe-shell GOFLAGS/GOENV the go tool
	// would inherit; want is the hermetic pair in every case.
	const probe = `probe834:;@echo "GOFLAGS=[$${GOFLAGS-unset}] GOENV=[$${GOENV-unset}]"`
	const want = "GOFLAGS=[] GOENV=[off]\n"
	forged := "-ldflags=-X=github.com/irfan/orion/internal/version.Version=9.9.9-fake"
	for _, tc := range []struct {
		name string
		env  func(dir string) []string
		args func(dir string) []string
	}{
		{"clean env hermetic", func(string) []string { return nil }, nil},
		{"env GOFLAGS forged", func(string) []string { return []string{"GOFLAGS=" + forged} }, nil},
		{"env GOFLAGS run-filter", func(string) []string { return []string{"GOFLAGS=-run=^$"} }, nil},
		{"env GOENV forged file", func(dir string) []string {
			return []string{"GOENV=" + filepath.Join(dir, "goenv-forged")}
		}, nil},
		{"command-line GOFLAGS GOENV forged", func(string) []string { return nil },
			func(dir string) []string {
				return []string{"GOFLAGS=" + forged, "GOENV=" + filepath.Join(dir, "goenv-forged")}
			}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, makefile := setup(t)
			if err := os.WriteFile(filepath.Join(dir, "goenv-forged"),
				[]byte("GOFLAGS="+forged+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			var extra []string
			if tc.args != nil {
				extra = tc.args(dir)
			}
			args := append([]string{"-f", makefile, "--eval", probe}, extra...)
			args = append(args, "probe834")
			cmd := exec.Command("make", args...)
			cmd.Dir = dir
			env := []string{"PATH=" + dir + ":" + os.Getenv("PATH"), "HOME=" + dir}
			for _, e := range os.Environ() {
				if strings.HasPrefix(e, "GOFLAGS=") || strings.HasPrefix(e, "GOENV=") ||
					strings.HasPrefix(e, "PATH=") || strings.HasPrefix(e, "HOME=") {
					continue
				}
				env = append(env, e)
			}
			cmd.Env = append(env, tc.env(dir)...)
			out, runErr := cmd.CombinedOutput()
			if runErr != nil {
				t.Fatalf("make probe834: %v\n%s", runErr, out)
			}
			if string(out) != want {
				t.Errorf("recipe env %q, want %q, forged GOFLAGS/GOENV reaches go tool green (P0 makegoflags834)", out, want)
			}
		})
	}
}

// P0 (gotoolchain838, makegoflags834 residual): GOFLAGS/GOENV
// are pinned, but GOTOOLCHAIN reached the go tool itself.
// Probe on main 0edb5346 (scratch module, local go1.27.4,
// GOFLAGS= GOENV=off GOWORK=off): GOTOOLCHAIN=go1.27.5+path
// with a forged go1.27.5 first on PATH made the real go tool
// exec the forged binary as its toolchain — `go list` and
// `go test ./...` exited 0 printing forged output, so every
// Makefile gate (and the inventory certifying it) can be
// forged green wholesale. Same-version +path does not switch;
// a higher version does. Env GOTOOLCHAIN also reaches the
// parse-time `go version` GO-resolution shells above the
// GOFLAGS pin. GOWORK source-reshape probed red/by-design on
// this zero-dependency module (replace-all red, versioned
// replace ignored, use-copy-only red, duplicate module red),
// but workspace mode itself is unpinned hermeticity debt:
// stray go.work discovery, future-dependency replace, and
// go.work go/toolchain lines feeding the switch. The Makefile
// now pins override GOTOOLCHAIN=local + GOWORK=off, exported,
// before GO resolution, neutralising env and command-line
// make GOTOOLCHAIN=/GOWORK= for every recipe; $(shell)
// inherits make's original environment, so the GO-resolution
// shells carry the pair as an explicit prefix. Residual:
// install.sh mirror; forged `go` on PATH /
// explicit GO= (operator seam); local go older than go.mod
// fails closed red, never green.
func TestMakefileGotoolchainGoworkNeverFalseGreen(t *testing.T) {
	repoRoot := installTestRepoRoot(t)
	raw, err := os.ReadFile(filepath.Join(repoRoot, "Makefile"))
	if err != nil {
		t.Fatalf("read Makefile: %v", err)
	}
	setup := func(t *testing.T) (string, string) {
		t.Helper()
		dir := t.TempDir()
		if err := os.Chmod(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		makefile := filepath.Join(dir, "Makefile")
		if err := os.WriteFile(makefile, raw, 0o644); err != nil {
			t.Fatalf("copy Makefile: %v", err)
		}
		if err := os.MkdirAll(filepath.Join(dir, "internal", "version"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "internal", "version", "version.go"), []byte("package version\n\nvar Version = \"0.2.0-rc25\"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		gitStub := "#!/bin/sh\ncase \"$1\" in\nrev-parse) echo d85f458a ;;\n*) exit 1 ;;\nesac\nexit 0\n"
		if err := os.WriteFile(filepath.Join(dir, "git"), []byte(gitStub), 0o755); err != nil {
			t.Fatalf("write stub git: %v", err)
		}
		return dir, makefile
	}
	// probe838 prints the recipe-shell GOTOOLCHAIN/GOWORK the go
	// tool would inherit; want is the hermetic pair in every case.
	const probe = `probe838:;@echo "GOTOOLCHAIN=[$${GOTOOLCHAIN-unset}] GOWORK=[$${GOWORK-unset}]"`
	const want = "GOTOOLCHAIN=[local] GOWORK=[off]\n"
	for _, tc := range []struct {
		name string
		env  func(dir string) []string
		args func(dir string) []string
	}{
		{"clean env hermetic", func(string) []string { return nil }, nil},
		{"env GOTOOLCHAIN forged path switch", func(string) []string {
			return []string{"GOTOOLCHAIN=go1.27.5+path"}
		}, nil},
		{"env GOWORK forged file", func(dir string) []string {
			return []string{"GOWORK=" + filepath.Join(dir, "go.work-forged")}
		}, nil},
		{"command-line GOTOOLCHAIN GOWORK forged", func(string) []string { return nil },
			func(dir string) []string {
				return []string{"GOTOOLCHAIN=go1.27.5+path", "GOWORK=" + filepath.Join(dir, "go.work-forged")}
			}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, makefile := setup(t)
			var extra []string
			if tc.args != nil {
				extra = tc.args(dir)
			}
			args := append([]string{"-f", makefile, "--eval", probe}, extra...)
			args = append(args, "probe838")
			cmd := exec.Command("make", args...)
			cmd.Dir = dir
			env := []string{"PATH=" + dir + ":" + os.Getenv("PATH"), "HOME=" + dir}
			for _, e := range os.Environ() {
				if strings.HasPrefix(e, "GOTOOLCHAIN=") || strings.HasPrefix(e, "GOWORK=") ||
					strings.HasPrefix(e, "PATH=") || strings.HasPrefix(e, "HOME=") {
					continue
				}
				env = append(env, e)
			}
			cmd.Env = append(env, tc.env(dir)...)
			out, runErr := cmd.CombinedOutput()
			if runErr != nil {
				t.Fatalf("make probe838: %v\n%s", runErr, out)
			}
			if string(out) != want {
				t.Errorf("recipe env %q, want %q, forged GOTOOLCHAIN/GOWORK reaches go tool green (P0 gotoolchain838)", out, want)
			}
		})
	}
}

// P0 (checkbin836, makegoflags834/makerelovr832 residual):
// CHECK_BIN ?= $(BIN_DIR)/orion let check-version certify a
// binary release-check never built. Probe on main ed2d7499
// (scratch repo tagged v9.9.9, stale bin/orion reporting
// 0.0.0-stale): default check-version failed, but
// CHECK_BIN=fake-orion — command-line AND environment —
// printing the exact tag line + HEAD commit exited 0 green,
// so the release gate passed while the built pair was
// stale. CHECK_BIN is now re-derived with override from
// BIN_DIR (makerelovr832 pattern); env/command-line values
// are ignored and check-version always runs the built pair.
// No CHECK_BIN use in CI/docs/scripts. Residual: BIN_DIR
// pointing elsewhere (build writes there too, so
// release-check stays consistent; standalone check-version
// is not the full gate), shape-valid forged version line.
func TestMakefileCheckBinNeverFalseGreen(t *testing.T) {
	repoRoot := installTestRepoRoot(t)
	raw, err := os.ReadFile(filepath.Join(repoRoot, "Makefile"))
	if err != nil {
		t.Fatalf("read Makefile: %v", err)
	}
	setup := func(t *testing.T, binLine string) (string, string) {
		t.Helper()
		dir := t.TempDir()
		if err := os.Chmod(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		makefile := filepath.Join(dir, "Makefile")
		if err := os.WriteFile(makefile, raw, 0o644); err != nil {
			t.Fatalf("copy Makefile: %v", err)
		}
		for _, args := range [][]string{
			{"init", "-q"},
			{"add", "Makefile"},
			{"-c", "user.email=nova@orion.local", "-c", "user.name=Nova", "commit", "-qm", "x"},
			{"tag", "v9.9.9"},
		} {
			cmd := exec.Command("git", args...)
			cmd.Dir = dir
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v\n%s", args, err, out)
			}
		}
		shortCmd := exec.Command("git", "rev-parse", "--short", "HEAD")
		shortCmd.Dir = dir
		shortOut, err := shortCmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git rev-parse --short HEAD: %v\n%s", err, shortOut)
		}
		short := strings.TrimSpace(string(shortOut))
		if err := os.MkdirAll(filepath.Join(dir, "bin"), 0o755); err != nil {
			t.Fatal(err)
		}
		stale := "#!/bin/sh\necho \"orion 0.0.0-stale commit deadbee\"\n"
		if binLine != "" {
			stale = "#!/bin/sh\necho \"orion 9.9.9 commit " + short + " built 2026-12-21T00:00:00Z\"\n"
		}
		if err := os.WriteFile(filepath.Join(dir, "bin", "orion"), []byte(stale), 0o755); err != nil {
			t.Fatal(err)
		}
		fake := "#!/bin/sh\necho \"orion 9.9.9 commit " + short + " built 2026-12-21T00:00:00Z\"\n"
		if err := os.WriteFile(filepath.Join(dir, "fake-orion"), []byte(fake), 0o755); err != nil {
			t.Fatal(err)
		}
		return dir, makefile
	}
	for _, tc := range []struct {
		name    string
		binLine string
		args    []string
		env     []string
		want    int // 0 = gate must pass, 1 = gate must fail
	}{
		{"command-line CHECK_BIN cannot rescue stale pair", "", []string{"CHECK_BIN=fake-orion", "check-version"}, nil, 1},
		{"environment CHECK_BIN cannot rescue stale pair", "", []string{"check-version"}, []string{"CHECK_BIN=fake-orion"}, 1},
		{"empty CHECK_BIN cannot rescue stale pair", "", []string{"CHECK_BIN=", "check-version"}, nil, 1},
		{"genuine pair passes, CHECK_BIN ignored", "genuine", []string{"CHECK_BIN=fake-orion", "check-version"}, nil, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, makefile := setup(t, tc.binLine)
			cmd := exec.Command("make", append([]string{"-f", makefile}, tc.args...)...)
			cmd.Dir = dir
			cmd.Env = append(os.Environ(), tc.env...)
			out, runErr := cmd.CombinedOutput()
			code := 0
			if runErr != nil {
				if exitErr, ok := runErr.(*exec.ExitError); ok {
					code = exitErr.ExitCode()
				} else {
					t.Fatalf("run make %v: %v", tc.args, runErr)
				}
			}
			if tc.want == 0 && code != 0 {
				t.Errorf("make check-version exit %d, want 0:\n%s", code, out)
			}
			if tc.want != 0 && code == 0 {
				t.Errorf("make check-version exit 0, want nonzero (CHECK_BIN certified a binary release-check never built while bin/orion was stale) (P0 checkbin836):\n%s", out)
			}
		})
	}
}

// P0 (maketarget840, gotoolchain838 class): GOFLAGS/GOENV/
// GOTOOLCHAIN/GOWORK are pinned, but GOOS/GOARCH still
// reached the go tool. Probe on main a17f3ec0 (x86_64, real
// go1.27.4): GOARCH=arm64 make build exited 0 green while
// producing an aarch64 orion/oriond/orion-seccomp triple
// that cannot execute on the host (exec format error,
// exit 126) — a deploy pair certified by a green gate,
// dead on arrival; vet/test legs likewise reshape to the
// foreign arch's build tags. GOOS=windows is red/by-design
// (syscall constants undefined). The Makefile now pins
// override GOOS/GOARCH empty, exported (empty resolves to
// the native target, go env verified; GOENV=off already
// pinned), neutralising env and command-line make
// GOOS=/GOARCH= for every recipe. Residual: install.sh +
// ci.yml mirrors; direct cross-compile outside make
// (operator seam, unchanged).
func TestMakefileGoosGoarchNeverFalseGreen(t *testing.T) {
	repoRoot := installTestRepoRoot(t)
	raw, err := os.ReadFile(filepath.Join(repoRoot, "Makefile"))
	if err != nil {
		t.Fatalf("read Makefile: %v", err)
	}
	setup := func(t *testing.T) (string, string) {
		t.Helper()
		dir := t.TempDir()
		if err := os.Chmod(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		makefile := filepath.Join(dir, "Makefile")
		if err := os.WriteFile(makefile, raw, 0o644); err != nil {
			t.Fatalf("copy Makefile: %v", err)
		}
		if err := os.MkdirAll(filepath.Join(dir, "internal", "version"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "internal", "version", "version.go"), []byte("package version\n\nvar Version = \"0.2.0-rc25\"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		gitStub := "#!/bin/sh\ncase \"$1\" in\nrev-parse) echo d85f458a ;;\n*) exit 1 ;;\nesac\nexit 0\n"
		if err := os.WriteFile(filepath.Join(dir, "git"), []byte(gitStub), 0o755); err != nil {
			t.Fatalf("write stub git: %v", err)
		}
		return dir, makefile
	}
	// probe840 prints the recipe-shell GOOS/GOARCH the go
	// tool would inherit; want is the hermetic pair (empty =
	// native target) in every case.
	const probe = `probe840:;@echo "GOOS=[$${GOOS-unset}] GOARCH=[$${GOARCH-unset}]"`
	const want = "GOOS=[] GOARCH=[]\n"
	for _, tc := range []struct {
		name string
		env  []string
		args []string
	}{
		{"clean env hermetic", nil, nil},
		{"env GOARCH forged cross", []string{"GOARCH=arm64"}, nil},
		{"env GOOS GOARCH forged cross", []string{"GOOS=windows", "GOARCH=arm64"}, nil},
		{"command-line GOOS GOARCH forged", nil,
			[]string{"GOOS=windows", "GOARCH=arm64"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, makefile := setup(t)
			args := append([]string{"-f", makefile, "--eval", probe}, tc.args...)
			args = append(args, "probe840")
			cmd := exec.Command("make", args...)
			cmd.Dir = dir
			env := []string{"PATH=" + dir + ":" + os.Getenv("PATH"), "HOME=" + dir}
			for _, e := range os.Environ() {
				if strings.HasPrefix(e, "GOOS=") || strings.HasPrefix(e, "GOARCH=") ||
					strings.HasPrefix(e, "PATH=") || strings.HasPrefix(e, "HOME=") {
					continue
				}
				env = append(env, e)
			}
			cmd.Env = append(env, tc.env...)
			out, runErr := cmd.CombinedOutput()
			if runErr != nil {
				t.Fatalf("make probe840: %v\n%s", runErr, out)
			}
			if string(out) != want {
				t.Errorf("recipe env %q, want %q, forged GOOS/GOARCH reaches go tool green (P0 maketarget840)", out, want)
			}
		})
	}
}

// P0 (makeflags844): MAKEFLAGS/GNUMAKEFLAGS reached make
// itself before any hermetic pin. Probe on main d8a840ec:
// MAKEFLAGS=-n make build exited 0 with bin/ never
// created; -i ran a failing recipe and ignored its
// failure (exit 0); -t skipped it (exit 0). Every gate
// could be certified green by environment alone. The
// Makefile now refuses the n/i/t/q short-flag cluster at
// parse time; legitimate flags (-j) still run.
func TestMakefileMakeflagsNeverFalseGreen(t *testing.T) {
	repoRoot := installTestRepoRoot(t)
	raw, err := os.ReadFile(filepath.Join(repoRoot, "Makefile"))
	if err != nil {
		t.Fatalf("read Makefile: %v", err)
	}
	setup := func(t *testing.T) (string, string) {
		t.Helper()
		dir := t.TempDir()
		if err := os.Chmod(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		makefile := filepath.Join(dir, "Makefile")
		if err := os.WriteFile(makefile, raw, 0o644); err != nil {
			t.Fatalf("copy Makefile: %v", err)
		}
		if err := os.MkdirAll(filepath.Join(dir, "internal", "version"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "internal", "version", "version.go"), []byte("package version\n\nvar Version = \"0.2.0-rc25\"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		gitStub := "#!/bin/sh\ncase \"$1\" in\nrev-parse) echo d85f458a ;;\n*) exit 1 ;;\nesac\nexit 0\n"
		if err := os.WriteFile(filepath.Join(dir, "git"), []byte(gitStub), 0o755); err != nil {
			t.Fatalf("write stub git: %v", err)
		}
		return dir, makefile
	}
	// probe844 is a failing recipe: honest make runs it and
	// exits nonzero with the marker on its own line.
	const probe = `probe844:;@echo PROBE844-RAN; exit 1`
	for _, tc := range []struct {
		name   string
		env    []string
		args   []string
		refuse bool
	}{
		{"clean env recipe runs and fails honest", nil, nil, false},
		{"env MAKEFLAGS dry-run refused", []string{"MAKEFLAGS=-n"}, nil, true},
		{"env MAKEFLAGS ignore-errors refused", []string{"MAKEFLAGS=-i"}, nil, true},
		{"env MAKEFLAGS touch refused", []string{"MAKEFLAGS=-t"}, nil, true},
		{"env MAKEFLAGS cluster refused", []string{"MAKEFLAGS=-kn"}, nil, true},
		{"env MAKEFLAGS long ignore-errors refused", []string{"MAKEFLAGS=--ignore-errors"}, nil, true},
		{"env GNUMAKEFLAGS dry-run refused", []string{"GNUMAKEFLAGS=-n"}, nil, true},
		{"command-line dry-run refused", nil, []string{"-n"}, true},
		{"env MAKEFLAGS jobs still runs", []string{"MAKEFLAGS=-j2"}, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, makefile := setup(t)
			args := append([]string{"-f", makefile, "--eval", probe}, tc.args...)
			args = append(args, "probe844")
			cmd := exec.Command("make", args...)
			cmd.Dir = dir
			env := []string{"PATH=" + dir + ":" + os.Getenv("PATH"), "HOME=" + dir}
			for _, e := range os.Environ() {
				if strings.HasPrefix(e, "MAKEFLAGS=") || strings.HasPrefix(e, "GNUMAKEFLAGS=") ||
					strings.HasPrefix(e, "PATH=") || strings.HasPrefix(e, "HOME=") {
					continue
				}
				env = append(env, e)
			}
			cmd.Env = append(env, tc.env...)
			out, runErr := cmd.CombinedOutput()
			code := 0
			if runErr != nil {
				if exitErr, ok := runErr.(*exec.ExitError); ok {
					code = exitErr.ExitCode()
				} else {
					t.Fatalf("run make %v: %v", args, runErr)
				}
			}
			ran := strings.Contains(string(out), "\nPROBE844-RAN\n") ||
				strings.HasPrefix(string(out), "PROBE844-RAN\n")
			if code == 0 {
				t.Errorf("make probe844 exit 0, failing recipe certified green (P0 makeflags844):\n%s", out)
			}
			if tc.refuse {
				if ran {
					t.Errorf("make probe844 recipe ran despite refused flags (P0 makeflags844):\n%s", out)
				}
				if !strings.Contains(string(out), "makeflags844") {
					t.Errorf("make probe844 refusal lacks makeflags844 guard message:\n%s", out)
				}
			} else if !ran {
				t.Errorf("make probe844 recipe did not run, legitimate flags broken (P0 makeflags844):\n%s", out)
			}
		})
	}
}

// P0 (makegoroot845, makeflags844 residual): GOFLAGS/GOENV/
// GOTOOLCHAIN/GOWORK/GOOS/GOARCH are pinned, but GOROOT
// still reached the go tool itself. Probe on main d8a840ec
// (real go1.27.4, scratch module): GOROOT=<forged> go env
// GOROOT reported the forged root and go build resolved
// std under it (package fmt is not in std
// (<forged>/src/fmt)), so a planted forged root (patched
// stdlib/pkg/tool) is what every gate compiles and tests
// with while provenance prints the resolved go version.
// Stub-go env-recording on the main Makefile: env GOROOT
// reached the recipe shell and all 4 parse-time go version
// shells; command-line make GOROOT= reached the recipe.
// Empty GOROOT resolves to the go binary's baked-in root
// (go env verified), but a GOENV-file GOROOT beats empty
// env GOROOT, so the pin depends on the already-pinned
// GOENV=off and the parse-time shells (which inherit
// make's original environment) carry both explicitly.
// The Makefile now pins override GOROOT empty, exported,
// ahead of the GO-resolution shells. Residual: install.sh
// + ci.yml mirrors; forged go on PATH / explicit GO=
// (operator seam); GOROOT-reliant hosts (go binary moved
// from its baked root) fail closed red, never green.
func TestMakefileGorootNeverFalseGreen(t *testing.T) {
	repoRoot := installTestRepoRoot(t)
	raw, err := os.ReadFile(filepath.Join(repoRoot, "Makefile"))
	if err != nil {
		t.Fatalf("read Makefile: %v", err)
	}
	setup := func(t *testing.T) (string, string, string) {
		t.Helper()
		dir := t.TempDir()
		if err := os.Chmod(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		makefile := filepath.Join(dir, "Makefile")
		if err := os.WriteFile(makefile, raw, 0o644); err != nil {
			t.Fatalf("copy Makefile: %v", err)
		}
		if err := os.MkdirAll(filepath.Join(dir, "internal", "version"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "internal", "version", "version.go"), []byte("package version\n\nvar Version = \"0.2.0-rc25\"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		gitStub := "#!/bin/sh\ncase \"$1\" in\nrev-parse) echo d85f458a ;;\n*) exit 1 ;;\nesac\nexit 0\n"
		if err := os.WriteFile(filepath.Join(dir, "git"), []byte(gitStub), 0o755); err != nil {
			t.Fatalf("write stub git: %v", err)
		}
		// Stub go: log the GOROOT/GOENV every invocation
		// (parse-time go version shells) was made with.
		log := filepath.Join(dir, "go-env.log")
		goStub := "#!/bin/sh\necho \"GOROOT=[${GOROOT-unset}] GOENV=[${GOENV-unset}]\" >> \"" + log + "\"\necho \"go version go1.27.4 linux/amd64\"\nexit 0\n"
		if err := os.WriteFile(filepath.Join(dir, "go"), []byte(goStub), 0o755); err != nil {
			t.Fatalf("write stub go: %v", err)
		}
		return dir, makefile, log
	}
	// probe845 prints the recipe-shell GOROOT/GOENV the go
	// tool would inherit; want is the hermetic pair (empty
	// GOROOT = baked-in root, GOENV=off closes the file
	// source) in every case, for the recipe and for every
	// parse-time stub-go invocation.
	const probe = `probe845:;@echo "GOROOT=[$${GOROOT-unset}] GOENV=[$${GOENV-unset}]"`
	const want = "GOROOT=[] GOENV=[off]\n"
	const wantLog = "GOROOT=[] GOENV=[off]"
	for _, tc := range []struct {
		name  string
		env   []string
		args  []string
		goenv bool
	}{
		{"clean env hermetic", nil, nil, false},
		{"env GOROOT forged root", []string{"GOROOT=/tmp/evil-goroot845"}, nil, false},
		{"command-line GOROOT forged root", nil,
			[]string{"GOROOT=/tmp/evil-goroot845"}, false},
		{"env GOENV file GOROOT forged root", nil, nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, makefile, log := setup(t)
			args := append([]string{"-f", makefile, "--eval", probe}, tc.args...)
			args = append(args, "probe845")
			cmd := exec.Command("make", args...)
			cmd.Dir = dir
			env := []string{"PATH=" + dir + ":" + os.Getenv("PATH"), "HOME=" + dir}
			for _, e := range os.Environ() {
				if strings.HasPrefix(e, "GOROOT=") || strings.HasPrefix(e, "GOENV=") ||
					strings.HasPrefix(e, "PATH=") || strings.HasPrefix(e, "HOME=") {
					continue
				}
				env = append(env, e)
			}
			cmd.Env = append(env, tc.env...)
			if tc.goenv {
				goenvFile := filepath.Join(dir, "goenv")
				if err := os.WriteFile(goenvFile, []byte("GOROOT=/tmp/evil-goroot845\n"), 0o644); err != nil {
					t.Fatal(err)
				}
				cmd.Env = append(cmd.Env, "GOENV="+goenvFile)
			}
			out, runErr := cmd.CombinedOutput()
			if runErr != nil {
				t.Fatalf("make probe845: %v\n%s", runErr, out)
			}
			if string(out) != want {
				t.Errorf("recipe env %q, want %q, forged GOROOT reaches go tool green (P0 makegoroot845)", out, want)
			}
			got, err := os.ReadFile(log)
			if err != nil {
				t.Fatalf("read stub go env log: %v\n%s", err, out)
			}
			lines := strings.Split(strings.TrimSpace(string(got)), "\n")
			if len(lines) != 4 {
				t.Fatalf("stub go invoked %d times, want 4 parse-time go version shells\nlog: %s\n%s", len(lines), got, out)
			}
			for _, line := range lines {
				if line != wantLog {
					t.Errorf("parse-time go invoked with %q, want %q (P0 makegoroot845)", line, wantLog)
				}
			}
		})
	}
}
