package main

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Synthetic `go test -json` stream: one passing package with a
// subtest, one failing package, one build failure, one no-test
// package, and a shuffle seed line. Expected values below are
// derived by hand from this fixture, not from the parser.
const fixture = `{"Action":"run","Package":"example.com/a","Test":"TestAlpha"}
{"Action":"output","Package":"example.com/a","Output":"-test.shuffle 12345\n"}
{"Action":"run","Package":"example.com/a","Test":"TestAlpha/sub"}
{"Action":"pass","Package":"example.com/a","Test":"TestAlpha/sub","Elapsed":0.01}
{"Action":"pass","Package":"example.com/a","Test":"TestAlpha","Elapsed":0.02}
{"Action":"skip","Package":"example.com/a","Test":"TestSkipped","Elapsed":0}
{"Action":"pass","Package":"example.com/a","Elapsed":0.03}
{"Action":"run","Package":"example.com/b","Test":"TestBroken"}
{"Action":"output","Package":"example.com/b","Test":"TestBroken","Output":"    broken_test.go:10: want 1 got 2\n"}
{"Action":"fail","Package":"example.com/b","Test":"TestBroken","Elapsed":0.01}
{"Action":"fail","Package":"example.com/b","Elapsed":0.02}
{"Action":"build-output","Package":"example.com/c","Output":"# example.com/c\n"}
{"Action":"build-output","Package":"example.com/c","Output":"./c.go:3:1: undefined: nope\n"}
{"Action":"build-fail","Package":"example.com/c"}
{"Action":"output","Package":"example.com/d","Output":"?   \texample.com/d\t[no test files]\n"}
{"Action":"skip","Package":"example.com/d","Elapsed":0}
`

func TestParseInventoryClassifiesEveryOutcome(t *testing.T) {
	inv, err := Parse(strings.NewReader(fixture), Header{
		SHA: "4c865f02b117507d1d6fc98e2a4a6c06aa91a9a1", Compiler: "go1.27.4", Platform: "linux/amd64",
	})
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if inv.TopPass != 1 || inv.TopFail != 1 || inv.TopSkip != 1 {
		t.Errorf("top-level pass/fail/skip = %d/%d/%d, want 1/1/1", inv.TopPass, inv.TopFail, inv.TopSkip)
	}
	if inv.SubPass != 1 || inv.SubFail != 0 || inv.SubSkip != 0 {
		t.Errorf("subtest pass/fail/skip = %d/%d/%d, want 1/0/0", inv.SubPass, inv.SubFail, inv.SubSkip)
	}
	outcomes := map[string]string{}
	for _, p := range inv.Packages {
		outcomes[p.Name] = p.Outcome
	}
	want := map[string]string{
		"example.com/a": "pass",
		"example.com/b": "fail",
		"example.com/c": "build-fail",
		"example.com/d": "no-tests",
	}
	for pkg, outcome := range want {
		if outcomes[pkg] != outcome {
			t.Errorf("package %s outcome = %q, want %q", pkg, outcomes[pkg], outcome)
		}
	}
	if len(inv.Failures) != 1 {
		t.Fatalf("failures = %d, want 1: %+v", len(inv.Failures), inv.Failures)
	}
	f := inv.Failures[0]
	if f.Package != "example.com/b" || f.Test != "TestBroken" {
		t.Errorf("failure = %s %s, want example.com/b TestBroken", f.Package, f.Test)
	}
	if !strings.Contains(f.Signature, "want 1 got 2") {
		t.Errorf("signature = %q, want it to carry the first failure output line", f.Signature)
	}
	if len(inv.ShuffleSeeds) != 1 || inv.ShuffleSeeds[0] != "12345" {
		t.Errorf("shuffle seeds = %v, want [12345]", inv.ShuffleSeeds)
	}
	if !inv.HasFailures() {
		t.Error("HasFailures = false, want true (one test fail + one build fail)")
	}

	// invtruth705: real streams emit harness lines first, race
	// warnings arrive as output, and a killed stream leaves a
	// package with no terminal event. None of that may read green
	// or bury the failure signature.
	const truthFixture = `{"Action":"run","Package":"example.com/r","Test":"TestRacy"}
{"Action":"output","Package":"example.com/r","Test":"TestRacy","Output":"=== RUN   TestRacy\n"}
{"Action":"output","Package":"example.com/r","Test":"TestRacy","Output":"WARNING: DATA RACE\n"}
{"Action":"output","Package":"example.com/r","Test":"TestRacy","Output":"    racy_test.go:7: counter = 1, want 2\n"}
{"Action":"output","Package":"example.com/r","Test":"TestRacy","Output":"--- FAIL: TestRacy (0.00s)\n"}
{"Action":"fail","Package":"example.com/r","Test":"TestRacy","Elapsed":0.01}
{"Action":"fail","Package":"example.com/r","Elapsed":0.02}
{"Action":"run","Package":"example.com/t","Test":"TestTruncated"}
`
	tinv, err := Parse(strings.NewReader(truthFixture), Header{
		SHA: "29f05ee178a6cdd00f35303783f2d1f89ca61a7e", Compiler: "go1.27.4", Platform: "linux/amd64",
	})
	if err != nil {
		t.Fatalf("Parse truth fixture: %v", err)
	}
	if len(tinv.Failures) != 1 {
		t.Fatalf("truth failures = %d, want 1: %+v", len(tinv.Failures), tinv.Failures)
	}
	if sig := tinv.Failures[0].Signature; strings.Contains(sig, "=== RUN") || !strings.Contains(sig, "DATA RACE") {
		t.Errorf("signature = %q, want first real failure line (data race), not the === RUN harness line", sig)
	}
	if tinv.DataRaces != 1 {
		t.Errorf("data races = %d, want 1", tinv.DataRaces)
	}
	if out := tinv.Render(); !strings.Contains(out, "Data races: 1") {
		t.Errorf("render missing data-race count:\n%s", out)
	}
	// Truncated package alone: unknown outcome must fail the
	// inventory, never exit green.
	uinv, err := Parse(strings.NewReader(
		"{\"Action\":\"run\",\"Package\":\"example.com/t\",\"Test\":\"TestTruncated\"}\n"),
		Header{SHA: "29f05ee178a6cdd00f35303783f2d1f89ca61a7e"})
	if err != nil {
		t.Fatalf("Parse truncated fixture: %v", err)
	}
	if !uinv.HasFailures() {
		t.Error("HasFailures = false for unknown/truncated package, want true (incomplete stream is not green)")
	}
}

// invempty711: an inventory built from no evidence must never
// read green. Empty and all-no-tests streams have
// zero executed tests; RELEASE.md P0.1 forbids counting skipped
// checks as passed, and invtruth705 already made a truncated
// (unknown) package fail. Zero packages is the same class.
func TestEmptyInventoryIsNeverGreen(t *testing.T) {
	hdr := Header{SHA: "b9c6ebdeaade7feffc26a4829fc49715266b152b", Compiler: "go1.27.4", Platform: "linux/amd64"}
	cases := map[string]string{
		"empty": "",
		"all no-tests": "{\"Action\":\"output\",\"Package\":\"example.com/d\",\"Output\":\"?   \\texample.com/d\\t[no test files]\\n\"}\n" +
			"{\"Action\":\"skip\",\"Package\":\"example.com/d\",\"Elapsed\":0}\n",
	}
	for name, stream := range cases {
		inv, err := Parse(strings.NewReader(stream), hdr)
		if err != nil {
			t.Fatalf("%s: Parse: %v", name, err)
		}
		if !inv.HasFailures() {
			t.Errorf("%s: HasFailures = false, want true (zero executed tests is not evidence)", name)
		}
		if out := inv.Render(); !strings.Contains(out, "INCOMPLETE") {
			t.Errorf("%s: render does not name the incomplete stream:\n%s", name, out)
		}
	}
	// A skip-outcome package (terminal skip, not [no test files])
	// must be counted and named in the render, so the Packages
	// line sums to the package total.
	skipStream := "{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Test\":\"TestAlpha\",\"Elapsed\":0.01}\n" +
		"{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Elapsed\":0.02}\n" +
		"{\"Action\":\"skip\",\"Package\":\"example.com/s\",\"Elapsed\":0}\n"
	inv, err := Parse(strings.NewReader(skipStream), hdr)
	if err != nil {
		t.Fatalf("skip stream: Parse: %v", err)
	}
	out := inv.Render()
	if !strings.Contains(out, "1 skip") || !strings.Contains(out, "example.com/s") {
		t.Errorf("render omits skip-outcome package count/name:\n%s", out)
	}
	if strings.Contains(out, "INCOMPLETE") {
		t.Errorf("render calls a stream with executed tests incomplete:\n%s", out)
	}
}

// invskip713: invempty711 closed zero executed tests, but skips
// counted as executed, so an all-skip stream (zero passes,
// packages terminal-pass) still read green. RELEASE.md P0.1:
// never count skipped checks as passed. A package-level failure
// with no failed test (panic/timeout) must also be named.
func TestAllSkipInventoryIsNeverGreen(t *testing.T) {
	hdr := Header{SHA: "7e1e11f6a5adc0dcbc74a5fc7c01d9784eb2e9e3", Compiler: "go1.27.4", Platform: "linux/amd64"}
	allSkip := "{\"Action\":\"skip\",\"Package\":\"example.com/a\",\"Test\":\"TestAlpha\",\"Elapsed\":0}\n" +
		"{\"Action\":\"skip\",\"Package\":\"example.com/a\",\"Test\":\"TestBeta/sub\",\"Elapsed\":0}\n" +
		"{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Elapsed\":0.01}\n"
	inv, err := Parse(strings.NewReader(allSkip), hdr)
	if err != nil {
		t.Fatalf("all-skip: Parse: %v", err)
	}
	if !inv.HasFailures() {
		t.Error("all-skip: HasFailures = false, want true (zero passed tests is not evidence)")
	}
	if out := inv.Render(); !strings.Contains(out, "NO PASSES") {
		t.Errorf("all-skip: render does not name the zero-pass stream:\n%s", out)
	}
	// One real pass among skips stays green and unflagged.
	mixed := "{\"Action\":\"skip\",\"Package\":\"example.com/a\",\"Test\":\"TestAlpha\",\"Elapsed\":0}\n" +
		"{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Test\":\"TestBeta\",\"Elapsed\":0.01}\n" +
		"{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Elapsed\":0.02}\n"
	minv, err := Parse(strings.NewReader(mixed), hdr)
	if err != nil {
		t.Fatalf("mixed: Parse: %v", err)
	}
	if minv.HasFailures() {
		t.Error("mixed pass+skip: HasFailures = true, want false")
	}
	if out := minv.Render(); strings.Contains(out, "NO PASSES") {
		t.Errorf("mixed pass+skip: render flags a passing stream:\n%s", out)
	}
	// Package fail with no failed test (panic/timeout shape):
	// counted already, must be named for classification.
	panicStream := "{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Test\":\"TestAlpha\",\"Elapsed\":0.01}\n" +
		"{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Elapsed\":0.02}\n" +
		"{\"Action\":\"output\",\"Package\":\"example.com/p\",\"Output\":\"panic: boom\\n\"}\n" +
		"{\"Action\":\"fail\",\"Package\":\"example.com/p\",\"Elapsed\":0.03}\n"
	pinv, err := Parse(strings.NewReader(panicStream), hdr)
	if err != nil {
		t.Fatalf("panic stream: Parse: %v", err)
	}
	if !pinv.HasFailures() {
		t.Error("panic stream: HasFailures = false, want true")
	}
	if out := pinv.Render(); !strings.Contains(out, "Packages: fail (1)") || !strings.Contains(out, "example.com/p") {
		t.Errorf("panic stream: render does not name the fail-outcome package:\n%s", out)
	}
}

func TestParseRequiresSHABinding(t *testing.T) {
	if _, err := Parse(strings.NewReader(fixture), Header{}); err == nil {
		t.Error("Parse without SHA succeeded; counts must be SHA-bound only")
	}
}

// invsha717: a non-empty string is not a SHA binding. A short
// prefix, branch name, uppercase or whitespace-padded label
// ties the inventory to no immutable tree, so Parse must
// refuse anything that is not exactly 40 lowercase hex — the
// same rule deploymanifest (698) enforces for deploy bytes.
// Every production caller already passes a full SHA
// ($GITHUB_SHA, git rev-parse HEAD).
func TestParseRefusesNonFullSHA(t *testing.T) {
	const full = "dbb2a683f927d5e5469b340cb6a3272245a44e98"
	for _, sha := range []string{
		"abc123", // short prefix
		"main",   // branch name
		"DBB2A683F927D5E5469B340CB6A3272245A44E98", // uppercase
		" " + full, // whitespace-padded
		full + " ", // whitespace-padded
		full[:39],  // 39 hex
		full + "0", // 41 hex
		"dbb2a683f927d5e5469b340cb6a3272245a44e9g", // non-hex
	} {
		if _, err := Parse(strings.NewReader(fixture), Header{SHA: sha}); err == nil {
			t.Errorf("Parse with SHA %q succeeded; want refusal (not a full 40-hex commit)", sha)
		}
	}
	if _, err := Parse(strings.NewReader(fixture), Header{SHA: full}); err != nil {
		t.Errorf("Parse with full SHA %q: %v; want success", full, err)
	}
}

func TestRenderIsDeterministicAndSHABound(t *testing.T) {
	inv, err := Parse(strings.NewReader(fixture), Header{SHA: "dbb2a683f927d5e5469b340cb6a3272245a44e98", Compiler: "go1.27.4", Platform: "linux/amd64"})
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	out := inv.Render()
	for _, needle := range []string{"dbb2a683f927d5e5469b340cb6a3272245a44e98", "go1.27.4", "linux/amd64", "example.com/c", "build-fail", "TestBroken", "12345"} {
		if !strings.Contains(out, needle) {
			t.Errorf("render missing %q:\n%s", needle, out)
		}
	}
	if inv.Render() != out {
		t.Error("render not deterministic")
	}
}

