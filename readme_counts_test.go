// TestReadmeCounts (F-A21-10, extended round 20, fix round 1):
// the README test counts used to be pinned only by `make
// check-readme-counts`, which runs only from `make release-check`
// — a normal `go test ./...` never failed on stale counts. This
// test runs in the normal suite and pins every live count
// statement in the user-facing docs to the suite itself:
//
//   - README.md: the status banner, the ## Tests section, the
//     tests/packages badges (URL and alt text), and the
//     "By the numbers" table row.
//   - docs/quick-start.md: the ## Tests section. This one was
//     unpinned and went stale in round 13 (3,477 while the README
//     said 3,515) — the gap this extension closes.
//   - docs/staged-update-runbook.md: the suite pass bar
//     ("N/N packages ok") AND the tear-off checklist line
//     ("N/N pkgs, 0 FAIL") — the checklist used the "pkgs"
//     spelling, escaped the pin, and sat stale at 24/24 while
//     the suite had 36 packages (fix round 1, P1).
//   - ARCHITECTURE.md: the "N packages (`go list ./...`)" claim,
//     stale at 21 while the suite had 36 (fix round 1, P2), AND
//     the package enumeration under it, which listed only 22 of
//     the 36 packages while the headline said 36 (fix round 2,
//     P2): the enumerated set must equal `go list ./...`
//     exactly — no missing, extra, or duplicated entry.
//
// Every pattern is matched with FindAll, never first-match: a
// second, stale copy of a statement appended after the correct
// one must fail too (fix round 1, P2 first-match evasion). On
// top of the specific statement shapes, broad sweeps pin, in
// ALL FOUR live docs: ANY "N/N packages|pkgs" pair, ANY bare
// "N packages|pkgs" claim, ANY "N tests total" claim, and ANY
// bare "N tests" claim (fix round 2, P3: a bare "24 packages
// and 3,000 tests" appended to the README used to pass). So a
// live total in a new shape or spelling is still pinned.
// Convention that makes the bare sweeps safe: in these four
// docs a bare adjacent "N tests" / "N packages" always means
// the suite total. A legitimate sub-count must be qualified so
// it does not read as a total — "the 3 disabled-endpoint tests"
// (runbook), "3 of the packages" — and qualified sub-counts are
// deliberately not swept. Historical counts do not belong in
// these four docs; they live in the deliberately unpinned
// records below.
//
// Deliberately NOT pinned: dated historical counts (CHANGELOG.md
// entries, AUDIT*.md, docs/M-G4-LIVE-PROOF-LOG.md,
// docs/MEMORY_V2_PLAN.md, the refresh-time baseline in
// docs/file-structure-split-proposal.md, and the rc25 baseline
// parenthetical in quick-start). Those record what the suite
// counted at a past point; pinning them to today's suite would
// falsify the record.
//
// How the expected values are derived, independently of the docs:
//
//   - the total comes from `go test -count=1 -list '.*' ./...`,
//     which lists every test, example and fuzz target without
//     running any of them. The count matches the `-v` recount
//     exactly: `-list` names only top-level tests (subtests are
//     indented `--- PASS` lines in -v output, which the Makefile
//     grep never counted), and the one fuzz target reports a
//     `--- PASS` line like any test.
//   - the package pair (green/total) comes from the same -list
//     output: `ok` lines over `ok` + `? [no test files]` lines.
//   - fail must be 0 (the suite this test runs in is expected
//     green — a red suite fails `go test` anyway, so a doc
//     claiming failures would be stale by definition).
//   - skip is pinned through the known-skip set: the four tests
//     that skip by design (no ollama binary, opt-in live E2E,
//     the fake-MCP-server helper entry point). Each must still
//     be listed, and every doc's skip count must equal the set's
//     size — adding a new skip means updating the set here AND
//     the docs, and either half alone fails loudly.
//   - pass is then total - fail - skip, so all four numbers in
//     every statement are pinned, and the statements must agree
//     with each other.
//
// Honesty form (test/CI S0): every split statement is qualified
// "in the reference environment" in its pinned shape, the README
// carries the live Actions CI badge, and unqualified "packages
// green" wording fails this pin — the counts are not a CI-status
// claim (docs/test-flake-census.md records CI failures).
//
// Residual hole, stated plainly: the pass/skip split in the docs
// is the reference-environment split (the known-skip set above).
// On a host where extra tests skip or a known-skip test passes
// (e.g. the disabled-endpoint tests skip on the laptop while
// pprof is live, or ollama gets installed), the real split
// differs from the docs through no staleness — so `make
// check-readme-counts`, which runs the suite for real, compares
// only the environment-independent numbers (total, packages,
// fail) and deliberately not the pass/skip split (fix round 1,
// P2: comparing the split made release-check unpassable outside
// the reference environment). Neither check can tell that a
// known-skip test stopped skipping; this test catches the common
// staleness — adding, removing or renaming a test or package
// without bumping the docs — at suite time.
package orion_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// docCounts holds one "N total (P pass, F fail, S skip)" statement.
type docCounts struct {
	total, pass, fail, skip int
}