// invattr719: "[no test files]" / "[build failed]" /
// "[setup failed]" are package-level go-tool lines (Test
// empty in a real stream). noteOutput classified a package
// from ANY output containing them, so a passing test that
// prints "[build failed]" (quoted log text, a test of
// build-failure handling) turned its package build-fail and
// the SHA-bound inventory red on a green suite — CI/make
// exit with the inventory status on green, a false red
// naming a build failure that never happened. Only
// package-level output may classify a package, and a real
// build-fail must win over no-tests in either order.
func TestPackageOutcomeFromPackageLevelOutputOnly(t *testing.T) {
	hdr := Header{SHA: "988d7d3267964a087619548a7f9d2043642390ea", Compiler: "go1.27.4", Platform: "linux/amd64"}
	outcome := func(inv Inventory, pkg string) string {
		for _, p := range inv.Packages {
			if p.Name == pkg {
				return p.Outcome
			}
		}
		return ""
	}
	// Passing tests printing the markers: package stays pass,
	// inventory stays green.
	spoof := "{\"Action\":\"run\",\"Package\":\"example.com/a\",\"Test\":\"TestAlpha\"}\n" +
		"{\"Action\":\"output\",\"Package\":\"example.com/a\",\"Test\":\"TestAlpha\",\"Output\":\"FAIL\\texample.com/x\\t[build failed]\\n\"}\n" +
		"{\"Action\":\"output\",\"Package\":\"example.com/a\",\"Test\":\"TestAlpha\",\"Output\":\"FAIL\\texample.com/y\\t[setup failed]\\n\"}\n" +
		"{\"Action\":\"output\",\"Package\":\"example.com/a\",\"Test\":\"TestAlpha\",\"Output\":\"?   \\texample.com/z\\t[no test files]\\n\"}\n" +
		"{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Test\":\"TestAlpha\",\"Elapsed\":0.01}\n" +
		"{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Elapsed\":0.02}\n"
	inv, err := Parse(strings.NewReader(spoof), hdr)
	if err != nil {
		t.Fatalf("spoof stream: Parse: %v", err)
	}
	if got := outcome(inv, "example.com/a"); got != "pass" {
		t.Errorf("spoof stream: package outcome = %q, want pass (test output must not classify its package)", got)
	}
	if inv.HasFailures() {
		t.Error("spoof stream: HasFailures = true, want false (green suite, markers only in test output)")
	}
	// Package-level markers still classify, and build-fail
	// wins over no-tests in either order.
	for name, stream := range map[string]string{
		"no-tests after build-fail": "{\"Action\":\"build-fail\",\"Package\":\"example.com/c\"}\n" +
			"{\"Action\":\"output\",\"Package\":\"example.com/c\",\"Output\":\"?   \\texample.com/c\\t[no test files]\\n\"}\n" +
			"{\"Action\":\"skip\",\"Package\":\"example.com/c\",\"Elapsed\":0}\n",
		"build-failed after no-tests": "{\"Action\":\"output\",\"Package\":\"example.com/c\",\"Output\":\"?   \\texample.com/c\\t[no test files]\\n\"}\n" +
			"{\"Action\":\"output\",\"Package\":\"example.com/c\",\"Output\":\"FAIL\\texample.com/c\\t[build failed]\\n\"}\n" +
			"{\"Action\":\"fail\",\"Package\":\"example.com/c\",\"Elapsed\":0}\n",
		"setup failed": "{\"Action\":\"output\",\"Package\":\"example.com/c\",\"Output\":\"FAIL\\texample.com/c\\t[setup failed]\\n\"}\n" +
			"{\"Action\":\"fail\",\"Package\":\"example.com/c\",\"Elapsed\":0}\n",
	} {
		inv, err := Parse(strings.NewReader(stream), hdr)
		if err != nil {
			t.Fatalf("%s: Parse: %v", name, err)
		}
		if got := outcome(inv, "example.com/c"); got != "build-fail" {
			t.Errorf("%s: package outcome = %q, want build-fail", name, got)
		}
	}
}

// invpkg722: invempty711/invskip713 refuse zero-executed and
// zero-pass streams, but Parse counted test terminal events
// with no Package and let a package terminal event with empty
// Package write outcomes[""]="pass". A corrupt/mixed stream of
// only unattributed pass events therefore rendered a SHA-bound
// green inventory attributable to no package. Real go test
// -json events always carry Package; unattributed events are
// not evidence and must not count.
func TestUnattributedEventsAreNotEvidence(t *testing.T) {
	hdr := Header{SHA: "0c6c4e2650e856bd8ecdc1dca30e8ad53b3a49e6", Compiler: "go1.27.4", Platform: "linux/amd64"}
	ghost := "{\"Action\":\"pass\",\"Test\":\"TestGhost\",\"Elapsed\":0.01}\n" +
		"{\"Action\":\"pass\",\"Elapsed\":0.02}\n"
	inv, err := Parse(strings.NewReader(ghost), hdr)
	if err != nil {
		t.Fatalf("ghost stream: Parse: %v", err)
	}
	if inv.ExecutedTests() != 0 || inv.PassedTests() != 0 {
		t.Errorf("ghost stream: executed/passed = %d/%d, want 0/0 (unattributed events must not count)", inv.ExecutedTests(), inv.PassedTests())
	}
	if len(inv.Packages) != 0 {
		t.Errorf("ghost stream: packages = %+v, want none (no unnamed package)", inv.Packages)
	}
	if !inv.HasFailures() {
		t.Error("ghost stream: HasFailures = false, want true (no package evidence is never green)")
	}
	if out := inv.Render(); !strings.Contains(out, "INCOMPLETE") {
		t.Errorf("ghost stream: render does not name the incomplete stream:\n%s", out)
	}
	// Unattributed noise beside a real passing package neither
	// inflates the counts nor turns the inventory red.
	mixed := ghost +
		"{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Test\":\"TestAlpha\",\"Elapsed\":0.01}\n" +
		"{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Elapsed\":0.02}\n"
	minv, err := Parse(strings.NewReader(mixed), hdr)
	if err != nil {
		t.Fatalf("mixed stream: Parse: %v", err)
	}
	if minv.PassedTests() != 1 || len(minv.Packages) != 1 {
		t.Errorf("mixed stream: passed/packages = %d/%d, want 1/1", minv.PassedTests(), len(minv.Packages))
	}
	if minv.HasFailures() {
		t.Error("mixed stream: HasFailures = true, want false (real pass, ghost events ignored)")
	}
}

// invterm725: package-terminal handling was first-wins for
// every outcome, so a package fail terminal arriving after an
// earlier pass/skip terminal or a "[no test files]"
// pre-classification was discarded. In a mixed/concatenated
// stream (retry appended to the same events file) or a
// TestMain/panic package-fail with no test-level fail, the
// SHA-bound inventory rendered green while the stream
// contained a package failure. A fail terminal must override
// pass/skip/no-tests, never build-fail; fail-then-pass stays
// fail.
func TestPackageFailTerminalIsNeverSwallowed(t *testing.T) {
	hdr := Header{SHA: "2949fd9bff1680d2e91ed932ddfb558e69614d6c", Compiler: "go1.27.4", Platform: "linux/amd64"}
	outcome := func(inv Inventory, pkg string) string {
		for _, p := range inv.Packages {
			if p.Name == pkg {
				return p.Outcome
			}
		}
		return ""
	}
	// A real passing package beside the contradictory one, so
	// the zero-pass guard cannot mask a swallowed fail.
	good := "{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Test\":\"TestAlpha\",\"Elapsed\":0.01}\n" +
		"{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Elapsed\":0.02}\n"
	for name, tc := range map[string]struct{ stream, want string }{
		"pass then fail": {"{\"Action\":\"pass\",\"Package\":\"example.com/b\",\"Elapsed\":0.01}\n" +
			"{\"Action\":\"fail\",\"Package\":\"example.com/b\",\"Elapsed\":0.02}\n", "fail"},
		"skip then fail": {"{\"Action\":\"skip\",\"Package\":\"example.com/b\",\"Elapsed\":0}\n" +
			"{\"Action\":\"fail\",\"Package\":\"example.com/b\",\"Elapsed\":0.02}\n", "fail"},
		"no-tests then fail": {"{\"Action\":\"output\",\"Package\":\"example.com/b\",\"Output\":\"?   \\texample.com/b\\t[no test files]\\n\"}\n" +
			"{\"Action\":\"fail\",\"Package\":\"example.com/b\",\"Elapsed\":0.02}\n", "fail"},
		"fail then pass": {"{\"Action\":\"fail\",\"Package\":\"example.com/b\",\"Elapsed\":0.01}\n" +
			"{\"Action\":\"pass\",\"Package\":\"example.com/b\",\"Elapsed\":0.02}\n", "fail"},
		"build-fail then fail": {"{\"Action\":\"build-fail\",\"Package\":\"example.com/b\"}\n" +
			"{\"Action\":\"fail\",\"Package\":\"example.com/b\",\"Elapsed\":0.02}\n", "build-fail"},
	} {
		inv, err := Parse(strings.NewReader(good+tc.stream), hdr)
		if err != nil {
			t.Fatalf("%s: Parse: %v", name, err)
		}
		if got := outcome(inv, "example.com/b"); got != tc.want {
			t.Errorf("%s: package outcome = %q, want %q (fail terminal must not be swallowed)", name, got, tc.want)
		}
		if !inv.HasFailures() {
			t.Errorf("%s: HasFailures = false, want true (stream contains a package failure)", name)
		}
	}
}

// invact728: Parse switched on ev.Action with no default, so
// an attributed event whose Action is outside the fixed
// `go test -json` vocabulary was silently dropped. A corrupt
// or mixed stream carrying a misspelled terminal ("fial")
// beside real passes rendered a SHA-bound green inventory
// over evidence it never classified — the invpkg722/
// invterm725 false-green shape one layer down. Unknown
// actions are unclassified evidence: Parse must refuse the
// stream (exit 2, render-failure fallback publishes it as
// unclassified). Known non-terminal actions (start, pause,
// cont, bench, build-output) stay accepted and uncounted.
func TestUnknownActionIsNotSilentlyDropped(t *testing.T) {
	hdr := Header{SHA: "ecd89bef7977212bab0b06bf9f1f426ed2d588a8", Compiler: "go1.27.4", Platform: "linux/amd64"}
	// A real passing package beside the corrupt event, so the
	// zero-pass guard cannot mask a dropped terminal.
	good := "{\"Action\":\"start\",\"Package\":\"example.com/a\"}\n" +
		"{\"Action\":\"run\",\"Package\":\"example.com/a\",\"Test\":\"TestAlpha\"}\n" +
		"{\"Action\":\"pause\",\"Package\":\"example.com/a\",\"Test\":\"TestAlpha\"}\n" +
		"{\"Action\":\"cont\",\"Package\":\"example.com/a\",\"Test\":\"TestAlpha\"}\n" +
		"{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Test\":\"TestAlpha\",\"Elapsed\":0.01}\n" +
		"{\"Action\":\"bench\",\"Package\":\"example.com/a\",\"Test\":\"BenchmarkAlpha\"}\n" +
		"{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Elapsed\":0.02}\n"
	inv, err := Parse(strings.NewReader(good), hdr)
	if err != nil {
		t.Fatalf("valid stream: Parse: %v", err)
	}
	if inv.PassedTests() != 1 || inv.HasFailures() {
		t.Errorf("valid stream: passed=%d HasFailures=%v, want 1/false (known non-terminal actions accepted, uncounted)", inv.PassedTests(), inv.HasFailures())
	}
	for name, bad := range map[string]string{
		"misspelled test fail":    "{\"Action\":\"fial\",\"Package\":\"example.com/a\",\"Test\":\"TestBoom\",\"Elapsed\":0.01}\n",
		"misspelled package fail": "{\"Action\":\"fial\",\"Package\":\"example.com/b\",\"Elapsed\":0.01}\n",
		"empty action":            "{\"Action\":\"\",\"Package\":\"example.com/a\",\"Test\":\"TestBoom\"}\n",
		"unknown action":          "{\"Action\":\"explode\",\"Package\":\"example.com/a\"}\n",
	} {
		if _, err := Parse(strings.NewReader(good+bad), hdr); err == nil {
			t.Errorf("%s: Parse error = nil, want refusal (unknown action must not be silently dropped into a green inventory)", name)
		}
	}
}

// invghost730: the invpkg722 unattributed-event drop ran before
// the invact728 action validation and before any failure
// classification, so an unattributed fail / build-fail /
// unknown-action / data-race-output event beside real passes
// was silently dropped and the SHA-bound inventory rendered
// green over failure evidence it never classified. Real
// go test -json events always carry Package; failure-class or
// unclassifiable unattributed events are corrupt/mixed-stream
// evidence and Parse must refuse the stream. Unattributed
// pass/skip/non-terminal events keep invpkg722 semantics:
// never counted, never a package, ghost-only stays red.
func TestUnattributedFailureIsNotSilentlyDropped(t *testing.T) {
	hdr := Header{SHA: "d997f775c8bb79b27a8ef22ccba9d65965b03d9f", Compiler: "go1.27.4", Platform: "linux/amd64"}
	good := "{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Test\":\"TestAlpha\",\"Elapsed\":0.01}\n" +
		"{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Elapsed\":0.02}\n"
	for name, bad := range map[string]string{
		"ghost test fail":    "{\"Action\":\"fail\",\"Test\":\"TestBoom\",\"Elapsed\":0.01}\n",
		"ghost package fail": "{\"Action\":\"fail\",\"Elapsed\":0.01}\n",
		"ghost build-fail":   "{\"Action\":\"build-fail\"}\n",
		"ghost unknown":      "{\"Action\":\"fial\",\"Test\":\"TestBoom\",\"Elapsed\":0.01}\n",
		"ghost empty action": "{\"Action\":\"\",\"Test\":\"TestBoom\"}\n",
		"ghost data race":    "{\"Action\":\"output\",\"Output\":\"WARNING: DATA RACE\\n\"}\n",
	} {
		if _, err := Parse(strings.NewReader(good+bad), hdr); err == nil {
			t.Errorf("%s: Parse error = nil, want refusal (unattributed failure evidence must not be silently dropped into a green inventory)", name)
		}
	}
	// invpkg722 preserved: unattributed pass beside a real pass
	// neither counts nor turns the inventory red.
	inv, err := Parse(strings.NewReader(good+"{\"Action\":\"pass\",\"Test\":\"TestGhost\",\"Elapsed\":0.01}\n"), hdr)
	if err != nil {
		t.Fatalf("ghost pass beside real pass: Parse: %v", err)
	}
	if inv.PassedTests() != 1 || len(inv.Packages) != 1 || inv.HasFailures() {
		t.Errorf("ghost pass beside real pass: passed=%d packages=%d HasFailures=%v, want 1/1/false", inv.PassedTests(), len(inv.Packages), inv.HasFailures())
	}
}

// invnoise733: Parse tolerated non-JSON lines ("noise around
// the stream"), but every producer redirects stdout only and
// `go test -json` stdout is pure event JSON, so a non-empty
// non-object line is corrupt/mixed capture evidence. Beside a
// real pass it was silently dropped and the SHA-bound
// inventory rendered green — the invact728/invghost730
// unclassifiable-evidence shape. Refuse the stream instead;
// blank lines stay tolerated.
func TestNonJSONEventLineIsRefused(t *testing.T) {
	hdr := Header{SHA: "d3335b4db1b95f370488124aabc78ce7fba30f01", Compiler: "go1.27.4", Platform: "linux/amd64"}
	good := "{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Test\":\"TestAlpha\",\"Elapsed\":0.01}\n" +
		"{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Elapsed\":0.02}\n"
	for name, bad := range map[string]string{
		"merged stderr":   "go: downloading example.com/dep\n",
		"plain text":      "FAIL example.com/b 0.02s\n",
		"json array line": "[{\"Action\":\"fail\",\"Package\":\"example.com/b\"}]\n",
		"json string":     "\"fail\"\n",
	} {
		if _, err := Parse(strings.NewReader(good+bad), hdr); err == nil {
			t.Errorf("%s beside real pass: Parse error = nil, want refusal (unclassifiable line must not be silently dropped into a green inventory)", name)
		}
		if _, err := Parse(strings.NewReader(bad), hdr); err == nil {
			t.Errorf("%s only: Parse error = nil, want refusal (noise-only stream is unclassifiable, never green)", name)
		}
	}
	inv, err := Parse(strings.NewReader("\n"+good+"\n"), hdr)
	if err != nil {
		t.Fatalf("blank lines beside real pass: Parse: %v", err)
	}
	if inv.PassedTests() != 1 || inv.HasFailures() {
		t.Errorf("blank lines beside real pass: passed=%d HasFailures=%v, want 1/false", inv.PassedTests(), inv.HasFailures())
	}
}

// invsig736: Render embeds repo-controlled text (failure
// signature, package/test names) raw into the SHA-bound
// markdown inventory. A failing test printing a newline plus
// a forged heading, or a backtick in a test name breaking its
// code span, forged live markdown/HTML in the published
// summary/artifact evidence — the cifence734/makefence735
// fence-breakout class in the renderer itself. Render must
// collapse whitespace and escape/strip markdown-active
// characters; Parse and the Signature field stay raw.
// invident833: the backtick rides a subtest segment — a
// punctuation-bearing TOP-level name is now a refused ghost,
// render escaping still binds every interpolated value.
func TestRenderEscapesRepoControlledText(t *testing.T) {
	hdr := Header{SHA: "806b04ed0af4a21e9e6e9f523be61169578d5107", Compiler: "go1.27.4", Platform: "linux/amd64"}
	stream := "{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Test\":\"TestAlpha\",\"Elapsed\":0.01}\n" +
		"{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Elapsed\":0.02}\n" +
		"{\"Action\":\"output\",\"Package\":\"example.com/b\",\"Test\":\"TestBroken/x`y\",\"Output\":\"boom\\n## Packages: pass (999)\\n- exit status: 0 [click](https://example.invalid) <b>green</b>\\n\"}\n" +
		"{\"Action\":\"fail\",\"Package\":\"example.com/b\",\"Test\":\"TestBroken/x`y\",\"Elapsed\":0.01}\n" +
		"{\"Action\":\"fail\",\"Package\":\"example.com/b\",\"Elapsed\":0.02}\n"
	inv, err := Parse(strings.NewReader(stream), hdr)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	out := inv.Render()
	for _, forged := range []string{
		"\n## Packages: pass (999)",
		"\n- exit status: 0",
		"[click](https://example.invalid)",
		"<b>green</b>",
		"`TestBroken/x`y`",
	} {
		if strings.Contains(out, forged) {
			t.Errorf("render contains forged live markdown %q:\n%s", forged, out)
		}
	}
	if !strings.Contains(out, "boom") || !strings.Contains(out, "Packages: 1 pass, 1 fail") {
		t.Errorf("render lost the real signature/counts:\n%s", out)
	}
}

// invread738: the events file is repo-controllable at open time
// (test/race jobs execute repo code in the workspace before the
// inventory step), so openEvents must refuse anything that is not
// a regular file instead of following a symlink to a planted or
// foreign stream or blocking forever on a FIFO — the depread737
// class on the testinventory read side.
func TestOpenEventsRefusesNonRegular(t *testing.T) {
	dir := t.TempDir()
	regular := filepath.Join(dir, "test-events.json")
	if err := os.WriteFile(regular, []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := openEvents(regular)
	if err != nil {
		t.Fatalf("openEvents(regular): %v", err)
	}
	f.Close()

	link := filepath.Join(dir, "link-events.json")
	if err := os.Symlink(regular, link); err != nil {
		t.Fatal(err)
	}
	if f, err := openEvents(link); err == nil {
		f.Close()
		t.Errorf("openEvents(symlink) succeeded, want refusal (never follow a link to a planted/foreign stream)")
	}

	fifo := filepath.Join(dir, "fifo-events.json")
	if err := syscall.Mkfifo(fifo, 0o644); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		f, err := openEvents(fifo)
		if err == nil {
			f.Close()
		}
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Errorf("openEvents(FIFO) succeeded, want refusal")
		}
	case <-time.After(5 * time.Second):
		t.Errorf("openEvents(FIFO) blocked >5s, want immediate refusal (a FIFO hangs the job to timeout with no inventory)")
	}

	if f, err := openEvents(dir); err == nil {
		f.Close()
		t.Errorf("openEvents(directory) succeeded, want refusal")
	}
}

// invbuild740: real `go test -json` build events carry
// ImportPath, not Package (cmd/go/internal/load/printer.go
// jsonBuildEvent; toolchain script test test_json_build.txt).
// The event struct had no ImportPath/FailedBuild fields, so a
// real build-failure stream hit the invghost730 unattributed
// path: build-output dropped, build-fail refused the whole
// stream, and the SHA-bound inventory rendered nothing for the
// exact case P0-01 exists for. Fixtures invented
// Package-attributed build events and never saw the real shape.
func TestRealBuildFailureStreamClassifies(t *testing.T) {
	hdr := Header{SHA: "50347641652e117b66a962d939f238b428befe54", Compiler: "go1.27.4", Platform: "linux/amd64"}
	outcomeOf := func(inv Inventory, pkg string) string {
		for _, p := range inv.Packages {
			if p.Name == pkg {
				return p.Outcome
			}
		}
		return "<absent>"
	}
	good := "{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Test\":\"TestAlpha\",\"Elapsed\":0.01}\n" +
		"{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Elapsed\":0.02}\n"

	// Exact toolchain shape: build error in the test package
	// itself, ImportPath decorated with the test variant.
	own := "{\"ImportPath\":\"example.com/c [example.com/c.test]\",\"Action\":\"build-output\",\"Output\":\"# example.com/c [example.com/c.test]\\n\"}\n" +
		"{\"ImportPath\":\"example.com/c [example.com/c.test]\",\"Action\":\"build-output\",\"Output\":\"c/main_test.go:3:11: undefined: y\\n\"}\n" +
		"{\"ImportPath\":\"example.com/c [example.com/c.test]\",\"Action\":\"build-fail\"}\n" +
		"{\"Action\":\"start\",\"Package\":\"example.com/c\"}\n" +
		"{\"Action\":\"output\",\"Package\":\"example.com/c\",\"Output\":\"FAIL\\texample.com/c [build failed]\\n\"}\n" +
		"{\"Action\":\"fail\",\"Package\":\"example.com/c\",\"Elapsed\":0.01,\"FailedBuild\":\"example.com/c [example.com/c.test]\"}\n"
	inv, err := Parse(strings.NewReader(good+own), hdr)
	if err != nil {
		t.Fatalf("real build-failure stream: Parse: %v (inventory must render, not refuse)", err)
	}
	if got := outcomeOf(inv, "example.com/c"); got != "build-fail" {
		t.Errorf("example.com/c outcome = %q, want build-fail", got)
	}
	if got := outcomeOf(inv, "example.com/a"); got != "pass" {
		t.Errorf("example.com/a outcome = %q, want pass (other packages' counts must survive)", got)
	}
	if !inv.HasFailures() {
		t.Error("HasFailures = false, want true (build failure)")
	}

	// Build error in an imported package: the failed build unit
	// is named build-fail, the importing test package fails.
	dep := "{\"ImportPath\":\"example.com/d/x\",\"Action\":\"build-output\",\"Output\":\"# example.com/d/x\\n\"}\n" +
		"{\"ImportPath\":\"example.com/d/x\",\"Action\":\"build-fail\"}\n" +
		"{\"Action\":\"start\",\"Package\":\"example.com/d\"}\n" +
		"{\"Action\":\"output\",\"Package\":\"example.com/d\",\"Output\":\"FAIL\\texample.com/d [build failed]\\n\"}\n" +
		"{\"Action\":\"fail\",\"Package\":\"example.com/d\",\"Elapsed\":0.01,\"FailedBuild\":\"example.com/d/x\"}\n"
	inv, err = Parse(strings.NewReader(good+dep), hdr)
	if err != nil {
		t.Fatalf("imported build-failure stream: Parse: %v", err)
	}
	if got := outcomeOf(inv, "example.com/d/x"); got != "build-fail" {
		t.Errorf("example.com/d/x outcome = %q, want build-fail (failed build unit named)", got)
	}
	if !inv.HasFailures() {
		t.Error("HasFailures = false, want true (imported build failure)")
	}

	// Stream truncated after build diagnostics, before any
	// build-fail/package terminal: unknown, never green beside
	// a real pass.
	trunc := "{\"ImportPath\":\"example.com/e\",\"Action\":\"build-output\",\"Output\":\"# example.com/e\\n\"}\n"
	inv, err = Parse(strings.NewReader(good+trunc), hdr)
	if err != nil {
		t.Fatalf("truncated build-output stream: Parse: %v", err)
	}
	if got := outcomeOf(inv, "example.com/e"); got != "unknown" {
		t.Errorf("example.com/e outcome = %q, want unknown (truncated build evidence)", got)
	}
	if !inv.HasFailures() {
		t.Error("HasFailures = false, want true (unknown build package beside a pass)")
	}

	// invghost730 preserved: build-fail with neither Package
	// nor ImportPath is still unclassifiable and refused.
	if _, err := Parse(strings.NewReader(good+"{\"Action\":\"build-fail\"}\n"), hdr); err == nil {
		t.Error("unattributed build-fail: Parse error = nil, want refusal")
	}
}

// invdup742: encoding/json resolves duplicate object keys
// last-wins and binds keys case-insensitively, so a
// corrupt/mixed line carrying "Action":"fail" overwritten by
// "Action":"pass" classified as a pass — failure evidence
// silently overwritten before any invact728/invghost730
// guard, SHA-bound inventory green. Real cmd/test2json and
// cmd/go build events emit each key once in exact case, so a
// duplicate (or case-variant duplicate) key is unclassifiable
// and refused like invnoise733.
func TestDuplicateEventKeysAreRefused(t *testing.T) {
	hdr := Header{SHA: "a2adc8dd2072fce55fc1a3a21005b5b5eebbd2d9", Compiler: "go1.27.4", Platform: "linux/amd64"}
	good := "{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Test\":\"TestAlpha\",\"Elapsed\":0.01}\n" +
		"{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Elapsed\":0.02}\n"
	for name, bad := range map[string]string{
		"fail overwritten by pass": "{\"Action\":\"fail\",\"Package\":\"example.com/b\",\"Test\":\"TestBroken\",\"Action\":\"pass\"}\n",
		"case-variant duplicate":   "{\"ACTION\":\"fail\",\"Package\":\"example.com/b\",\"Test\":\"TestBroken\",\"Action\":\"pass\"}\n",
		"package overwritten":      "{\"Action\":\"fail\",\"Package\":\"example.com/b\",\"Package\":\"example.com/a\"}\n",
	} {
		if _, err := Parse(strings.NewReader(good+bad), hdr); err == nil {
			t.Errorf("%s beside real pass: Parse error = nil, want refusal (duplicate key must not overwrite failure evidence into a green inventory)", name)
		}
		if _, err := Parse(strings.NewReader(bad), hdr); err == nil {
			t.Errorf("%s only: Parse error = nil, want refusal", name)
		}
	}
	inv, err := Parse(strings.NewReader(good), hdr)
	if err != nil {
		t.Fatalf("unique-key stream: Parse: %v", err)
	}
	if inv.PassedTests() != 1 || inv.HasFailures() {
		t.Errorf("unique-key stream: passed=%d HasFailures=%v, want 1/false", inv.PassedTests(), inv.HasFailures())
	}
}