// parseAllDocInts extracts the capture groups of EVERY match of
// pattern in text as integers, decoding thousands separators in
// both plain (3,579) and URL-encoded badge (3%2C579) form. All
// matches are returned, never just the first: a second stale
// statement must not hide behind a correct first one. No match
// at all is fatal: the statement's format changed and the pin
// must be updated, not silently dropped.
func parseAllDocInts(t *testing.T, doc, label, text, pattern string) [][]int {
	t.Helper()
	matches := parseAllDocIntsAllowNone(t, doc, label, text, pattern)
	if len(matches) == 0 {
		t.Fatalf("%s: could not parse the %s count statement (format changed? update the pin in TestReadmeCounts)", doc, label)
	}
	return matches
}

// parseAllDocIntsAllowNone is parseAllDocInts for the broad
// sweeps, where a doc may legitimately carry no claim of that
// shape (zero matches is fine, but every match present is
// returned for checking).
func parseAllDocIntsAllowNone(t *testing.T, doc, label, text, pattern string) [][]int {
	t.Helper()
	re := regexp.MustCompile(pattern)
	var out [][]int
	for _, m := range re.FindAllStringSubmatch(text, -1) {
		nums := make([]int, len(m)-1)
		for i, s := range m[1:] {
			s = strings.ReplaceAll(s, "%2C", "")
			s = strings.ReplaceAll(s, ",", "")
			n, err := strconv.Atoi(s)
			if err != nil {
				t.Fatalf("%s %s count %q is not a number: %v", doc, label, s, err)
			}
			nums[i] = n
		}
		out = append(out, nums)
	}
	return out
}

func readDoc(t *testing.T, repoRoot, rel string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(repoRoot, rel))
	if err != nil {
		t.Fatalf("read %s: %v", rel, err)
	}
	return string(raw)
}