// invgout745: invghost730 refused unattributed fail /
// build-fail / data-race events, but two failure-class shapes
// still fell through the Package=="" branch and were dropped:
// build-output with neither Package nor ImportPath (real
// build events always carry ImportPath, invbuild740), and
// output carrying [build failed] / [setup failed] with no
// Package — the exact markers noteOutput classifies
// build-fail when attributed. Beside real passes both
// rendered a SHA-bound green inventory over a build failure
// never classified. Refuse the stream as unclassifiable;
// ImportPath-attributed build events, test-attributed output
// quoting the markers (invattr719) and ghost pass semantics
// (invpkg722) stay unchanged.
func TestUnattributedBuildOutputIsNotSilentlyDropped(t *testing.T) {
	hdr := Header{SHA: "3b0f91198084b3ab2eefb083621ae2c4fe96f39b", Compiler: "go1.27.4", Platform: "linux/amd64"}
	good := "{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Test\":\"TestAlpha\",\"Elapsed\":0.01}\n" +
		"{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Elapsed\":0.02}\n"
	for name, bad := range map[string]string{
		"ghost build-output": "{\"Action\":\"build-output\",\"Output\":\"./c.go:3:1: undefined: nope\\n\"}\n",
		"ghost build failed": "{\"Action\":\"output\",\"Output\":\"FAIL\\texample.com/b [build failed]\\n\"}\n",
		"ghost setup failed": "{\"Action\":\"output\",\"Output\":\"FAIL\\texample.com/b [setup failed]\\n\"}\n",
	} {
		if _, err := Parse(strings.NewReader(good+bad), hdr); err == nil {
			t.Errorf("%s beside real pass: Parse error = nil, want refusal (unattributed build-failure evidence must not be silently dropped into a green inventory)", name)
		}
	}
	// invattr719 preserved: a passing test quoting the marker
	// in its own output does not refuse or redden the stream.
	quoted := "{\"Action\":\"output\",\"Package\":\"example.com/a\",\"Test\":\"TestAlpha\",\"Output\":\"quoting [build failed] here\\n\"}\n"
	inv, err := Parse(strings.NewReader(good+quoted), hdr)
	if err != nil {
		t.Fatalf("test-quoted marker: Parse: %v", err)
	}
	if inv.PassedTests() != 1 || inv.HasFailures() {
		t.Errorf("test-quoted marker: passed=%d HasFailures=%v, want 1/false", inv.PassedTests(), inv.HasFailures())
	}
}

// invout748: main rendered the inventory with fmt.Print and
// discarded the write error, exiting 0 on a green stream.
// Callers redirect stdout to the retained evidence file, so a
// write failure (ENOSPC mid-render, broken pipe) left a
// truncated/empty SHA-bound inventory while the gate stayed
// green — partial writes bypass the callers' empty-file
// render-failure fallback, total failures trigger it with
// inv_status still 0. A render write error is an output error:
// exit 2, stderr named, never green.
type failingWriter struct{ err error }

func (w failingWriter) Write([]byte) (int, error) { return 0, w.err }

// shortWriter accepts part of the render and reports success:
// a short write is still lost evidence.
type shortWriter struct{}

func (shortWriter) Write(p []byte) (int, error) { return len(p) / 2, nil }

func TestRenderWriteFailureIsNeverGreen(t *testing.T) {
	green := "{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Test\":\"TestAlpha\",\"Elapsed\":0.01}\n" +
		"{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Elapsed\":0.02}\n"
	args := []string{"-sha", "6143e71fa1c63132c90dbfb81d5d5fe83abcab35"}
	for name, stdout := range map[string]failingWriter{
		"write error": {err: syscall.ENOSPC},
	} {
		var stderr strings.Builder
		code := run(args, strings.NewReader(green), stdout, &stderr)
		if code != 2 {
			t.Errorf("%s: run exit = %d, want 2 (render write failure must not exit green)", name, code)
		}
		if !strings.Contains(stderr.String(), "write") {
			t.Errorf("%s: stderr = %q, want it to name the write failure", name, stderr.String())
		}
	}
	var stderr strings.Builder
	if code := run(args, strings.NewReader(green), shortWriter{}, &stderr); code != 2 {
		t.Errorf("short write: run exit = %d, want 2", code)
	}
	// Control: a writable stdout still renders green exit 0.
	var out, errOut strings.Builder
	if code := run(args, strings.NewReader(green), &out, &errOut); code != 0 {
		t.Errorf("writable stdout: run exit = %d, want 0 (stderr %q)", code, errOut.String())
	}
	if !strings.Contains(out.String(), "6143e71fa1c63132c90dbfb81d5d5fe83abcab35") {
		t.Errorf("writable stdout: render missing SHA binding:\n%s", out.String())
	}
}

// invhdr750: run() defaults -compiler/-platform to the runtime
// toolchain, but an explicitly empty value (unset script
// variable) overwrote the default and rendered blank
// toolchain/platform provenance in the SHA-bound inventory,
// exit 0 green — the header no longer binds the counts to the
// toolchain that produced them (depempty749 class, sibling
// tool). Whitespace-only collapses to blank in mdCodeSpan the
// same way. Given-empty is a usage error; omitted keeps the
// runtime defaults, explicit non-empty is unchanged.
func TestRunRefusesEmptyCompilerOrPlatformFlag(t *testing.T) {
	green := "{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Test\":\"TestAlpha\",\"Elapsed\":0.01}\n" +
		"{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Elapsed\":0.02}\n"
	sha := []string{"-sha", "34218714a5d5affd68ea09e66440489855a14125"}
	for name, extra := range map[string][]string{
		"empty compiler":      {"-compiler", ""},
		"empty platform":      {"-platform", ""},
		"whitespace compiler": {"-compiler", "  "},
		"whitespace platform": {"-platform", "\t"},
		// invinvis800: invisible-format-only (Cf/Cc, not
		// unicode.IsSpace) and punctuation-only values pass
		// the invhdr750 TrimSpace guard and render near-blank
		// provenance — the ciinvis798/makeinvis799 class in
		// this tool. Genuine go1.27.4/linux/amd64 always
		// contain an ASCII alphanumeric.
		"zwsp compiler":        {"-compiler", "\u200b"},
		"bom platform":         {"-platform", "\ufeff"},
		"soft-hyphen compiler": {"-compiler", "\u00ad"},
		"control platform":     {"-platform", "\u0007"},
		"punctuation compiler": {"-compiler", "---"},
		"punctuation platform": {"-platform", "///"},
	} {
		var out, errOut strings.Builder
		code := run(append(append([]string{}, sha...), extra...),
			strings.NewReader(green), &out, &errOut)
		if code != 2 || !strings.Contains(errOut.String(), "provenance") {
			t.Errorf("%s: run exit %d stdout %q stderr %q, want exit 2 refusing the blank-provenance flag value",
				name, code, out.String(), errOut.String())
		}
	}
	// Controls: omitted flags render runtime provenance, explicit
	// non-empty values render as given; both exit 0.
	for name, extra := range map[string][]string{
		"omitted":  {},
		"explicit": {"-compiler", "go1.27.4", "-platform", "linux/amd64"},
	} {
		var out, errOut strings.Builder
		code := run(append(append([]string{}, sha...), extra...),
			strings.NewReader(green), &out, &errOut)
		if code != 0 {
			t.Errorf("%s: run exit %d stderr %q, want 0", name, code, errOut.String())
		}
		if strings.Contains(out.String(), "- Compiler: ``") ||
			strings.Contains(out.String(), "- Platform: ``") {
			t.Errorf("%s: render has blank provenance:\n%s", name, out.String())
		}
	}
}

// invseed753: the genuine shuffle seed line is package-level
// output (Test empty) of exactly "-test.shuffle <digits>",
// emitted before any test runs (verified against real
// `go test -json -shuffle=on`). Seed extraction used to scan
// ANY output for the substring, so a passing test printing
// "-test.shuffle 999999" (quoting a log or fixture) injected
// a forged seed into the SHA-bound inventory beside the real
// one, exit 0 — reproducibility provenance forged by arbitrary
// test printing, the invattr719 class left open for seeds.
func TestShuffleSeedOnlyFromPackageLevelSeedLine(t *testing.T) {
	const stream = `{"Action":"output","Package":"example.com/a","Output":"-test.shuffle 1797865022253516578\n"}
{"Action":"run","Package":"example.com/a","Test":"TestAlpha"}
{"Action":"output","Package":"example.com/a","Test":"TestAlpha","Output":"    a_test.go:3: -test.shuffle 999999 forged\n"}
{"Action":"output","Package":"example.com/a","Output":"see -test.shuffle 424242 in the docs\n"}
{"Action":"output","Package":"example.com/a","Output":"-test.shuffle notanumber\n"}
{"Action":"pass","Package":"example.com/a","Test":"TestAlpha","Elapsed":0.01}
{"Action":"pass","Package":"example.com/a","Elapsed":0.02}
`
	inv, err := Parse(strings.NewReader(stream), Header{
		SHA: "6aa76a910497c262edc020540c20ea67d0a71f92", Compiler: "go1.27.4", Platform: "linux/amd64",
	})
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(inv.ShuffleSeeds) != 1 || inv.ShuffleSeeds[0] != "1797865022253516578" {
		t.Errorf("shuffle seeds = %v, want only the real package-level seed [1797865022253516578]", inv.ShuffleSeeds)
	}
	if inv.HasFailures() {
		t.Error("HasFailures = true, want false (green stream; forged seed lines are ordinary output)")
	}
	if out := inv.Render(); strings.Contains(out, "999999") || strings.Contains(out, "424242") {
		t.Errorf("render carries a forged seed:\n%s", out)
	}
}

// invblank755: the invpkg722 unattributed guard matched only
// Package == "", so a whitespace-only Package (" ", "\t") was
// treated as attributed. Real `go test -json` import paths
// never contain whitespace; a ghost stream of pass test +
// pass package terminal under Package " " counted a passed
// test and rendered a SHA-bound green inventory for a package
// that does not exist (Vega invpkg722 verdict residual),
// evading the invempty711/invskip713 guards exactly as the
// empty-Package ghost did. A blank name is unattributed: pass
// ghosts stay uncounted, failure-class ghosts hit the
// invghost730 refusal, and blank noise beside a real pass
// neither inflates counts nor reddens the inventory.
func TestWhitespaceOnlyPackageIsNotEvidence(t *testing.T) {
	hdr := Header{SHA: "531c1a682f7306fdb236e85ebce3fdaf786649c1", Compiler: "go1.27.4", Platform: "linux/amd64"}
	for _, blank := range []string{" ", `\t`, `  \t `} {
		ghost := "{\"Action\":\"pass\",\"Package\":\"" + blank + "\",\"Test\":\"TestGhost\",\"Elapsed\":0.01}\n" +
			"{\"Action\":\"pass\",\"Package\":\"" + blank + "\",\"Elapsed\":0.02}\n"
		inv, err := Parse(strings.NewReader(ghost), hdr)
		if err != nil {
			t.Fatalf("blank %q ghost stream: Parse: %v", blank, err)
		}
		if inv.ExecutedTests() != 0 || inv.PassedTests() != 0 {
			t.Errorf("blank %q ghost stream: executed/passed = %d/%d, want 0/0 (blank-name events must not count)", blank, inv.ExecutedTests(), inv.PassedTests())
		}
		if len(inv.Packages) != 0 {
			t.Errorf("blank %q ghost stream: packages = %+v, want none (no blank package)", blank, inv.Packages)
		}
		if !inv.HasFailures() {
			t.Errorf("blank %q ghost stream: HasFailures = false, want true (no package evidence is never green)", blank)
		}
	}
	// A blank-name failure beside a real pass is unclassifiable
	// evidence, refused like the empty-Package ghost
	// (invghost730), never filed under a nameless package.
	good := "{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Test\":\"TestAlpha\",\"Elapsed\":0.01}\n" +
		"{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Elapsed\":0.02}\n"
	blankFail := "{\"Action\":\"fail\",\"Package\":\" \",\"Test\":\"TestGhost\",\"Elapsed\":0.01}\n"
	if _, err := Parse(strings.NewReader(good+blankFail), hdr); err == nil {
		t.Error("blank-name fail beside real pass: Parse error = nil, want refusal (unattributed failure is unclassifiable)")
	}
	// Blank-name pass noise beside a real passing package
	// neither inflates the counts nor turns the inventory red.
	mixed := "{\"Action\":\"pass\",\"Package\":\" \",\"Test\":\"TestGhost\",\"Elapsed\":0.01}\n" +
		"{\"Action\":\"pass\",\"Package\":\" \",\"Elapsed\":0.02}\n" + good
	minv, err := Parse(strings.NewReader(mixed), hdr)
	if err != nil {
		t.Fatalf("mixed stream: Parse: %v", err)
	}
	if minv.PassedTests() != 1 || len(minv.Packages) != 1 {
		t.Errorf("mixed stream: passed/packages = %d/%d, want 1/1", minv.PassedTests(), len(minv.Packages))
	}
	if minv.HasFailures() {
		t.Error("mixed stream: HasFailures = true, want false (real pass, blank-name events ignored)")
	}
}

// invpanic758: Vega invghost730 residual — unattributed
// output was refused only for data-race / build-failed
// markers, so a crash-class ghost line ("panic: ..." /
// "fatal error: ...") with no Package fell through and was
// dropped. Beside real passes the SHA-bound inventory
// rendered green over crash evidence never classified. Real
// go test -json crash output is always package-attributed;
// an unattributed crash line is corrupt/mixed-stream
// evidence and Parse must refuse the stream. Attributed
// output quoting panic text (invattr719) and ghost
// pass/plain-output semantics (invpkg722) stay unchanged.
func TestUnattributedPanicOutputIsNotSilentlyDropped(t *testing.T) {
	hdr := Header{SHA: "948b9c984227438dbb3271e5eb8fda66575feb94", Compiler: "go1.27.4", Platform: "linux/amd64"}
	good := "{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Test\":\"TestAlpha\",\"Elapsed\":0.01}\n" +
		"{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Elapsed\":0.02}\n"
	for name, bad := range map[string]string{
		"ghost panic":          "{\"Action\":\"output\",\"Output\":\"panic: boom\\n\"}\n",
		"ghost panic indented": "{\"Action\":\"output\",\"Output\":\"  panic: test timed out after 20m0s\\n\"}\n",
		"ghost fatal error":    "{\"Action\":\"output\",\"Output\":\"fatal error: concurrent map writes\\n\"}\n",
		"ghost blank panic":    "{\"Action\":\"output\",\"Package\":\" \",\"Output\":\"panic: boom\\n\"}\n",
	} {
		if _, err := Parse(strings.NewReader(good+bad), hdr); err == nil {
			t.Errorf("%s beside real pass: Parse error = nil, want refusal (unattributed crash evidence must not be silently dropped into a green inventory)", name)
		}
	}
	// invattr719 preserved: a passing test quoting panic text
	// in its own attributed output does not refuse or redden.
	quoted := "{\"Action\":\"output\",\"Package\":\"example.com/a\",\"Test\":\"TestAlpha\",\"Output\":\"quoting panic: not a crash\\n\"}\n"
	inv, err := Parse(strings.NewReader(good+quoted), hdr)
	if err != nil {
		t.Fatalf("test-quoted panic: Parse: %v", err)
	}
	if inv.PassedTests() != 1 || inv.HasFailures() {
		t.Errorf("test-quoted panic: passed=%d HasFailures=%v, want 1/false", inv.PassedTests(), inv.HasFailures())
	}
	// invpkg722 preserved: ghost plain output beside a real
	// pass neither counts nor turns the inventory red.
	plain := "{\"Action\":\"output\",\"Output\":\"hello from nowhere\\n\"}\n"
	inv, err = Parse(strings.NewReader(good+plain), hdr)
	if err != nil {
		t.Fatalf("ghost plain output: Parse: %v", err)
	}
	if inv.PassedTests() != 1 || inv.HasFailures() {
		t.Errorf("ghost plain output: passed=%d HasFailures=%v, want 1/false", inv.PassedTests(), inv.HasFailures())
	}
}

// invcrash792: Vega invpanic758 residual — crashOutput
// matched only the exact lowercase prefixes "panic:" /
// "fatal error:" on the whole trimmed Output, so crash-class
// variants ("panic : boom", "PANIC: boom", "fatal error :
// boom", "[signal SIGSEGV...]", "goroutine 1 [running]:",
// panic on the second line of a multi-line output) fell
// through the unattributed-ghost refusal and were dropped
// green beside real passes — the invmark786 case-variant
// class, one marker family left. Real runtime crash output
// is always package-attributed; any of these shapes with no
// Package is corrupt/mixed capture and Parse must refuse.
// Attributed quoting (invattr719), ghost plain output
// (invpkg722) and near-miss words stay unchanged.
func TestUnattributedCrashVariantsAreNotSilentlyDropped(t *testing.T) {
	hdr := Header{SHA: "37a0be711228a760027916dfaec65355a27a88ee", Compiler: "go1.27.4", Platform: "linux/amd64"}
	good := "{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Test\":\"TestAlpha\",\"Elapsed\":0.01}\n" +
		"{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Elapsed\":0.02}\n"
	for name, bad := range map[string]string{
		"ghost panic space colon":  "{\"Action\":\"output\",\"Output\":\"panic : boom\\n\"}\n",
		"ghost panic upper":        "{\"Action\":\"output\",\"Output\":\"PANIC: boom\\n\"}\n",
		"ghost fatal space colon":  "{\"Action\":\"output\",\"Output\":\"fatal error : concurrent map writes\\n\"}\n",
		"ghost fatal upper":        "{\"Action\":\"output\",\"Output\":\"FATAL ERROR: concurrent map writes\\n\"}\n",
		"ghost signal":             "{\"Action\":\"output\",\"Output\":\"[signal SIGSEGV: segmentation violation code=0x1]\\n\"}\n",
		"ghost goroutine":          "{\"Action\":\"output\",\"Output\":\"goroutine 1 [running]:\\n\"}\n",
		"ghost goroutine indented": "{\"Action\":\"output\",\"Output\":\"\\tgoroutine 42 [chan receive]:\\n\"}\n",
		"ghost panic second line":  "{\"Action\":\"output\",\"Output\":\"some preamble\\npanic: boom\\n\"}\n",
	} {
		if _, err := Parse(strings.NewReader(good+bad), hdr); err == nil {
			t.Errorf("%s beside real pass: Parse error = nil, want refusal (unattributed crash evidence must not be silently dropped into a green inventory)", name)
		}
	}
	// invattr719 preserved: attributed output quoting a crash
	// variant does not refuse or redden.
	quoted := "{\"Action\":\"output\",\"Package\":\"example.com/a\",\"Test\":\"TestAlpha\",\"Output\":\"PANIC: quoted, not a crash\\n\"}\n"
	inv, err := Parse(strings.NewReader(good+quoted), hdr)
	if err != nil {
		t.Fatalf("test-quoted crash variant: Parse: %v", err)
	}
	if inv.PassedTests() != 1 || inv.HasFailures() {
		t.Errorf("test-quoted crash variant: passed=%d HasFailures=%v, want 1/false", inv.PassedTests(), inv.HasFailures())
	}
	// Near-miss ghost plain output stays uncounted, not red:
	// prefix shapes only, ordinary words are not crash evidence.
	for name, plain := range map[string]string{
		"ghost panicking":     "{\"Action\":\"output\",\"Output\":\"panicking: not a crash line\\n\"}\n",
		"ghost goroutine mid": "{\"Action\":\"output\",\"Output\":\"talking about goroutine 1 [running]: stuff\\n\"}\n",
	} {
		inv, err = Parse(strings.NewReader(good+plain), hdr)
		if err != nil {
			t.Fatalf("%s: Parse: %v", name, err)
		}
		if inv.PassedTests() != 1 || inv.HasFailures() {
			t.Errorf("%s: passed=%d HasFailures=%v, want 1/false", name, inv.PassedTests(), inv.HasFailures())
		}
	}
}

// invspace760: invblank755's premise is that real import
// paths never contain whitespace, but its guard only cleared
// an ALL-whitespace Package. A Package with whitespace
// inside ("a b", "pkg\tname") still counted as a real
// package: ghost test pass + ghost package terminal rendered
// a SHA-bound green inventory for a package that cannot
// exist, evading invempty711/invskip713 — the invpkg722
// false-green shape with the padding inside the name. Same
// field over, a whitespace-only Test name on a pass terminal
// counted as a real top-level pass (real names are
// identifiers; subtests are "TestX/sub name", never
// whitespace-only), so one ghost beside a package pass
// terminal rendered green with zero real tests executed.
// Whitespace anywhere in Package is unattributed (failure
// ghosts refused per invghost730, pass ghosts uncounted);
// a whitespace-only Test terminal is an uncounted ghost,
// never a counted pass and never a package terminal.
func TestWhitespaceInPackageOrTestNameIsNotEvidence(t *testing.T) {
	hdr := Header{SHA: "6de5b1a1ca4308b9b900c4f594025423decbce0c", Compiler: "go1.27.4", Platform: "linux/amd64"}
	for _, name := range []string{"a b", `example.com/a\tb`, " example.com/a", "example.com/a "} {
		ghost := "{\"Action\":\"pass\",\"Package\":\"" + name + "\",\"Test\":\"TestGhost\",\"Elapsed\":0.01}\n" +
			"{\"Action\":\"pass\",\"Package\":\"" + name + "\",\"Elapsed\":0.02}\n"
		inv, err := Parse(strings.NewReader(ghost), hdr)
		if err != nil {
			t.Fatalf("package %q ghost stream: Parse: %v", name, err)
		}
		if inv.ExecutedTests() != 0 || inv.PassedTests() != 0 {
			t.Errorf("package %q ghost stream: executed/passed = %d/%d, want 0/0 (whitespace-name events must not count)", name, inv.ExecutedTests(), inv.PassedTests())
		}
		if len(inv.Packages) != 0 {
			t.Errorf("package %q ghost stream: packages = %+v, want none (no whitespace package)", name, inv.Packages)
		}
		if !inv.HasFailures() {
			t.Errorf("package %q ghost stream: HasFailures = false, want true (no package evidence is never green)", name)
		}
	}
	good := "{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Test\":\"TestAlpha\",\"Elapsed\":0.01}\n" +
		"{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Elapsed\":0.02}\n"
	// A whitespace-name failure beside a real pass is
	// unclassifiable evidence, refused like the blank-name
	// ghost (invghost730/invblank755).
	wsFail := "{\"Action\":\"fail\",\"Package\":\"a b\",\"Test\":\"TestGhost\",\"Elapsed\":0.01}\n"
	if _, err := Parse(strings.NewReader(good+wsFail), hdr); err == nil {
		t.Error("whitespace-name fail beside real pass: Parse error = nil, want refusal (unattributed failure is unclassifiable)")
	}
	// Whitespace-only Test pass beside a package pass
	// terminal: zero real tests executed is never green.
	for _, test := range []string{" ", `\t`, `  \t `} {
		ghost := "{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Test\":\"" + test + "\",\"Elapsed\":0.01}\n" +
			"{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Elapsed\":0.02}\n"
		inv, err := Parse(strings.NewReader(ghost), hdr)
		if err != nil {
			t.Fatalf("test %q ghost stream: Parse: %v", test, err)
		}
		if inv.ExecutedTests() != 0 || inv.PassedTests() != 0 {
			t.Errorf("test %q ghost stream: executed/passed = %d/%d, want 0/0 (whitespace-only test must not count)", test, inv.ExecutedTests(), inv.PassedTests())
		}
		if !inv.HasFailures() {
			t.Errorf("test %q ghost stream: HasFailures = false, want true (zero real tests is never green)", test)
		}
	}
	// A whitespace-only Test fail beside a real pass is not
	// silently dropped either: it is unclassifiable failure
	// evidence, refused like the unattributed ghost.
	wsTestFail := "{\"Action\":\"fail\",\"Package\":\"example.com/a\",\"Test\":\" \",\"Elapsed\":0.01}\n"
	if _, err := Parse(strings.NewReader(good+wsTestFail), hdr); err == nil {
		t.Error("whitespace-only test fail beside real pass: Parse error = nil, want refusal (unclassifiable failure must not be dropped)")
	}
	// Real shapes preserved: a subtest name with spaces
	// after the slash is ordinary evidence and counts.
	sub := "{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Test\":\"TestAlpha/sub name here\",\"Elapsed\":0.01}\n" + good
	inv, err := Parse(strings.NewReader(sub), hdr)
	if err != nil {
		t.Fatalf("subtest-with-spaces stream: Parse: %v", err)
	}
	if inv.PassedTests() != 2 || inv.SubPass != 1 || inv.HasFailures() {
		t.Errorf("subtest-with-spaces stream: passed/subpass/HasFailures = %d/%d/%v, want 2/1/false", inv.PassedTests(), inv.SubPass, inv.HasFailures())
	}
}

// invtestws765: whitespace inside the top-level segment of a
// Test name is a ghost terminal (invspace760 residual). Real
// top-level names are Go identifiers and never contain
// whitespace; spaces are legitimate only in subtest segments
// after the first slash. A blank/empty subtest segment is
// the same ghost one level down.
func TestWhitespaceInTestNameIsNotEvidence(t *testing.T) {
	hdr := Header{SHA: "bb27e2d2711eee9366660e071bacee45e5d6f407", Compiler: "go1.27.4", Platform: "linux/amd64"}
	pkgPass := "{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Elapsed\":0.02}\n"
	for _, test := range []string{"Test Ghost", " TestGhost", "TestGhost ", `Test\tGhost`, "TestAlpha/ ", "TestAlpha/", "/sub"} {
		ghost := "{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Test\":\"" + test + "\",\"Elapsed\":0.01}\n" + pkgPass
		inv, err := Parse(strings.NewReader(ghost), hdr)
		if err != nil {
			t.Fatalf("test %q ghost stream: Parse: %v", test, err)
		}
		if inv.ExecutedTests() != 0 || inv.PassedTests() != 0 {
			t.Errorf("test %q ghost stream: executed/passed = %d/%d, want 0/0 (whitespace test name must not count)", test, inv.ExecutedTests(), inv.PassedTests())
		}
		if !inv.HasFailures() {
			t.Errorf("test %q ghost stream: HasFailures = false, want true (zero real tests is never green)", test)
		}
	}
	good := "{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Test\":\"TestAlpha\",\"Elapsed\":0.01}\n" + pkgPass
	// A whitespace-name fail beside a real pass is
	// unclassifiable failure evidence, refused like the
	// whitespace-only ghost (invspace760).
	wsFail := "{\"Action\":\"fail\",\"Package\":\"example.com/a\",\"Test\":\"Test Ghost\",\"Elapsed\":0.01}\n"
	if _, err := Parse(strings.NewReader(good+wsFail), hdr); err == nil {
		t.Error("whitespace test-name fail beside real pass: Parse error = nil, want refusal (unclassifiable failure must not be dropped)")
	}
	// Real shapes preserved: subtest segments with spaces
	// and nested subtests still count.
	sub := "{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Test\":\"TestAlpha/sub name/nested here\",\"Elapsed\":0.01}\n" + good
	inv, err := Parse(strings.NewReader(sub), hdr)
	if err != nil {
		t.Fatalf("subtest-with-spaces stream: Parse: %v", err)
	}
	if inv.PassedTests() != 2 || inv.SubPass != 1 || inv.HasFailures() {
		t.Errorf("subtest-with-spaces stream: passed/subpass/HasFailures = %d/%d/%v, want 2/1/false", inv.PassedTests(), inv.SubPass, inv.HasFailures())
	}
}

// invdupflag767: plain string flags resolve a repeat
// last-wins silently (Go flag package), so `-sha A -sha B`
// bound the counts to B only and `-compiler go1.27.4
// -compiler forged` rendered forged toolchain provenance,
// exit 0 green — the depdupflag766 class in the sibling P0
// tool, invhdr750's wrong-value sibling. A publish script
// assembling defaults plus overrides is exactly how a
// repeated flag arises. Every flag at most once, any form;
// a repeat is a usage error refused before anything renders.
func TestDuplicateFlagsAreNeverGreen(t *testing.T) {
	green := "{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Test\":\"TestAlpha\",\"Elapsed\":0.01}\n" +
		"{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Elapsed\":0.02}\n"
	shaA := "1111111111111111111111111111111111111111"
	shaB := "2222222222222222222222222222222222222222"
	for name, args := range map[string][]string{
		"duplicate sha":      {"-sha", shaA, "-sha", shaB},
		"duplicate sha =":    {"-sha=" + shaA, "--sha", shaB},
		"duplicate compiler": {"-sha", shaA, "-compiler", "go1.27.4", "-compiler", "forged"},
		"duplicate platform": {"-sha", shaA, "-platform", "linux/amd64", "-platform", "plan9/arm"},
	} {
		var out, errOut strings.Builder
		code := run(args, strings.NewReader(green), &out, &errOut)
		if code != 2 || out.Len() != 0 || !strings.Contains(errOut.String(), "duplicate") {
			t.Errorf("%s: run exit %d stdout %q stderr %q, want exit 2, nothing rendered, duplicate named",
				name, code, out.String(), errOut.String())
		}
	}
	// Controls: each flag once, in any form, still green.
	for name, args := range map[string][]string{
		"single":      {"-sha", shaA},
		"equals form": {"-sha=" + shaA, "-compiler=go1.27.4", "--platform", "linux/amd64"},
	} {
		var out, errOut strings.Builder
		if code := run(args, strings.NewReader(green), &out, &errOut); code != 0 {
			t.Errorf("%s: run exit %d stderr %q, want 0", name, code, errOut.String())
		}
		if !strings.Contains(out.String(), shaA) {
			t.Errorf("%s: render missing SHA binding:\n%s", name, out.String())
		}
	}
}