func TestReadmeCounts(t *testing.T) {
	repoRoot := installTestRepoRoot(t)
	readme := readDoc(t, repoRoot, "README.md")
	quickStart := readDoc(t, repoRoot, filepath.Join("docs", "quick-start.md"))
	runbook := readDoc(t, repoRoot, filepath.Join("docs", "staged-update-runbook.md"))
	architecture := readDoc(t, repoRoot, "ARCHITECTURE.md")

	// The full count statements, in the exact shapes `make
	// check-readme-counts` parses (em-dash in the README banner,
	// "passing/failing/skipped" under ## Tests in both docs),
	// each with its package pair. Every match of each shape is
	// collected, labelled by occurrence.
	type statement struct {
		doc    string
		counts docCounts
	}
	var statements []statement
	var packagePairs []struct {
		doc      string
		green    int
		pkgTotal int
	}
	addPairs := func(label string, matches [][]int, greenIdx, totalIdx int) {
		for i, nums := range matches {
			packagePairs = append(packagePairs, struct {
				doc      string
				green    int
				pkgTotal int
			}{fmt.Sprintf("%s #%d", label, i+1), nums[greenIdx], nums[totalIdx]})
		}
	}

	bannerMatches := parseAllDocInts(t, "README.md", "banner", readme,
		`\(([0-9][0-9,]*) tests total — ([0-9][0-9,]*) pass, ([0-9][0-9,]*) fail, ([0-9][0-9,]*) skip in the reference environment; ([0-9]+)/([0-9]+) packages\)`)
	for i, nums := range bannerMatches {
		statements = append(statements, statement{
			fmt.Sprintf("README.md banner #%d", i+1),
			docCounts{total: nums[0], pass: nums[1], fail: nums[2], skip: nums[3]},
		})
	}
	addPairs("README.md banner", bannerMatches, 4, 5)

	sectionPattern := `([0-9]+)/([0-9]+) packages, ([0-9][0-9,]*) tests total \(([0-9][0-9,]*) passing, ([0-9][0-9,]*) failing, ([0-9][0-9,]*) skipped in the reference environment\)`
	for _, sec := range []struct{ doc, text string }{
		{"README.md", readme},
		{"docs/quick-start.md", quickStart},
	} {
		matches := parseAllDocInts(t, sec.doc, "## Tests section", sec.text, sectionPattern)
		for i, nums := range matches {
			statements = append(statements, statement{
				fmt.Sprintf("%s ## Tests #%d", sec.doc, i+1),
				docCounts{total: nums[2], pass: nums[3], fail: nums[4], skip: nums[5]},
			})
		}
		addPairs(sec.doc+" ## Tests", matches, 0, 1)
	}

	// The remaining live claims: badges, the by-the-numbers
	// table, both runbook package claims (the "packages ok"
	// pass bar and the "pkgs" checklist line), and the
	// ARCHITECTURE package count.
	var totalsOnly []struct {
		doc   string
		total int
	}
	addTotals := func(label string, matches [][]int, idx int) {
		for i, nums := range matches {
			totalsOnly = append(totalsOnly, struct {
				doc   string
				total int
			}{fmt.Sprintf("%s #%d", label, i+1), nums[idx]})
		}
	}
	addTotals("README.md tests badge",
		parseAllDocInts(t, "README.md", "tests badge", readme,
			`badge/tests-([0-9]+(?:%2C[0-9]+)*)-`), 0)
	addTotals("README.md tests badge alt text",
		parseAllDocInts(t, "README.md", "tests badge alt text", readme,
			`alt="([0-9][0-9,]*) tests"`), 0)
	addPairs("README.md packages badge",
		parseAllDocInts(t, "README.md", "packages badge", readme,
			`badge/packages-([0-9]+)%2F([0-9]+)-`), 0, 1)
	addPairs("README.md packages badge alt text",
		parseAllDocInts(t, "README.md", "packages badge alt text", readme,
			`alt="([0-9]+)/([0-9]+) packages"`), 0, 1)
	tableMatches := parseAllDocInts(t, "README.md", "by-the-numbers table", readme,
		`\*\*Tests\*\* \| ([0-9][0-9,]*) total · ([0-9]+)/([0-9]+) packages`)
	addTotals("README.md by-the-numbers table", tableMatches, 0)
	addPairs("README.md by-the-numbers table", tableMatches, 1, 2)
	addPairs("docs/staged-update-runbook.md pass bar",
		parseAllDocInts(t, "docs/staged-update-runbook.md", "suite pass bar", runbook,
			`\*\*([0-9]+)/([0-9]+) packages ok, 0 FAIL\*\*`), 0, 1)
	addPairs("docs/staged-update-runbook.md checklist",
		parseAllDocInts(t, "docs/staged-update-runbook.md", "checklist pkgs line", runbook,
			`([0-9]+)/([0-9]+) pkgs, 0 FAIL`), 0, 1)

	// Honesty pins (test/CI S0, D1/D2): the README must carry the
	// LIVE CI badge (Actions status for ci.yml on main), not only
	// static count badges, so CI state is visible where the counts
	// are claimed; and no doc may claim unqualified green — the
	// split statements above are reference-environment-qualified,
	// and the live badge/Actions, not the counts, is the CI-status
	// claim. Census pointer must be present where counts are stated.
	const ciBadge = `<a href="https://github.com/irfan420x/orion-agent/actions/workflows/ci.yml"><img src="https://github.com/irfan420x/orion-agent/actions/workflows/ci.yml/badge.svg?branch=main" alt="CI status"></a>`
	if n := strings.Count(readme, ciBadge); n != 1 {
		t.Errorf("README.md carries the live CI badge %d times, want exactly 1 (D1: %s)", n, ciBadge)
	}
	for _, d := range []struct{ doc, text string }{
		{"README.md", readme},
		{"docs/quick-start.md", quickStart},
		{"docs/staged-update-runbook.md", runbook},
		{"ARCHITECTURE.md", architecture},
	} {
		if strings.Contains(d.text, "packages green") {
			t.Errorf("%s claims unqualified 'packages green' (S0: counts are reference-environment-qualified; CI state is the live badge/census, not a static green claim)", d.doc)
		}
	}
	for _, d := range []struct{ doc, text string }{
		{"README.md", readme},
		{"docs/quick-start.md", quickStart},
	} {
		if !strings.Contains(d.text, "test-flake-census.md") || !strings.Contains(d.text, "not a CI-status claim") {
			t.Errorf("%s must point at docs/test-flake-census.md and state the counts are not a CI-status claim (S0 D2)", d.doc)
		}
	}

	// Broad sweeps: any package-pair, bare package-count,
	// tests-total, or bare tests claim in any of the four live
	// docs, in either spelling and any shape, is a live claim
	// and must match. This is what catches a stale statement
	// added in a shape the specific patterns above do not know
	// (e.g. a bare "24 packages and 3,000 tests"). Per the
	// header convention, a legitimate sub-count is qualified
	// ("the 3 disabled-endpoint tests") and so never matches
	// the bare adjacent shapes swept here.
	liveDocs := []struct{ doc, text string }{
		{"README.md", readme},
		{"docs/quick-start.md", quickStart},
		{"docs/staged-update-runbook.md", runbook},
		{"ARCHITECTURE.md", architecture},
	}
	var barePackageCounts []struct {
		doc   string
		count int
	}
	addBarePackages := func(label string, matches [][]int) {
		for i, nums := range matches {
			barePackageCounts = append(barePackageCounts, struct {
				doc   string
				count int
			}{fmt.Sprintf("%s #%d", label, i+1), nums[0]})
		}
	}
	for _, d := range liveDocs {
		addPairs(d.doc+" packages/pkgs sweep",
			parseAllDocIntsAllowNone(t, d.doc, "packages/pkgs sweep", d.text,
				`([0-9]+)/([0-9]+) (?:packages|pkgs)\b`), 0, 1)
		addBarePackages(d.doc+" bare packages/pkgs sweep",
			parseAllDocIntsAllowNone(t, d.doc, "bare packages/pkgs sweep", d.text,
				`([0-9]+) (?:packages|pkgs)\b`))
		addTotals(d.doc+" tests-total sweep",
			parseAllDocIntsAllowNone(t, d.doc, "tests-total sweep", d.text,
				`([0-9][0-9,]*) tests total\b`), 0)
		addTotals(d.doc+" bare tests sweep",
			parseAllDocIntsAllowNone(t, d.doc, "bare tests sweep", d.text,
				`([0-9][0-9,]*) tests\b`), 0)
	}

	// ARCHITECTURE.md's specific `go list ./...` claim must be
	// present (the bare sweep above pins its value, and every
	// other bare package count in all four docs).
	addBarePackages("ARCHITECTURE.md go-list claim",
		parseAllDocInts(t, "ARCHITECTURE.md", "go list package count", architecture,
			"(?m)^([0-9]+) packages \\(`go list \\./\\.\\.\\.`\\):"))

	banner := statements[0].counts
	for _, s := range statements[1:] {
		if s.counts != banner {
			t.Fatalf("doc test counts disagree: %s says %+v, %s says %+v (update every statement)", statements[0].doc, banner, s.doc, s.counts)
		}
	}
	for _, got := range totalsOnly {
		if got.total != banner.total {
			t.Errorf("%s says %d tests total, but the README banner says %d (update every statement)", got.doc, got.total, banner.total)
		}
	}

	goPath, err := exec.LookPath("go")
	if err != nil {
		// I6 (test/CI S0): the counts pin must never silently
		// skip. A missing toolchain is a loud failure, not a
		// pass — otherwise stale doc counts ship unpinned.
		t.Fatalf("go toolchain not on PATH: cannot list the suite, so the doc counts pin cannot run (install Go or fix PATH; this pin does not skip)")
	}
	cmd := exec.Command(goPath, "test", "-count=1", "-list", ".*", "./...")
	cmd.Dir = repoRoot
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go test -list ./...: %v\n%s", err, out)
	}
	listed := map[string]bool{}
	total := 0
	greenPackages := 0
	totalPackages := 0
	nameRe := regexp.MustCompile(`^(Test|Example|Fuzz)[A-Za-z0-9_]*$`)
	for _, line := range strings.Split(string(out), "\n") {
		trimmed := strings.TrimSpace(line)
		if nameRe.MatchString(trimmed) {
			listed[trimmed] = true
			total++
		}
		// Package result lines are "ok  \t<pkg>\t<time>" and
		// "?   \t<pkg>\t[no test files]" — go pads the marker
		// column, so match the first field, not a fixed prefix
		// (F40: the fixed "?  \t" prefix missed the real
		// three-space form and hid the one no-test package,
		// internal/taskid, from the published package total).
		if fields := strings.Fields(line); len(fields) >= 2 && fields[0] == "ok" {
			greenPackages++
			totalPackages++
		} else if len(fields) >= 2 && fields[0] == "?" {
			totalPackages++
		}
	}
	if total == 0 {
		t.Fatalf("go test -list ./... listed no tests (output:\n%s)", out)
	}
	if totalPackages == 0 {
		t.Fatalf("go test -list ./... listed no packages (output:\n%s)", out)
	}

	for _, p := range packagePairs {
		if p.green != greenPackages || p.pkgTotal != totalPackages {
			t.Errorf("%s says %d/%d packages, but go test -list counts %d/%d (a package was added/removed without bumping the docs)", p.doc, p.green, p.pkgTotal, greenPackages, totalPackages)
		}
	}
	for _, a := range barePackageCounts {
		if a.count != totalPackages {
			t.Errorf("%s says %d packages, but go test -list counts %d (a package was added/removed without bumping the docs, or a sub-count must be qualified so it does not read as the total)", a.doc, a.count, totalPackages)
		}
	}

	// ARCHITECTURE.md enumeration completeness (fix round 2,
	// P2): the fenced list under the "N packages (`go list
	// ./...`):" claim must enumerate exactly the packages
	// `go list ./...` reports — headline right but list short
	// (22 of 36) is the failure this closes. Entries are the
	// first field of each unindented line in that block (the
	// root package is written "."); description lines are
	// indented. Missing, extra, and duplicated entries all
	// fail, named.
	moduleCmd := exec.Command(goPath, "list", "-m")
	moduleCmd.Dir = repoRoot
	moduleOut, err := moduleCmd.Output()
	if err != nil {
		t.Fatalf("go list -m: %v", err)
	}
	module := strings.TrimSpace(string(moduleOut))
	listCmd := exec.Command(goPath, "list", "./...")
	listCmd.Dir = repoRoot
	listOut, err := listCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go list ./...: %v\n%s", err, listOut)
	}
	wantPkgs := map[string]bool{}
	for _, line := range strings.Split(strings.TrimSpace(string(listOut)), "\n") {
		rel := strings.TrimPrefix(strings.TrimSpace(line), module)
		rel = strings.TrimPrefix(rel, "/")
		if rel == "" {
			rel = "."
		}
		wantPkgs[rel] = true
	}
	archLines := strings.Split(architecture, "\n")
	claimRe := regexp.MustCompile("^[0-9]+ packages \\(`go list \\./\\.\\.\\.`\\):$")
	blockStart := -1
	for i, line := range archLines {
		if claimRe.MatchString(line) {
			// The fenced block must follow the claim directly
			// (blank line, then the opening fence).
			for j := i + 1; j < len(archLines) && j <= i+2; j++ {
				if strings.TrimSpace(archLines[j]) == "```" {
					blockStart = j
					break
				}
			}
			break
		}
	}
	if blockStart < 0 {
		t.Fatalf("ARCHITECTURE.md: no fenced package enumeration directly under the go-list claim (format changed? update the pin in TestReadmeCounts)")
	}
	gotPkgs := map[string]int{}
	for _, line := range archLines[blockStart+1:] {
		if strings.TrimSpace(line) == "```" {
			break
		}
		if line == "" || line[0] == ' ' || line[0] == '\t' {
			continue // blank or indented description continuation
		}
		gotPkgs[strings.Fields(line)[0]]++
	}
	if len(gotPkgs) == 0 {
		t.Fatalf("ARCHITECTURE.md: package enumeration block is empty")
	}
	for pkg := range wantPkgs {
		if gotPkgs[pkg] == 0 {
			t.Errorf("ARCHITECTURE.md enumeration is missing package %q from go list ./... (enumerate every package, with a description verified from its code)", pkg)
		}
	}
	for pkg, n := range gotPkgs {
		if !wantPkgs[pkg] {
			t.Errorf("ARCHITECTURE.md enumeration lists %q, which go list ./... does not report (package removed/renamed?)", pkg)
		}
		if n > 1 {
			t.Errorf("ARCHITECTURE.md enumeration lists %q %d times, want exactly once", pkg, n)
		}
	}

	// The tests that skip by design (see Audit 21 §4 for the
	// inventory): each must still exist in the listed set, and
	// the docs' skip count must equal exactly this set.
	knownSkips := []string{
		"TestOllamaSmokeIfAvailable",   // no ollama binary on this host
		"TestLiveOllamaAgentE2E",       // opt-in live E2E (ORION_LIVE_OLLAMA_E2E=1)
		"TestLiveOllamaMultiTurnE2E",   // opt-in live E2E (ORION_LIVE_OLLAMA_E2E=1)
		"TestFakeMCPServerProcess",     // helper entry point, skips unless ORION_TEST_FAKE_MCP_SERVER=1
		"TestEvalHarness907CorpusFile", // opt-in corpus file (ORION_EVAL_CORPUS907), corpus lives on staging notes
	}
	for _, name := range knownSkips {
		if !listed[name] {
			t.Errorf("known-skip test %q is no longer listed by go test -list (renamed/removed?): update the known-skip set in TestReadmeCounts and the doc counts", name)
		}
	}
	if banner.total != total {
		t.Errorf("docs say %d tests total, but go test -list counts %d (a test was added/removed/renamed without bumping README.md and docs/quick-start.md)", banner.total, total)
	}
	if banner.fail != 0 {
		t.Errorf("docs say %d failing tests, want 0 (this suite is expected green)", banner.fail)
	}
	if banner.skip != len(knownSkips) {
		t.Errorf("docs say %d skipped, want %d (the known-skip set in TestReadmeCounts)", banner.skip, len(knownSkips))
	}
	if wantPass := total - banner.fail - banner.skip; banner.pass != wantPass {
		t.Errorf("docs say %d passing, want %d (%d total - %d fail - %d skip)", banner.pass, wantPass, total, banner.fail, banner.skip)
	}
}