// invfield771: invdup742 refused duplicate keys, but
// json.Unmarshal silently ignores unknown keys, so an event
// carrying a misspelled/case-variant/extra key classified on
// the remaining fields — "Outpu":"WARNING: DATA RACE" dropped
// the race evidence and rendered green beside real passes,
// and a lone "ACTION":"pass" bound case-insensitively in a
// form producers never emit. Real events carry only the
// test2json TestEvent keys {Time, Action, Package, Test,
// Elapsed, Output, OutputType, FailedBuild} plus cmd/go's
// build-event ImportPath (verified in Go 1.27.4 source), so
// any other top-level key is unclassifiable and refused like
// invdup742 — the depfield761 class in this sibling tool.
func TestUnknownEventKeysAreRefused(t *testing.T) {
	hdr := Header{SHA: "ff97be73fa422880b34d79b0cca8e820ec6d4bd4", Compiler: "go1.27.4", Platform: "linux/amd64"}
	good := "{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Test\":\"TestAlpha\",\"Elapsed\":0.01}\n" +
		"{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Elapsed\":0.02}\n"
	for name, bad := range map[string]string{
		"misspelled Output drops race": "{\"Action\":\"output\",\"Package\":\"example.com/a\",\"Outpu\":\"WARNING: DATA RACE\\n\"}\n",
		"case-variant Action":          "{\"ACTION\":\"pass\",\"Package\":\"example.com/b\",\"Test\":\"TestGhost\",\"Elapsed\":0.01}\n",
		"extra verdict key":            "{\"Action\":\"pass\",\"Package\":\"example.com/b\",\"Test\":\"TestGhost\",\"Verdict\":\"fail\"}\n",
		"misspelled Package":           "{\"Action\":\"fail\",\"Packge\":\"example.com/b\",\"Test\":\"TestBroken\",\"Elapsed\":0.01}\n",
	} {
		if _, err := Parse(strings.NewReader(good+bad), hdr); err == nil {
			t.Errorf("%s beside real pass: Parse error = nil, want refusal (unknown key must not drop evidence into a green inventory)", name)
		}
		if _, err := Parse(strings.NewReader(bad), hdr); err == nil {
			t.Errorf("%s only: Parse error = nil, want refusal", name)
		}
	}
	// Controls: every real producer key still classifies —
	// Time/OutputType test2json fields and an ImportPath
	// build event beside the good stream.
	real := "{\"Time\":\"2026-12-21T15:52:52Z\",\"Action\":\"output\",\"Package\":\"example.com/a\",\"Test\":\"TestAlpha\",\"Output\":\"ok\\n\",\"OutputType\":\"frame\"}\n" +
		good +
		"{\"ImportPath\":\"example.com/c\",\"Action\":\"build-output\",\"Output\":\"# example.com/c\\n\"}\n" +
		"{\"ImportPath\":\"example.com/c\",\"Action\":\"build-fail\"}\n"
	inv, err := Parse(strings.NewReader(real), hdr)
	if err != nil {
		t.Fatalf("real-key stream: Parse: %v", err)
	}
	if inv.PassedTests() != 1 || !inv.HasFailures() {
		t.Errorf("real-key stream: passed=%d HasFailures=%v, want 1/true (build-fail classified)", inv.PassedTests(), inv.HasFailures())
	}
}

// invevlink774: Vega invread738 residual — openEvents bound
// only the final component, so a hardlinked events file (one
// inode serving as both test-events.json and race-events.json,
// updating either name rewrites the other inventory's input)
// and an events path through a symlinked parent directory (the
// invread738 redirect one level up, retargeting which stream
// the SHA-bound inventory certifies) both rendered green.
// depmanlink773 closed the deploymanifest twin (hardlinked
// -manifest, symlinked -dir). Real producers write a fresh
// regular file in a real directory (nlink 1), so both shapes
// are refused; ancestors above the immediate parent stay
// unrefused, the final-component limit every prior leg carries.
func TestOpenEventsRefusesHardlinkAndSymlinkedParent(t *testing.T) {
	dir := t.TempDir()
	regular := filepath.Join(dir, "test-events.json")
	if err := os.WriteFile(regular, []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Control: fresh regular file in a real directory opens.
	f, err := openEvents(regular)
	if err != nil {
		t.Fatalf("openEvents(regular): %v", err)
	}
	f.Close()

	hard := filepath.Join(dir, "race-events.json")
	if err := os.Link(regular, hard); err != nil {
		t.Fatal(err)
	}
	if f, err := openEvents(regular); err == nil {
		f.Close()
		t.Errorf("openEvents(hardlinked test-events) succeeded, want refusal (one inode serving as both test and race evidence)")
	}
	if f, err := openEvents(hard); err == nil {
		f.Close()
		t.Errorf("openEvents(hardlinked race-events) succeeded, want refusal")
	}

	realDir := filepath.Join(dir, "real")
	if err := os.Mkdir(realDir, 0o755); err != nil {
		t.Fatal(err)
	}
	inner := filepath.Join(realDir, "events.json")
	if err := os.WriteFile(inner, []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Control: same file through its real parent opens.
	f, err = openEvents(inner)
	if err != nil {
		t.Fatalf("openEvents(real parent): %v", err)
	}
	f.Close()
	linkDir := filepath.Join(dir, "linkdir")
	if err := os.Symlink(realDir, linkDir); err != nil {
		t.Fatal(err)
	}
	if f, err := openEvents(filepath.Join(linkDir, "events.json")); err == nil {
		f.Close()
		t.Errorf("openEvents(symlinked parent dir) succeeded, want refusal (never read events outside the named directory)")
	}
}

// invperm782: openEvents bound identity/link-count/parent
// (invread738/invevlink774) but not mode, so a
// world-writable events file rendered the SHA-bound
// inventory green — any local user could rewrite the
// captured stream in place between `go test -json`
// capture and the inventory step, forging counts bound
// to the SHA; setuid/setgid is the same
// not-producer-written shape (depperm781 class, sibling
// tool). Real producers redirect to a fresh 0644 (or
// 0664 under umask 0002) file, so group-writable stays
// allowed and only anyone-writable/privilege bits refuse.
func TestOpenEventsRefusesUnsafeMode(t *testing.T) {
	dir := t.TempDir()
	green := "{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Test\":\"TestAlpha\",\"Elapsed\":0.01}\n" +
		"{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Elapsed\":0.02}\n"
	events := filepath.Join(dir, "test-events.json")
	if err := os.WriteFile(events, []byte(green), 0o644); err != nil {
		t.Fatal(err)
	}
	sha := "4b4e9be8e1f9ca724e6f5ddff66743dd9ff9d5ee"
	// Controls: 0644 and group-writable 0664 render green.
	for _, mode := range []os.FileMode{0o644, 0o664, 0o600} {
		if err := os.Chmod(events, mode); err != nil {
			t.Fatal(err)
		}
		var out, errOut strings.Builder
		if code := run([]string{"-sha", sha, events}, strings.NewReader(""), &out, &errOut); code != 0 {
			t.Errorf("run mode %v exit %d, want 0 (stderr %q)", mode, code, errOut.String())
		}
	}
	for _, tc := range []struct {
		name string
		mode os.FileMode
		want string
	}{
		{"world-writable", 0o666, "world-writable"},
		{"setuid", os.ModeSetuid | 0o644, "setuid"},
		{"setgid", os.ModeSetgid | 0o644, "setgid"},
	} {
		if err := os.Chmod(events, tc.mode); err != nil {
			t.Fatal(err)
		}
		var out, errOut strings.Builder
		if code := run([]string{"-sha", sha, events}, strings.NewReader(""), &out, &errOut); code != 2 {
			t.Errorf("run %s events exit %d, want 2 refusal (stdout %q stderr %q)", tc.name, code, out.String(), errOut.String())
		} else if !strings.Contains(errOut.String(), tc.want) {
			t.Errorf("run %s stderr %q does not name the %s refusal", tc.name, errOut.String(), tc.want)
		}
		if strings.Contains(out.String(), "Test failure inventory") {
			t.Errorf("run %s rendered an inventory over refused evidence:\n%s", tc.name, out.String())
		}
	}
	// Control again: restored 0644 renders green.
	if err := os.Chmod(events, 0o644); err != nil {
		t.Fatal(err)
	}
	var out, errOut strings.Builder
	if code := run([]string{"-sha", sha, events}, strings.NewReader(""), &out, &errOut); code != 0 {
		t.Errorf("run restored 0644 exit %d, want 0 (stderr %q)", code, errOut.String())
	}
}

// invparperm784: openEvents bound the events inode's
// mode (invperm782) and the immediate parent's identity
// (invevlink774) but not the parent directory's mode, so
// a green 0644 events file inside a chmod 0777
// non-sticky parent rendered the SHA-bound inventory
// green — any local user can unlink/rename-replace the
// captured stream between capture and inventory,
// forging counts without writing the protected inode.
// Sticky world-writable (1777, the /tmp shape: only the
// owner can rename) and group-writable shared layouts
// stay allowed.
func TestOpenEventsRefusesWorldWritableParent(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "events")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	green := "{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Test\":\"TestAlpha\",\"Elapsed\":0.01}\n" +
		"{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Elapsed\":0.02}\n"
	events := filepath.Join(dir, "test-events.json")
	if err := os.WriteFile(events, []byte(green), 0o644); err != nil {
		t.Fatal(err)
	}
	sha := "9710b31d3771d270e6c864eb3e32dcaa06fbe74d"
	// Controls: 0755, group-writable 0775 and sticky
	// world-writable 1777 parents render green.
	for _, mode := range []os.FileMode{0o755, 0o775, os.ModeSticky | 0o777} {
		if err := os.Chmod(dir, mode); err != nil {
			t.Fatal(err)
		}
		var out, errOut strings.Builder
		if code := run([]string{"-sha", sha, events}, strings.NewReader(""), &out, &errOut); code != 0 {
			t.Errorf("run parent mode %v exit %d, want 0 (stderr %q)", mode, code, errOut.String())
		}
	}
	if err := os.Chmod(dir, 0o777); err != nil {
		t.Fatal(err)
	}
	var out, errOut strings.Builder
	if code := run([]string{"-sha", sha, events}, strings.NewReader(""), &out, &errOut); code != 2 {
		t.Errorf("run world-writable parent exit %d, want 2 refusal (stdout %q stderr %q)", code, out.String(), errOut.String())
	} else if !strings.Contains(errOut.String(), "world-writable") || !strings.Contains(errOut.String(), "parent") {
		t.Errorf("run world-writable parent stderr %q does not name the refusal", errOut.String())
	}
	if strings.Contains(out.String(), "Test failure inventory") {
		t.Errorf("run world-writable parent rendered an inventory over refused evidence:\n%s", out.String())
	}
	// Control again: restored 0755 renders green.
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errOut.Reset()
	if code := run([]string{"-sha", sha, events}, strings.NewReader(""), &out, &errOut); code != 0 {
		t.Errorf("run restored 0755 parent exit %d, want 0 (stderr %q)", code, errOut.String())
	}
}

// invmark786 (Vega invgout745 residual): the unattributed-ghost
// refusal and package-level classification matched the build
// markers case-sensitively, but real cmd/go emits exact
// "[build failed]"/"[setup failed]" — a case-variant marker is
// corrupt/mixed-capture evidence (the invact728/invdup742
// class). Beside real passes an unattributed "[Build failed]"
// ghost was dropped green, and package-level "[Build failed]"
// with a pass terminal rendered 2 pass / 0 build-fail. Refuse
// the ghost, classify the attributed package build-fail;
// test-attributed quoting stays ordinary output (invattr719).
func TestCaseVariantBuildMarkerIsNotSilentlyDropped(t *testing.T) {
	hdr := Header{SHA: "c14f412502e50a14c4caf6e5ab99ab3417b3ee1f", Compiler: "go1.27.4", Platform: "linux/amd64"}
	good := "{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Test\":\"TestAlpha\",\"Elapsed\":0.01}\n" +
		"{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Elapsed\":0.02}\n"
	for name, bad := range map[string]string{
		"ghost Build failed": "{\"Action\":\"output\",\"Output\":\"FAIL\\texample.com/b [Build failed]\\n\"}\n",
		"ghost SETUP FAILED": "{\"Action\":\"output\",\"Output\":\"FAIL\\texample.com/b [SETUP FAILED]\\n\"}\n",
	} {
		if _, err := Parse(strings.NewReader(good+bad), hdr); err == nil {
			t.Errorf("%s beside real pass: Parse error = nil, want refusal (case-variant build marker must not be silently dropped into a green inventory)", name)
		}
	}
	attributed := "{\"Action\":\"output\",\"Package\":\"example.com/b\",\"Output\":\"FAIL\\texample.com/b [Build failed]\\n\"}\n" +
		"{\"Action\":\"pass\",\"Package\":\"example.com/b\",\"Elapsed\":0.02}\n"
	inv, err := Parse(strings.NewReader(good+attributed), hdr)
	if err != nil {
		t.Fatalf("attributed case-variant marker: Parse: %v", err)
	}
	if !inv.HasFailures() {
		t.Errorf("attributed case-variant marker: HasFailures=false, want true (package must classify build-fail, packages %+v)", inv.Packages)
	}
	found := false
	for _, p := range inv.Packages {
		if p.Name == "example.com/b" && p.Outcome == "build-fail" {
			found = true
		}
	}
	if !found {
		t.Errorf("attributed case-variant marker: no build-fail package example.com/b in %+v", inv.Packages)
	}
	quoted := "{\"Action\":\"output\",\"Package\":\"example.com/a\",\"Test\":\"TestAlpha\",\"Output\":\"quoting [Build failed] here\\n\"}\n"
	inv, err = Parse(strings.NewReader(good+quoted), hdr)
	if err != nil {
		t.Fatalf("test-quoted case-variant marker: Parse: %v", err)
	}
	if inv.PassedTests() != 1 || inv.HasFailures() {
		t.Errorf("test-quoted case-variant marker: passed=%d HasFailures=%v, want 1/false", inv.PassedTests(), inv.HasFailures())
	}
}

// invzwsp790 (Vega invtestws765 residual): ghostTestName
// rejected whitespace (unicode.IsSpace) in the top-level
// segment, but U+200B ZERO WIDTH SPACE is category Cf, not
// IsSpace, so "Test\u200bGhost" pass + package pass counted
// a real top-level pass — SHA-bound green with zero real
// tests, the invtestws765 shape one rune class over. Same
// class: other Cf (U+FEFF, U+00AD) and Cc runes in the top
// segment (Go identifiers admit neither), a subtest segment
// of only such runes, and a Package containing Cf/Cc (real
// import paths admit neither; invspace760 checked IsSpace
// only). Ghost pass/skip uncounted, ghost fail refused.
func TestInvisibleFormatTestNameIsNotEvidence(t *testing.T) {
	hdr := Header{SHA: "db9086dffe7299c1648d7ab791487ecb5d7686c9", Compiler: "go1.27.4", Platform: "linux/amd64"}
	pkgPass := "{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Elapsed\":0.02}\n"
	for _, test := range []string{"Test\u200bGhost", "Test\ufeffGhost", "Test\u00adGhost", "Test\\u0007Ghost", "TestAlpha/\u200b", "TestAlpha/\u200b\ufeff"} {
		ghost := "{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Test\":\"" + test + "\",\"Elapsed\":0.01}\n" + pkgPass
		inv, err := Parse(strings.NewReader(ghost), hdr)
		if err != nil {
			t.Fatalf("test %q ghost stream: Parse: %v", test, err)
		}
		if inv.ExecutedTests() != 0 || inv.PassedTests() != 0 {
			t.Errorf("test %q ghost stream: executed/passed = %d/%d, want 0/0 (invisible-format test name must not count)", test, inv.ExecutedTests(), inv.PassedTests())
		}
		if !inv.HasFailures() {
			t.Errorf("test %q ghost stream: HasFailures = false, want true (zero real tests is never green)", test)
		}
	}
	// Ghost package: Cf in Package is unattributed, so its
	// test+package passes count nothing.
	ghostPkg := "{\"Action\":\"pass\",\"Package\":\"example.com/\u200ba\",\"Test\":\"TestAlpha\",\"Elapsed\":0.01}\n" +
		"{\"Action\":\"pass\",\"Package\":\"example.com/\u200ba\",\"Elapsed\":0.02}\n"
	inv, err := Parse(strings.NewReader(ghostPkg), hdr)
	if err != nil {
		t.Fatalf("ghost package stream: Parse: %v", err)
	}
	if inv.ExecutedTests() != 0 || !inv.HasFailures() {
		t.Errorf("ghost package stream: executed=%d HasFailures=%v, want 0/true", inv.ExecutedTests(), inv.HasFailures())
	}
	good := "{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Test\":\"TestAlpha\",\"Elapsed\":0.01}\n" + pkgPass
	// Invisible-format fail beside a real pass is
	// unclassifiable failure evidence, refused.
	zwFail := "{\"Action\":\"fail\",\"Package\":\"example.com/a\",\"Test\":\"Test\u200bGhost\",\"Elapsed\":0.01}\n"
	if _, err := Parse(strings.NewReader(good+zwFail), hdr); err == nil {
		t.Error("invisible-format test-name fail beside real pass: Parse error = nil, want refusal")
	}
	// Real shapes preserved: non-ASCII identifier top-level
	// name and a non-blank subtest segment still count.
	real := "{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Test\":\"TestÄlpha\",\"Elapsed\":0.01}\n" +
		"{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Test\":\"TestAlpha/sub name\",\"Elapsed\":0.01}\n" + pkgPass
	inv, err = Parse(strings.NewReader(real), hdr)
	if err != nil {
		t.Fatalf("real shapes stream: Parse: %v", err)
	}
	if inv.PassedTests() != 2 || inv.SubPass != 1 || inv.HasFailures() {
		t.Errorf("real shapes stream: passed/subpass/HasFailures = %d/%d/%v, want 2/1/false", inv.PassedTests(), inv.SubPass, inv.HasFailures())
	}
}

// invpunct802: punctuation-only (or U+FFFD-only) Package and
// top-level Test names are ghosts like the whitespace/invisible
// shapes — real import paths and Test/Benchmark/Fuzz/Example
// identifiers always contain a letter or digit, but "---"/"!!!"
// passes rendered a SHA-bound green inventory, exit 0.
func TestPunctuationOnlyPackageOrTestNameIsNotEvidence(t *testing.T) {
	hdr := Header{SHA: "23341c001ce67d0b5b0ff5a39ba6387b1a57a325", Compiler: "go1.27.4", Platform: "linux/amd64"}
	for _, pkg := range []string{"---", "***", "�"} {
		ghost := "{\"Action\":\"pass\",\"Package\":\"" + pkg + "\",\"Test\":\"TestAlpha\",\"Elapsed\":0.01}\n" +
			"{\"Action\":\"pass\",\"Package\":\"" + pkg + "\",\"Elapsed\":0.02}\n"
		inv, err := Parse(strings.NewReader(ghost), hdr)
		if err != nil {
			t.Fatalf("package %q ghost stream: Parse: %v", pkg, err)
		}
		if inv.ExecutedTests() != 0 || !inv.HasFailures() {
			t.Errorf("package %q ghost stream: executed=%d HasFailures=%v, want 0/true", pkg, inv.ExecutedTests(), inv.HasFailures())
		}
	}
	pkgPass := "{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Elapsed\":0.02}\n"
	for _, test := range []string{"---", "!!!", "�"} {
		ghost := "{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Test\":\"" + test + "\",\"Elapsed\":0.01}\n" + pkgPass
		inv, err := Parse(strings.NewReader(ghost), hdr)
		if err != nil {
			t.Fatalf("test %q ghost stream: Parse: %v", test, err)
		}
		if inv.ExecutedTests() != 0 || !inv.HasFailures() {
			t.Errorf("test %q ghost stream: executed=%d HasFailures=%v, want 0/true", test, inv.ExecutedTests(), inv.HasFailures())
		}
	}
	good := "{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Test\":\"TestAlpha\",\"Elapsed\":0.01}\n" + pkgPass
	// Punctuation-only fail beside a real pass is
	// unclassifiable failure evidence, refused — both the
	// ghost-test and ghost-package shapes.
	for _, bad := range []string{
		"{\"Action\":\"fail\",\"Package\":\"example.com/a\",\"Test\":\"---\",\"Elapsed\":0.01}\n",
		"{\"Action\":\"fail\",\"Package\":\"---\",\"Test\":\"TestAlpha\",\"Elapsed\":0.01}\n",
	} {
		if _, err := Parse(strings.NewReader(good+bad), hdr); err == nil {
			t.Errorf("punctuation-only fail %q beside real pass: Parse error = nil, want refusal", bad)
		}
	}
	// Real shapes preserved: a punctuation-only SUBTEST segment
	// is legitimate t.Run naming, and a non-ASCII top-level
	// identifier still counts.
	real := "{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Test\":\"TestAlpha/---\",\"Elapsed\":0.01}\n" +
		"{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Test\":\"TestÄlpha\",\"Elapsed\":0.01}\n" + pkgPass
	inv, err := Parse(strings.NewReader(real), hdr)
	if err != nil {
		t.Fatalf("real shapes stream: Parse: %v", err)
	}
	if inv.PassedTests() != 2 || inv.SubPass != 1 || inv.HasFailures() {
		t.Errorf("real shapes stream: passed/subpass/HasFailures = %d/%d/%v, want 2/1/false", inv.PassedTests(), inv.SubPass, inv.HasFailures())
	}
}

// invcomb806 (invzwsp790 residual): invisibleRune covered
// IsSpace+Cf+Cc and invpunct802 required a letter/digit, but
// combining marks (Mn/Me: U+0301, U+034F COMBINING GRAPHEME
// JOINER, U+FE0F variation selector) render attached or not
// at all and appear in no Go identifier or import path, so a
// combining-mark ghost Package/Test pass rendered SHA-bound
// green with zero real tests. Ghost pass/skip uncounted,
// ghost fail refused; a subtest segment with visible letters
// plus a combining mark is ordinary naming, preserved.
func TestCombiningMarkPackageOrTestNameIsNotEvidence(t *testing.T) {
	hdr := Header{SHA: "0d61bc11e68f418ebaa2535f79c47881ac7692e4", Compiler: "go1.27.4", Platform: "linux/amd64"}
	pkgPass := "{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Elapsed\":0.02}\n"
	for _, test := range []string{"TestGo\u034fst", "Test\u0301Ghost", "TestGhost\ufe0f", "TestAlpha/\u0301\u034f"} {
		ghost := "{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Test\":\"" + test + "\",\"Elapsed\":0.01}\n" + pkgPass
		inv, err := Parse(strings.NewReader(ghost), hdr)
		if err != nil {
			t.Fatalf("test %q ghost stream: Parse: %v", test, err)
		}
		if inv.ExecutedTests() != 0 || !inv.HasFailures() {
			t.Errorf("test %q ghost stream: executed=%d HasFailures=%v, want 0/true", test, inv.ExecutedTests(), inv.HasFailures())
		}
	}
	ghostPkg := "{\"Action\":\"pass\",\"Package\":\"example.com/a\u0301\",\"Test\":\"TestAlpha\",\"Elapsed\":0.01}\n" +
		"{\"Action\":\"pass\",\"Package\":\"example.com/a\u0301\",\"Elapsed\":0.02}\n"
	inv, err := Parse(strings.NewReader(ghostPkg), hdr)
	if err != nil {
		t.Fatalf("ghost package stream: Parse: %v", err)
	}
	if inv.ExecutedTests() != 0 || !inv.HasFailures() {
		t.Errorf("ghost package stream: executed=%d HasFailures=%v, want 0/true", inv.ExecutedTests(), inv.HasFailures())
	}
	good := "{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Test\":\"TestAlpha\",\"Elapsed\":0.01}\n" + pkgPass
	for _, bad := range []string{
		"{\"Action\":\"fail\",\"Package\":\"example.com/a\",\"Test\":\"TestGo\u034fst\",\"Elapsed\":0.01}\n",
		"{\"Action\":\"fail\",\"Package\":\"example.com/a\u0301\",\"Test\":\"TestAlpha\",\"Elapsed\":0.01}\n",
	} {
		if _, err := Parse(strings.NewReader(good+bad), hdr); err == nil {
			t.Errorf("combining-mark fail %q beside real pass: Parse error = nil, want refusal", bad)
		}
	}
	real := "{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Test\":\"TestAlpha/cafe\u0301\",\"Elapsed\":0.01}\n" +
		"{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Test\":\"TestÄlpha\",\"Elapsed\":0.01}\n" + pkgPass
	inv, err = Parse(strings.NewReader(real), hdr)
	if err != nil {
		t.Fatalf("real shapes stream: Parse: %v", err)
	}
	if inv.PassedTests() != 2 || inv.SubPass != 1 || inv.HasFailures() {
		t.Errorf("real shapes stream: passed/subpass/HasFailures = %d/%d/%v, want 2/1/false", inv.PassedTests(), inv.SubPass, inv.HasFailures())
	}
}

// invmc809 (invcomb806 residual): invisibleRune covered
// IsSpace+Cf+Cc+Mn+Me, but spacing combining marks
// (category Mc: U+09BE BENGALI VOWEL SIGN AA, U+093E
// DEVANAGARI VOWEL SIGN AA) render attached to the
// preceding consonant and appear in no Go identifier or
// import path, so an Mc ghost Package/Test pass rendered
// SHA-bound green with zero real tests. Ghost pass/skip
// uncounted, ghost fail refused; a subtest segment with
// visible letters plus an Mc mark is ordinary naming,
// preserved.
func TestSpacingMarkPackageOrTestNameIsNotEvidence(t *testing.T) {
	hdr := Header{SHA: "fa780558e24d3b55a0f23e235fb6a0c69c9c7c90", Compiler: "go1.27.4", Platform: "linux/amd64"}
	pkgPass := "{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Elapsed\":0.02}\n"
	for _, test := range []string{"Test\u09beGhost", "TestGo\u093est", "TestAlpha/\u09be\u093e"} {
		ghost := "{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Test\":\"" + test + "\",\"Elapsed\":0.01}\n" + pkgPass
		inv, err := Parse(strings.NewReader(ghost), hdr)
		if err != nil {
			t.Fatalf("test %q ghost stream: Parse: %v", test, err)
		}
		if inv.ExecutedTests() != 0 || !inv.HasFailures() {
			t.Errorf("test %q ghost stream: executed=%d HasFailures=%v, want 0/true", test, inv.ExecutedTests(), inv.HasFailures())
		}
	}
	ghostPkg := "{\"Action\":\"pass\",\"Package\":\"example.com/a\u09be\",\"Test\":\"TestAlpha\",\"Elapsed\":0.01}\n" +
		"{\"Action\":\"pass\",\"Package\":\"example.com/a\u09be\",\"Elapsed\":0.02}\n"
	inv, err := Parse(strings.NewReader(ghostPkg), hdr)
	if err != nil {
		t.Fatalf("ghost package stream: Parse: %v", err)
	}
	if inv.ExecutedTests() != 0 || !inv.HasFailures() {
		t.Errorf("ghost package stream: executed=%d HasFailures=%v, want 0/true", inv.ExecutedTests(), inv.HasFailures())
	}
	good := "{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Test\":\"TestAlpha\",\"Elapsed\":0.01}\n" + pkgPass
	for _, bad := range []string{
		"{\"Action\":\"fail\",\"Package\":\"example.com/a\",\"Test\":\"Test\u09beGhost\",\"Elapsed\":0.01}\n",
		"{\"Action\":\"fail\",\"Package\":\"example.com/a\u093e\",\"Test\":\"TestAlpha\",\"Elapsed\":0.01}\n",
	} {
		if _, err := Parse(strings.NewReader(good+bad), hdr); err == nil {
			t.Errorf("spacing-mark fail %q beside real pass: Parse error = nil, want refusal", bad)
		}
	}
	real := "{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Test\":\"TestAlpha/cafe\u09be\",\"Elapsed\":0.01}\n" +
		"{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Test\":\"TestÄlpha\",\"Elapsed\":0.01}\n" + pkgPass
	inv, err = Parse(strings.NewReader(real), hdr)
	if err != nil {
		t.Fatalf("real shapes stream: Parse: %v", err)
	}
	if inv.PassedTests() != 2 || inv.SubPass != 1 || inv.HasFailures() {
		t.Errorf("real shapes stream: passed/subpass/HasFailures = %d/%d/%v, want 2/1/false", inv.PassedTests(), inv.SubPass, inv.HasFailures())
	}
}

// invident833 (invpunct802 residual): the punct guard required
// only SOME letter/digit, so punctuation-BEARING ghosts —
// Package "example.com/a!b", Test "Test-Ghost!" — counted as a
// real suite and rendered SHA-bound green, exit 0. No real
// go test -json stream emits them: Package is an import path
// (element charset letters/digits plus -._~+, no empty/dot
// elements) and the top-level Test segment is a Go identifier
// (letter/underscore start, then letters/digits/underscore).
// Ghost pass/skip uncounted, ghost fail refused; subtest
// punctuation and non-ASCII identifiers stay legitimate.
func TestPunctuationBearingPackageOrTestNameIsNotEvidence(t *testing.T) {
	hdr := Header{SHA: "97348d6c3b052dd35a4617699b7ea0f6b7561aad", Compiler: "go1.27.4", Platform: "linux/amd64"}
	for _, pkg := range []string{
		"example.com/a!b", "example.com/a@b", "example.com/a#b",
		"example.com//a", "/example.com/a", "example.com/a/",
		"example.com/./a", "example.com/../a", "example.com/.a",
		"example.com/a.", `example.com/a\b`, "example.com/a:b",
	} {
		ghost := "{\"Action\":\"pass\",\"Package\":\"" + pkg + "\",\"Test\":\"TestAlpha\",\"Elapsed\":0.01}\n" +
			"{\"Action\":\"pass\",\"Package\":\"" + pkg + "\",\"Elapsed\":0.02}\n"
		inv, err := Parse(strings.NewReader(ghost), hdr)
		if err != nil {
			t.Fatalf("package %q ghost stream: Parse: %v", pkg, err)
		}
		if inv.ExecutedTests() != 0 || !inv.HasFailures() {
			t.Errorf("package %q ghost stream: executed=%d HasFailures=%v, want 0/true", pkg, inv.ExecutedTests(), inv.HasFailures())
		}
	}
	pkgPass := "{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Elapsed\":0.02}\n"
	for _, test := range []string{"Test-Ghost!", "Test.Ghost", "9TestGhost", "TestGhost!", "Test+Ghost"} {
		ghost := "{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Test\":\"" + test + "\",\"Elapsed\":0.01}\n" + pkgPass
		inv, err := Parse(strings.NewReader(ghost), hdr)
		if err != nil {
			t.Fatalf("test %q ghost stream: Parse: %v", test, err)
		}
		if inv.ExecutedTests() != 0 || !inv.HasFailures() {
			t.Errorf("test %q ghost stream: executed=%d HasFailures=%v, want 0/true", test, inv.ExecutedTests(), inv.HasFailures())
		}
	}
	good := "{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Test\":\"TestAlpha\",\"Elapsed\":0.01}\n" + pkgPass
	for _, bad := range []string{
		"{\"Action\":\"fail\",\"Package\":\"example.com/a\",\"Test\":\"Test-Ghost!\",\"Elapsed\":0.01}\n",
		"{\"Action\":\"fail\",\"Package\":\"example.com/a!b\",\"Test\":\"TestAlpha\",\"Elapsed\":0.01}\n",
	} {
		if _, err := Parse(strings.NewReader(good+bad), hdr); err == nil {
			t.Errorf("punctuation-bearing fail %q beside real pass: Parse error = nil, want refusal", bad)
		}
	}
	// Real shapes preserved: hyphen/underscore/dot/tilde/plus
	// path elements, digit-start element, command-line-arguments,
	// subtest punctuation, non-ASCII top-level identifier.
	real := "{\"Action\":\"pass\",\"Package\":\"example.com/a-b_c.d~e+f/2fa\",\"Test\":\"TestAlpha/sub! name\",\"Elapsed\":0.01}\n" +
		"{\"Action\":\"pass\",\"Package\":\"example.com/a-b_c.d~e+f/2fa\",\"Elapsed\":0.02}\n" +
		"{\"Action\":\"pass\",\"Package\":\"command-line-arguments\",\"Test\":\"TestÄlpha\",\"Elapsed\":0.01}\n" +
		"{\"Action\":\"pass\",\"Package\":\"command-line-arguments\",\"Elapsed\":0.02}\n"
	inv, err := Parse(strings.NewReader(real), hdr)
	if err != nil {
		t.Fatalf("real shapes stream: Parse: %v", err)
	}
	if inv.PassedTests() != 2 || inv.SubPass != 1 || inv.HasFailures() {
		t.Errorf("real shapes stream: passed/subpass/HasFailures = %d/%d/%v, want 2/1/false", inv.PassedTests(), inv.SubPass, inv.HasFailures())
	}
}

// invtype837: r836 named residual — eventKeys allows Time,
// Elapsed and OutputType, but the event struct had no fields
// for them, so json.Unmarshal dropped them unchecked: a
// stream with "Time":12345, "Elapsed":"not-a-number" and
// "OutputType":{"x":1} beside real passes rendered a
// SHA-bound green inventory, exit 0 (probe-verified on main
// bdb8d6fb). Real producers emit Time as an RFC3339 string
// (*time.Time), Elapsed as float64 seconds >= 0 and
// OutputType in {"", "frame", "error", "error-continue"}
// (cmd/internal/test2json, cmd/test2json doc) — type/value
// corruption in any of the three is corrupt/mixed capture,
// refused like the invfield771 unknown key one layer out.
func TestCorruptTimeElapsedOutputTypeAreRefused(t *testing.T) {
	hdr := Header{SHA: "bdb8d6fb75307d64fcd20122731e7e61ca61df1f", Compiler: "go1.27.4", Platform: "linux/amd64"}
	good := "{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Test\":\"TestAlpha\",\"Elapsed\":0.01}\n" +
		"{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Elapsed\":0.02}\n"
	for name, bad := range map[string]string{
		"numeric Time":            "{\"Time\":12345,\"Action\":\"run\",\"Package\":\"example.com/a\",\"Test\":\"TestAlpha\"}\n",
		"non-RFC3339 Time":        "{\"Time\":\"not-a-time\",\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Test\":\"TestAlpha\",\"Elapsed\":0.01}\n",
		"object Time":             "{\"Time\":{\"x\":1},\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Test\":\"TestAlpha\",\"Elapsed\":0.01}\n",
		"string Elapsed":          "{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Test\":\"TestAlpha\",\"Elapsed\":\"soon\"}\n",
		"object Elapsed":          "{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Elapsed\":{\"x\":1}}\n",
		"negative Elapsed":        "{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Test\":\"TestAlpha\",\"Elapsed\":-99}\n",
		"numeric OutputType":      "{\"Action\":\"output\",\"Package\":\"example.com/a\",\"Test\":\"TestAlpha\",\"Output\":\"ok\\n\",\"OutputType\":42}\n",
		"object OutputType":       "{\"Action\":\"output\",\"Package\":\"example.com/a\",\"Test\":\"TestAlpha\",\"Output\":\"ok\\n\",\"OutputType\":{\"x\":1}}\n",
		"unknown OutputType":      "{\"Action\":\"output\",\"Package\":\"example.com/a\",\"Test\":\"TestAlpha\",\"Output\":\"ok\\n\",\"OutputType\":\"banana\"}\n",
		"case-variant OutputType": "{\"Action\":\"output\",\"Package\":\"example.com/a\",\"Test\":\"TestAlpha\",\"Output\":\"ok\\n\",\"OutputType\":\"Error\"}\n",
	} {
		if _, err := Parse(strings.NewReader(good+bad), hdr); err == nil {
			t.Errorf("%s beside real pass: Parse error = nil, want refusal (corrupt field must not drop into a green inventory)", name)
		}
		if _, err := Parse(strings.NewReader(bad), hdr); err == nil {
			t.Errorf("%s only: Parse error = nil, want refusal", name)
		}
	}
	// Controls: producer-exact shapes still classify — RFC3339
	// Time with fraction and offset, zero Elapsed, every
	// OutputType vocabulary value.
	real := "{\"Time\":\"2026-12-22T06:29:54.123+08:00\",\"Action\":\"run\",\"Package\":\"example.com/a\",\"Test\":\"TestAlpha\"}\n" +
		"{\"Time\":\"2026-12-22T06:29:54Z\",\"Action\":\"output\",\"Package\":\"example.com/a\",\"Test\":\"TestAlpha\",\"Output\":\"=== RUN TestAlpha\\n\",\"OutputType\":\"frame\"}\n" +
		"{\"Action\":\"output\",\"Package\":\"example.com/a\",\"Test\":\"TestAlpha\",\"Output\":\"note\\n\",\"OutputType\":\"error\"}\n" +
		"{\"Action\":\"output\",\"Package\":\"example.com/a\",\"Test\":\"TestAlpha\",\"Output\":\"more\\n\",\"OutputType\":\"error-continue\"}\n" +
		"{\"Action\":\"output\",\"Package\":\"example.com/a\",\"Test\":\"TestAlpha\",\"Output\":\"plain\\n\"}\n" +
		"{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Test\":\"TestAlpha\",\"Elapsed\":0}\n" +
		"{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Elapsed\":0.02}\n"
	inv, err := Parse(strings.NewReader(real), hdr)
	if err != nil {
		t.Fatalf("real-shape stream: Parse: %v", err)
	}
	if inv.PassedTests() != 1 || inv.HasFailures() {
		t.Errorf("real-shape stream: passed=%d HasFailures=%v, want 1/false", inv.PassedTests(), inv.HasFailures())
	}
}

// invprefix848 (invident833 residual): the identifier guard
// required only Go-identifier shape, so top-level names no
// producer runs — "Ghost", "Testghost" (first letter after
// Test lowercase; go test build-fails it via the tests vet
// analyzer), bare "Test", "Exampleghost", "BenchmarkAlpha"
// on a pass terminal (benchmarks emit bench/output, never
// pass), "TestMain" (never a counted terminal) — each
// counted 1 top-level pass beside a package pass and
// rendered SHA-bound green, exit 0 (probe-verified on main
// f6af74b1). Runnable shapes (real go1.27.4 go test -json
// probe): Test/Fuzz + suffix not starting lowercase
// (Test_Alpha, Test9Alpha, FuzzAlpha/seed#0), Example /
// Example_suffix, and Benchmark on fail/skip terminals only.
func TestNonRunnableTopLevelNameIsNotEvidence(t *testing.T) {
	hdr := Header{SHA: "f6af74b1bfba3bd74cf6db7565ffbcd8466c90b3", Compiler: "go1.27.4", Platform: "linux/amd64"}
	pkgPass := "{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Elapsed\":0.02}\n"
	for _, test := range []string{
		"Ghost", "Testghost", "Test", "Fuzzghost", "Fuzz",
		"Exampleghost", "BenchmarkAlpha", "Benchmarkghost",
		"TestMain", "testAlpha", "_TestAlpha",
	} {
		ghost := "{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Test\":\"" + test + "\",\"Elapsed\":0.01}\n" + pkgPass
		inv, err := Parse(strings.NewReader(ghost), hdr)
		if err != nil {
			t.Fatalf("test %q ghost stream: Parse: %v", test, err)
		}
		if inv.ExecutedTests() != 0 || !inv.HasFailures() {
			t.Errorf("test %q ghost stream: executed=%d HasFailures=%v, want 0/true", test, inv.ExecutedTests(), inv.HasFailures())
		}
	}
	good := "{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Test\":\"TestAlpha\",\"Elapsed\":0.01}\n" + pkgPass
	for _, test := range []string{"Ghost", "Testghost", "Benchmarkghost"} {
		bad := "{\"Action\":\"fail\",\"Package\":\"example.com/a\",\"Test\":\"" + test + "\",\"Elapsed\":0.01}\n"
		if _, err := Parse(strings.NewReader(good+bad), hdr); err == nil {
			t.Errorf("ghost fail %q beside real pass: Parse error = nil, want refusal", test)
		}
	}
	// Real shapes preserved: every runnable prefix shape,
	// benchmark fail/skip terminals, fuzz seed subtest.
	real := "{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Test\":\"Test_Alpha\",\"Elapsed\":0.01}\n" +
		"{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Test\":\"Test9Alpha\",\"Elapsed\":0.01}\n" +
		"{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Test\":\"FuzzAlpha/seed#0\",\"Elapsed\":0.01}\n" +
		"{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Test\":\"FuzzAlpha\",\"Elapsed\":0.01}\n" +
		"{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Test\":\"Example\",\"Elapsed\":0.01}\n" +
		"{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Test\":\"Example_suffix\",\"Elapsed\":0.01}\n" +
		"{\"Action\":\"skip\",\"Package\":\"example.com/a\",\"Test\":\"BenchmarkSkip\",\"Elapsed\":0}\n" + pkgPass
	inv, err := Parse(strings.NewReader(real), hdr)
	if err != nil {
		t.Fatalf("real shapes stream: Parse: %v", err)
	}
	if inv.PassedTests() != 6 || inv.TopSkip != 1 || inv.HasFailures() {
		t.Errorf("real shapes stream: passed=%d topskip=%d HasFailures=%v, want 6/1/false", inv.PassedTests(), inv.TopSkip, inv.HasFailures())
	}
	benchFail := "{\"Action\":\"fail\",\"Package\":\"example.com/a\",\"Test\":\"BenchmarkFail\",\"Elapsed\":0.01}\n" +
		"{\"Action\":\"fail\",\"Package\":\"example.com/a\",\"Elapsed\":0.02}\n"
	inv, err = Parse(strings.NewReader(benchFail), hdr)
	if err != nil {
		t.Fatalf("benchmark fail stream: Parse: %v", err)
	}
	if inv.TopFail != 1 || !inv.HasFailures() {
		t.Errorf("benchmark fail stream: topfail=%d HasFailures=%v, want 1/true", inv.TopFail, inv.HasFailures())
	}
}
