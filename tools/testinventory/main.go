// Command testinventory turns a `go test -json` event stream into a
// deterministic, SHA-bound failure inventory (ChatGPT audit P0-01,
// upgrade/audit/CI.md): per-package outcome with build failures and
// no-test packages flagged separately, top-level tests counted apart
// from subtests, every failure named with its first output line as a
// signature, and shuffle seeds attached. Counts without a SHA are
// refused — an inventory that cannot be tied to an immutable tree is
// not evidence.
//
// Usage:
//
//	go test -json -shuffle=on -count=1 ./... > events.json
//	testinventory -sha <full-sha> events.json
//
// Exit status is 1 when the inventory contains any test failure,
// build failure, zero executed tests (empty/incomplete stream,
// invempty711) or zero passed tests (all-skip stream,
// invskip713; unattributed events never count, invpkg722; a
// package fail terminal is never swallowed, invterm725),
// 0 otherwise, 2 on usage/input errors — including a
// SHA that is not a full 40-hex commit (invsha717) and an
// event whose Action is outside the fixed
// `go test -json` vocabulary (invact728) and an
// unattributed failure-class event (invghost730:
// fail/build-fail/data-race output with no Package —
// unclassifiable evidence is refused, never silently
// dropped into a green inventory; invgout745 extends
// this to unattributed build-output and unattributed
// [build failed]/[setup failed] output (case-insensitively,
// invmark786: real cmd/go emits exact lowercase, so a
// case-variant marker is corrupt/mixed capture, never green);
// invpanic758 to
// unattributed panic:/fatal error: crash output, widened
// invcrash792 to the crash variants Vega's invpanic758
// residual named — case-variant, space-before-colon,
// [signal ...], goroutine N [...] and panic on a later line
// of a multi-line output all dropped green beside real
// passes) and a non-JSON
// event line (invnoise733: producers capture stdout
// only, so plain-text/array lines are corrupt/mixed
// capture, refused the same way). Render escapes
// repo-controlled text (invsig736: signature/package/test
// names collapsed and markdown-escaped, never raw, so a
// failing test cannot forge headings/HTML in the SHA-bound
// inventory — the cifence734 fence-breakout class). The
// Real build events are ImportPath-attributed, not
// Package-attributed (invbuild740: cmd/go jsonBuildEvent), so
// a build failure classifies build-fail instead of refusing
// the whole stream as an unattributed ghost. The
// A line with duplicate (or case-variant duplicate) JSON
// keys is refused (invdup742): encoding/json is last-wins
// and case-insensitive, so "Action":"fail" overwritten by
// "Action":"pass" classified green before any other guard;
// real producers emit each key once in exact case. The
// events file itself is opened fail-closed (invread738:
// non-regular path — symlink/FIFO/device — refused, never
// followed or blocked on; the depread737 class). The
// inventory is always printed before exiting so CI can
// publish it either way. An explicitly empty -compiler or
// -platform is refused (invhdr750): the flags default to the
// runtime toolchain, but `-compiler ""` (unset script
// variable) overwrote the default and rendered blank
// provenance in the SHA-bound inventory, exit 0 — counts no
// longer bound to the toolchain that produced them, the
// depempty749 class in this tool; invinvis800 widens that
// guard to invisible-format/control/punctuation-only values
// (no ASCII alphanumeric), the ciinvis798/makeinvis799
// class. A render write failure is an
// output error, exit 2 (invout748): callers redirect stdout
// to the retained evidence file, so discarding the write
// error exited 0 green over a truncated/empty SHA-bound
// inventory — the cipub743/makeinvpub746 publish-failure
// class inside the tool itself. Shuffle seeds are recorded
// only from the genuine package-level seed line
// (invseed753): test-attributed or embedded "-test.shuffle"
// text is arbitrary printing and must not forge
// reproducibility provenance in the SHA-bound inventory.
// A whitespace-only Package is unattributed (invblank755):
// import paths never contain whitespace, so a blank name is
// the invpkg722 ghost with padding, never a real package.
// Whitespace anywhere in Package is unattributed for the
// same reason (invspace760: "a b" counted a ghost package
// green), and a whitespace-only Test name on a terminal
// event is an uncounted ghost — real test names are
// identifiers, subtests "TestX/sub name", never blank —
// with a blank-name fail refused as unclassifiable.
// Whitespace anywhere in the top-level Test segment is
// the same ghost (invtestws765: "Test Ghost" counted a
// real top-level pass green; spaces are legitimate only
// in non-blank subtest segments after the first slash).
// A repeated flag is refused (invdupflag767): plain string
// flags resolve last-wins silently, so `-sha A -sha B`
// bound the counts to B only and `-compiler go1.27.4
// -compiler forged` rendered forged provenance, exit 0 —
// the depdupflag766 class in this tool. An unknown or
// case-variant event key is refused (invfield771):
// encoding/json ignores unknown fields, so a misspelled
// "Outpu" dropped DATA RACE evidence and a lone
// "ACTION":"pass" bound case-insensitively, both rendering
// green beside real passes — real events carry only the
// test2json TestEvent keys plus cmd/go's ImportPath, the
// depfield761 class in this tool. The events file's
// identity is bound like the manifest's (invevlink774,
// Vega invread738 residual): a hardlinked events file
// (one inode as both test and race evidence) and an
// events path through a symlinked parent directory are
// refused — depmanlink773 closed the deploymanifest twin.
// A world-writable or setuid/setgid events file is refused
// too (invperm782, depperm781 mirror): anyone could rewrite
// the captured stream in place before the inventory step,
// forging SHA-bound green counts. A world-writable
// non-sticky parent directory is refused as well
// (invparperm784): anyone could unlink/rename-replace the
// stream by name, bypassing the inode's own mode; sticky
// world-writable (1777) parents stay allowed. A
// punctuation-only (or U+FFFD-only) Package or top-level Test
// name is a ghost too (invpunct802): the whitespace/invisible
// guards left "---"/"!!!" passes counting as a real suite,
// green — real import paths and top-level test identifiers
// always contain a letter or digit; punctuation-only subtest
// segments stay legitimate t.Run naming. Punctuation-BEARING
// ghosts are the same shape (invident833, invpunct802
// residual): the letter/digit requirement left Package
// "example.com/a!b" and Test "Test-Ghost!" counting green,
// but no real stream emits them — Package is an import path
// (element charset/shape) and the top-level Test segment is
// a Go identifier. Type/value corruption in the allowed
// Time/Elapsed/OutputType keys is refused too (invtype837):
// the event struct had no fields for them, so Unmarshal
// dropped "Time":12345, "Elapsed":"soon" and
// "OutputType":{"x":1} unchecked into a green inventory —
// typed fields plus Elapsed >= 0 and the producer
// OutputType vocabulary close it. A top-level Test name
// must also be a runnable shape (invprefix848, invident833
// residual): identifier shape alone let "Ghost",
// "Testghost" (lowercase after Test — go test build-fails
// it), bare "Test", "Exampleghost", a "BenchmarkAlpha"
// pass (benchmarks never emit pass terminals) and
// "TestMain" count as real passes green; only
// Test/Fuzz/Example shapes, plus Benchmark on fail/skip,
// are terminals a producer emits.
package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"
)

// Header binds an inventory to the exact tree and toolchain that
// produced the event stream.
type Header struct {
	SHA      string
	Compiler string
	Platform string
}

// PackageResult is one package's classified outcome:
// pass, fail, build-fail or no-tests.
type PackageResult struct {
	Name    string
	Outcome string
}

// Failure names one failed test and carries its signature: the first
// non-empty output line the test produced.
type Failure struct {
	Package   string
	Test      string
	Signature string
}

// Inventory is the classified result of one event stream.
type Inventory struct {
	Header       Header
	Packages     []PackageResult
	Failures     []Failure
	ShuffleSeeds []string
	TopPass      int
	TopFail      int
	TopSkip      int
	SubPass      int
	SubFail      int
	SubSkip      int
	// DataRaces counts `WARNING: DATA RACE` reports in the stream
	// (invtruth705): race truth must be classified, not buried in
	// generic failure output, for the race-job inventory.
	DataRaces int
}

// ExecutedTests counts test terminal events (top-level and
// subtests, pass/fail/skip).
func (inv Inventory) ExecutedTests() int {
	return inv.TopPass + inv.TopFail + inv.TopSkip +
		inv.SubPass + inv.SubFail + inv.SubSkip
}

// PassedTests counts pass terminal events (top-level and
// subtests).
func (inv Inventory) PassedTests() int {
	return inv.TopPass + inv.SubPass
}

// HasFailures reports whether any test or build failed. An
// inventory with zero executed tests — empty, noise-only or
// all-no-tests stream — also fails (invempty711): it is no
// evidence of health, and counting it green would publish a
// SHA-bound pass for a run that may never have happened
// (RELEASE.md P0.1, never count skipped checks as passed).
// Zero passed tests fails for the same reason (invskip713):
// skips counted as executed, so an all-skip stream with
// terminal-pass packages read green while verifying nothing.
func (inv Inventory) HasFailures() bool {
	if inv.PassedTests() == 0 {
		return true
	}
	if len(inv.Failures) > 0 || inv.DataRaces > 0 {
		return true
	}
	for _, p := range inv.Packages {
		// "unknown" (stream ended before a terminal event) is an
		// incomplete inventory, never green (invtruth705).
		if p.Outcome == "build-fail" || p.Outcome == "fail" || p.Outcome == "unknown" {
			return true
		}
	}
	return false
}

type event struct {
	// Time, Elapsed and OutputType are typed exactly as
	// cmd/internal/test2json emits them (invtype837):
	// *time.Time (RFC3339 string), *float64 seconds and
	// string. Without fields here Unmarshal silently
	// dropped all three whatever their type or value, so
	// "Time":12345 / "Elapsed":"soon" /
	// "OutputType":{"x":1} rendered green beside real
	// passes — the invfield771 unknown-key shape one
	// layer down (known key, unchecked value). Pointers
	// keep absent distinct from zero, as the producer's
	// omitempty does.
	Time       *time.Time
	Action     string
	Package    string
	Test       string
	Elapsed    *float64
	Output     string
	OutputType string
	// ImportPath attributes build-output/build-fail events
	// (invbuild740): cmd/go's jsonBuildEvent has no Package
	// field, so real build failures arrive Package-empty with
	// ImportPath set to Package.Desc() — possibly decorated
	// "pkg [pkg.test]". FailedBuild on a package fail terminal
	// names the same build unit.
	ImportPath  string
	FailedBuild string
}

// buildUnitName undecorates a build-event ImportPath /
// FailedBuild value (invbuild740): "example.com/c
// [example.com/c.test]" is package example.com/c's test
// variant, and the inventory names packages, not variants.
func buildUnitName(s string) string {
	if i := strings.Index(s, " ["); i >= 0 {
		return s[:i]
	}
	return s
}

// validFullSHA reports whether s is exactly a full 40-hex
// commit, the same rule deploymanifest (698) enforces for
// deploy bytes (invsha717).
func validFullSHA(s string) bool {
	if len(s) != 40 {
		return false
	}
	for _, r := range s {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}

// Parse classifies a `go test -json` stream. A missing or
// non-full SHA is an error: publish only SHA-bound counts. A
// short prefix, branch name or padded label ties the
// inventory to no immutable tree (invsha717); every caller
// already passes a full SHA ($GITHUB_SHA, git rev-parse HEAD).
func Parse(r io.Reader, hdr Header) (Inventory, error) {
	if strings.TrimSpace(hdr.SHA) == "" {
		return Inventory{}, fmt.Errorf("testinventory: SHA is required (counts must be SHA-bound)")
	}
	if !validFullSHA(hdr.SHA) {
		return Inventory{}, fmt.Errorf("testinventory: SHA %q is not a full 40-hex commit (counts must be bound to an immutable tree)", hdr.SHA)
	}
	inv := Inventory{Header: hdr}
	outcomes := map[string]string{}
	firstOutput := map[string]string{} // package\x00test -> signature line
	seedSeen := map[string]bool{}

	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue // blank lines carry no evidence either way
		}
		if line[0] != '{' {
			// Non-JSON lines are unclassified evidence
			// (invnoise733): every producer redirects
			// stdout only and `go test -json` stdout is
			// pure event JSON (build errors arrive as
			// build-output/build-fail events, test output
			// is wrapped in output events), so a plain
			// text or JSON-array line means a corrupt/
			// mixed capture (merged stderr, partial
			// write, foreign output appended). Skipping
			// it beside real passes rendered a SHA-bound
			// green inventory over evidence never
			// classified — the invact728/invghost730
			// shape. Refuse the stream; the caller's
			// render-failure fallback publishes it as
			// unclassified (ciinvfail714).
			return Inventory{}, fmt.Errorf("testinventory: non-JSON event line %q (stream is unclassifiable)", truncate(line, 80))
		}
		if problem := eventKeyProblem(line); problem != "" {
			// Duplicate keys are unclassified evidence
			// (invdup742): json.Unmarshal resolves them
			// last-wins and binds case-insensitively, so
			// {"Action":"fail",...,"Action":"pass"} (or
			// the "ACTION" case variant) classified as a
			// pass and the SHA-bound inventory rendered
			// green over failure evidence overwritten
			// before the invact728/invghost730 guards
			// could see it. Unknown keys are the same
			// shape one layer out (invfield771):
			// Unmarshal ignores them, so a misspelled
			// "Outpu" dropped DATA RACE evidence, an
			// extra "Verdict":"fail" was never checked,
			// and a lone "ACTION":"pass" bound
			// case-insensitively — all green beside real
			// passes. cmd/test2json and cmd/go build
			// events emit each key exactly once in exact
			// case from a fixed set; refuse the stream,
			// the ciinvfail714 fallback publishes it as
			// unclassified.
			return Inventory{}, fmt.Errorf("testinventory: %s (stream is unclassifiable)", problem)
		}
		var ev event
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			return Inventory{}, fmt.Errorf("testinventory: bad event line: %w", err)
		}
		if ev.Elapsed != nil && *ev.Elapsed < 0 {
			// Negative elapsed is value corruption no
			// producer emits (invtype837): Elapsed is
			// seconds a test/package took, >= 0. The
			// typed field alone admits -99 into a green
			// inventory.
			return Inventory{}, fmt.Errorf("testinventory: negative Elapsed %v for package %q (stream is unclassifiable)", *ev.Elapsed, ev.Package)
		}
		switch ev.OutputType {
		case "", "frame", "error", "error-continue":
			// The fixed cmd/test2json OutputType
			// vocabulary (invtype837).
		default:
			return Inventory{}, fmt.Errorf("testinventory: unknown OutputType %q for package %q (stream is unclassifiable)", ev.OutputType, ev.Package)
		}
		switch ev.Action {
		case "start", "run", "pause", "cont", "pass", "bench",
			"fail", "output", "skip", "build-output", "build-fail":
			// The fixed `go test -json` vocabulary
			// (cmd/test2json, plus the go command's
			// build-output/build-fail).
		default:
			// Unknown actions are unclassified
			// evidence (invact728): the switch below
			// has no default, so a corrupt/mixed
			// stream's misspelled terminal ("fial")
			// beside real passes was silently
			// dropped and the SHA-bound inventory
			// rendered green over evidence it never
			// classified — the invpkg722/invterm725
			// false-green shape one layer down.
			// Refuse the stream; the caller's
			// render-failure fallback publishes it
			// as unclassified (ciinvfail714).
			return Inventory{}, fmt.Errorf("testinventory: unknown event action %q for package %q (stream is unclassifiable)", ev.Action, ev.Package)
		}
		if ev.Package != "" && !validImportPath(ev.Package) {
			// A Package containing whitespace is
			// unattributed (invblank755, widened by
			// invspace760): the guard matched only ""
			// and then only all-whitespace, so Package
			// " " and then "a b" counted a ghost pass
			// and rendered a SHA-bound green inventory
			// for a package that does not exist — real
			// import paths never contain whitespace
			// (Vega invpkg722 verdict residual), nor
			// invisible format/control runes (Cf/Cc,
			// invzwsp790: "example.com/\u200ba" counted
			// a ghost package pass the same way), nor
			// lack a letter/digit entirely (invpunct802:
			// "---"/U+FFFD-only counted the same way —
			// every real import path has one), nor carry
			// punctuation outside the import-path element
			// charset or an empty/dot element
			// (invident833: "example.com/a!b" counted
			// green). Clear
			// the name so every check below sees the
			// same unattributed event.
			ev.Package = ""
		}
		if ev.Package == "" {
			// Unattributed events are not evidence
			// (invpkg722): real go test -json events always
			// carry Package, but countTest counted a ghost
			// test pass and a ghost package terminal wrote
			// outcomes[""]="pass", so a corrupt/mixed stream
			// of only unattributed passes rendered a SHA-bound
			// green inventory for no package at all, evading
			// the invempty711/invskip713 guards. Pass/skip/
			// non-terminal ghosts stay uncounted — but a
			// failure-class ghost must never be dropped
			// (invghost730): this check ran before the
			// invact728 validation, so an unattributed
			// fail/build-fail/unknown-action/data-race
			// event beside real passes rendered green over
			// failure evidence never classified. Refuse
			// the stream as unclassifiable instead. The
			// same holds for the two shapes invghost730
			// left falling through (invgout745):
			// build-output with neither Package nor
			// ImportPath (real build events always carry
			// ImportPath, invbuild740), and output
			// carrying [build failed]/[setup failed] —
			// the exact markers noteOutput classifies
			// build-fail when attributed — with no
			// Package to classify. Crash-class output is
			// the same shape (invpanic758, Vega
			// invghost730 residual): real panic/fatal
			// output is always package-attributed, so an
			// unattributed "panic:"/"fatal error:" line
			// beside real passes was dropped and the
			// inventory rendered green over crash
			// evidence never classified.
			if ev.Action == "fail" ||
				((ev.Action == "build-fail" || ev.Action == "build-output") && ev.ImportPath == "") ||
				(ev.Action == "output" && (strings.Contains(ev.Output, "WARNING: DATA RACE") ||
					buildFailMarker(ev.Output) ||
					crashOutput(ev.Output))) {
				return Inventory{}, fmt.Errorf("testinventory: unattributed %q event (stream is unclassifiable)", ev.Action)
			}
			if (ev.Action == "build-output" || ev.Action == "build-fail") && ev.ImportPath != "" {
				// Real build events are attributed by
				// ImportPath, never Package (invbuild740):
				// cmd/go's jsonBuildEvent is {ImportPath,
				// Action, Output}. Without this branch a
				// genuine build-failure stream hit the
				// invghost730 refusal above — build-output
				// dropped, build-fail refused the whole
				// stream, and the SHA-bound inventory
				// rendered nothing for the exact case
				// P0-01 exists for. Classify instead:
				// build-fail names the failed unit
				// build-fail; build-output alone leaves a
				// placeholder so a stream truncated after
				// diagnostics is unknown/red, and later
				// build-fail/package events classify it.
				name := buildUnitName(ev.ImportPath)
				if ev.Action == "build-fail" {
					outcomes[name] = "build-fail"
				} else if _, ok := outcomes[name]; !ok {
					outcomes[name] = ""
				}
			}
			continue
		}
		if _, ok := outcomes[ev.Package]; !ok {
			outcomes[ev.Package] = ""
		}
		switch ev.Action {
		case "build-fail":
			outcomes[ev.Package] = "build-fail"
		case "output":
			inv.noteOutput(ev, outcomes, firstOutput, seedSeen)
		case "pass", "fail", "skip":
			if ev.Test != "" && ghostTestName(ev.Test, ev.Action) {
				// A ghost Test name is a ghost terminal
				// (invspace760, widened by invtestws765):
				// real top-level names are identifiers
				// and subtests are "TestX/sub name", so
				// whitespace anywhere in the top-level
				// segment ("Test Ghost", " TestGhost")
				// or a blank/empty subtest segment is
				// never a real test, but countTest
				// counted it as a real pass, so one
				// ghost beside a package pass terminal
				// rendered green with zero real tests
				// executed, evading invempty711/
				// invskip713. Pass/skip ghosts stay
				// uncounted (never a package terminal
				// either); a ghost-name fail is
				// unclassifiable failure evidence,
				// refused like the unattributed ghost
				// (invghost730) instead of dropped
				// beside real passes.
				if ev.Action == "fail" {
					return Inventory{}, fmt.Errorf("testinventory: ghost test name %q on %q event for package %q (stream is unclassifiable)", ev.Test, ev.Action, ev.Package)
				}
				continue
			}
			if ev.Test == "" {
				// Package terminal event. Build-fail and no-tests
				// classifications from output/build events win over
				// the generic package skip that follows them, but a
				// fail terminal is never swallowed (invterm725):
				// first-wins let an earlier pass/skip terminal or
				// [no test files] pre-classification discard a
				// later package fail (mixed/concatenated stream,
				// TestMain/panic with no test-level fail), so the
				// SHA-bound inventory rendered green over a stream
				// containing a package failure. Fail overrides
				// pass/skip/no-tests, never build-fail; a later
				// pass does not clear an earlier fail.
				if ev.Action == "fail" && outcomes[ev.Package] != "build-fail" {
					outcomes[ev.Package] = "fail"
				} else if outcomes[ev.Package] == "" {
					outcomes[ev.Package] = ev.Action
				}
				if ev.FailedBuild != "" {
					// The fail terminal names the build
					// unit that broke (invbuild740):
					// classify it build-fail even if the
					// build events were lost, and name an
					// imported dependency that failed
					// instead of only its importer.
					outcomes[buildUnitName(ev.FailedBuild)] = "build-fail"
				}
				continue
			}
			inv.countTest(ev, firstOutput)
		}
	}
	if err := sc.Err(); err != nil {
		return Inventory{}, fmt.Errorf("testinventory: read events: %w", err)
	}
	names := make([]string, 0, len(outcomes))
	for name := range outcomes {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		outcome := outcomes[name]
		if outcome == "" {
			outcome = "unknown" // stream ended before a terminal event
		}
		inv.Packages = append(inv.Packages, PackageResult{Name: name, Outcome: outcome})
	}
	sort.Slice(inv.Failures, func(i, j int) bool {
		if inv.Failures[i].Package != inv.Failures[j].Package {
			return inv.Failures[i].Package < inv.Failures[j].Package
		}
		return inv.Failures[i].Test < inv.Failures[j].Test
	})
	sort.Strings(inv.ShuffleSeeds)
	return inv, nil
}

// eventKeys is the exact top-level key set real producers
// emit (invfield771): cmd/test2json's TestEvent {Time,
// Action, Package, Test, Elapsed, Output, OutputType,
// FailedBuild} plus cmd/go's jsonBuildEvent ImportPath
// (verified against Go 1.27.4 source). Anything else —
// misspelled, case-variant or extra — is a key no producer
// wrote, whose value Unmarshal would silently drop or
// case-fold into a field.
var eventKeys = map[string]bool{
	"Time": true, "Action": true, "Package": true,
	"Test": true, "Elapsed": true, "Output": true,
	"OutputType": true, "FailedBuild": true,
	"ImportPath": true,
}

// eventKeyProblem returns a refusal naming the first
// top-level object key that repeats under case-insensitive
// normalization (invdup742) or falls outside the exact
// producer key set (invfield771), or "" when every key is
// unique and known. A malformed line also returns "":
// json.Unmarshal right after reports the syntax error with
// its existing message.
func eventKeyProblem(line string) string {
	dec := json.NewDecoder(strings.NewReader(line))
	tok, err := dec.Token()
	if err != nil {
		return ""
	}
	if d, ok := tok.(json.Delim); !ok || d != '{' {
		return ""
	}
	seen := map[string]bool{}
	for dec.More() {
		ktok, err := dec.Token()
		if err != nil {
			return ""
		}
		key, ok := ktok.(string)
		if !ok {
			return ""
		}
		norm := strings.ToLower(key)
		if seen[norm] {
			return fmt.Sprintf("duplicate event key %q", key)
		}
		seen[norm] = true
		if !eventKeys[key] {
			return fmt.Sprintf("unknown event key %q", key)
		}
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return ""
		}
	}
	return ""
}

// invisibleRune reports a rune that renders as nothing and
// appears in no Go identifier or import path (invzwsp790,
// Vega invtestws765 residual): whitespace, format runes
// (category Cf — U+200B ZERO WIDTH SPACE, U+FEFF, U+00AD;
// none is unicode.IsSpace, so the invtestws765 guard counted
// "Test\u200bGhost" as a real pass) and control runes (Cc).
// Combining marks (Mn/Me, invcomb806) are the same shape one
// class over: U+0301, U+034F COMBINING GRAPHEME JOINER and
// U+FE0F variation selector render attached or not at all,
// and Go identifiers (letters/digits/underscore) and import
// paths admit neither, so "example.com/a\u0301" and
// "TestGo\u034fst" counted ghost passes green. Spacing
// combining marks (Mc, invmc809) are the last mark class:
// U+09BE BENGALI VOWEL SIGN AA and U+093E DEVANAGARI VOWEL
// SIGN AA render attached to the preceding consonant and
// are likewise no letter/digit, so "example.com/a\u09be"
// and "Test\u09beGhost" counted ghost passes green. A
// subtest segment with visible letters plus a combining
// mark stays ordinary naming: ghostTestName only refuses a
// segment with no visible rune at all.
func invisibleRune(r rune) bool {
	return unicode.IsSpace(r) || unicode.In(r, unicode.Cf, unicode.Cc, unicode.Mn, unicode.Me, unicode.Mc)
}

// hasLetterOrDigit reports whether s contains a unicode
// letter or digit (invpunct802: real import paths and
// top-level test identifiers always do; punctuation-only
// and U+FFFD-only ghost names never do).
func hasLetterOrDigit(s string) bool {
	return strings.IndexFunc(s, func(r rune) bool {
		return unicode.IsLetter(r) || unicode.IsDigit(r)
	}) >= 0
}

// validImportPath reports whether s has import-path shape
// (invident833): slash-separated elements, each non-empty,
// not starting or ending with a dot, containing a letter or
// digit, and carrying only letters, digits and -._~+ — the
// element charset cmd/go admits (module paths use the same
// set minus +; a directory element may carry +). This
// subsumes the whitespace/invisible (invblank755/
// invspace760/invzwsp790/invcomb806/invmc809) and
// punctuation-only (invpunct802) Package guards: none of
// those runes is in the charset, and a letter/digit-free
// element ("---", "~") is refused per element.
func validImportPath(s string) bool {
	for _, elem := range strings.Split(s, "/") {
		if elem == "" || elem[0] == '.' || elem[len(elem)-1] == '.' ||
			!hasLetterOrDigit(elem) {
			return false
		}
		for _, r := range elem {
			if !unicode.IsLetter(r) && !unicode.IsDigit(r) &&
				r != '-' && r != '.' && r != '_' && r != '~' && r != '+' {
				return false
			}
		}
	}
	return true
}

// goIdentifier reports whether s is a Go identifier
// (invident833): letter or underscore first, then letters,
// digits and underscores. Unicode letters count, as in the
// language (TestÄlpha is a real test name); combining marks
// do not, matching the invcomb806/invmc809 guards this
// subsumes for the top-level segment.
func goIdentifier(s string) bool {
	for i, r := range s {
		if r == '_' || unicode.IsLetter(r) {
			continue
		}
		if i > 0 && unicode.IsDigit(r) {
			continue
		}
		return false
	}
	return s != ""
}

// runnableTopName reports whether a top-level segment is a
// name a producer emits a pass/fail/skip terminal for
// (invprefix848): Test/Fuzz plus a suffix not starting
// lowercase (Test_Alpha/Test9Alpha are real, bare Test and
// Testghost are not; TestMain is never a counted terminal),
// Example bare or with a suffix not starting lowercase
// (Example_suffix is real, Exampleghost is not), or
// Benchmark plus such a suffix on fail/skip only — a
// benchmark pass terminal is never emitted (bench/output
// instead), while b.Skip/b.Fatal do emit skip/fail.
func runnableTopName(top, action string) bool {
	suffixOK := func(suffix string) bool {
		if suffix == "" {
			return false
		}
		r, _ := utf8.DecodeRuneInString(suffix)
		return !unicode.IsLower(r)
	}
	for _, prefix := range []string{"Test", "Fuzz"} {
		if suffix, ok := strings.CutPrefix(top, prefix); ok {
			return suffixOK(suffix) && top != "TestMain"
		}
	}
	if suffix, ok := strings.CutPrefix(top, "Example"); ok {
		return suffix == "" || suffixOK(suffix)
	}
	if suffix, ok := strings.CutPrefix(top, "Benchmark"); ok {
		return action != "pass" && suffixOK(suffix)
	}
	return false
}

// ghostTestName reports a Test name no real `go test -json`
// stream emits (invtestws765, widened by invzwsp790,
// invpunct802, invident833 and invprefix848): the top-level
// segment (before the first "/") is not a runnable
// Test/Fuzz/Example/Benchmark shape for this action —
// whitespace/invisible-format, empty, letter/digit-free,
// punctuation-bearing ("Test-Ghost!"), digit-start and
// non-runnable-prefix ("Ghost", "Testghost") shapes all
// land here — or a subtest segment has no visible rune.
// Spaces and punctuation inside a non-blank subtest segment
// ("TestAlpha/sub name", "TestAlpha/---") are ordinary
// evidence.
func ghostTestName(name, action string) bool {
	segments := strings.Split(name, "/")
	if !goIdentifier(segments[0]) || !runnableTopName(segments[0], action) {
		return true
	}
	for _, seg := range segments[1:] {
		if strings.IndexFunc(seg, func(r rune) bool { return !invisibleRune(r) }) < 0 {
			return true
		}
	}
	return false
}

// buildFailMarker reports whether output carries a
// [build failed]/[setup failed] marker in any case
// (invmark786, Vega invgout745 residual). Real cmd/go emits
// the markers exact-lowercase; the case-sensitive check let a
// case-variant marker fall through both the unattributed-ghost
// refusal and package-level classification, rendering green
// over build-failure evidence never classified — the
// invact728/invdup742 case-variant class. Test-attributed
// quoting never reaches classification (invattr719).
func buildFailMarker(s string) bool {
	lower := strings.ToLower(s)
	return strings.Contains(lower, "[build failed]") ||
		strings.Contains(lower, "[setup failed]")
}

// crashOutput reports the genuine runtime crash shapes
// (invpanic758, widened invcrash792): any line of the output
// starting, case-insensitively, "panic" or "fatal error"
// with optional space before the colon, "[signal ", or
// "goroutine <digits> [". The exact-lowercase whole-string
// prefix check let every variant Vega's invpanic758 residual
// named fall through the unattributed-ghost refusal and drop
// green beside real passes; real runtime crash output is
// always package-attributed and exact-shape, so a variant
// with no Package is corrupt/mixed capture, never green —
// the invmark786 case-variant class. Prefix per line, not
// substring — attributed output quoting crash text mid-line
// is ordinary printing (invattr719), and only the
// unattributed branch refuses on this, where no package
// exists to classify the crash under.
func crashOutput(s string) bool {
	for _, line := range strings.Split(s, "\n") {
		line = strings.ToLower(strings.TrimSpace(line))
		for _, head := range []string{"panic", "fatal error"} {
			if rest, ok := strings.CutPrefix(line, head); ok &&
				strings.HasPrefix(strings.TrimLeft(rest, " \t"), ":") {
				return true
			}
		}
		if strings.HasPrefix(line, "[signal ") {
			return true
		}
		if rest, ok := strings.CutPrefix(line, "goroutine "); ok {
			digits := 0
			for digits < len(rest) && rest[digits] >= '0' && rest[digits] <= '9' {
				digits++
			}
			if digits > 0 && strings.HasPrefix(rest[digits:], " [") {
				return true
			}
		}
	}
	return false
}

// harnessLine reports go-test bookkeeping output (=== RUN/PAUSE/
// CONT/NAME, --- PASS/FAIL/SKIP/BENCH) that precedes real failure
// output in a -json stream and must not become a signature.
func harnessLine(s string) bool {
	for _, prefix := range []string{
		"=== RUN", "=== PAUSE", "=== CONT", "=== NAME",
		"--- PASS", "--- FAIL", "--- SKIP", "--- BENCH",
		"-test.shuffle",
	} {
		if strings.HasPrefix(s, prefix) {
			return true
		}
	}
	return false
}

func (inv *Inventory) noteOutput(ev event, outcomes map[string]string, firstOutput map[string]string, seedSeen map[string]bool) {
	out := ev.Output
	if strings.Contains(out, "WARNING: DATA RACE") {
		inv.DataRaces++
	}
	if ev.Test != "" {
		key := ev.Package + "\x00" + ev.Test
		if _, ok := firstOutput[key]; !ok {
			if s := strings.TrimSpace(out); s != "" && !harnessLine(s) {
				firstOutput[key] = truncate(s, 200)
			}
		}
	}
	// Shuffle seed provenance comes only from the genuine
	// seed line (invseed753): package-level output (Test
	// empty) of exactly "-test.shuffle <digits>", the one
	// shape cmd/test2json emits before any test runs
	// (verified against real `go test -json -shuffle=on`).
	// Scanning any output for the substring let a passing
	// test printing "-test.shuffle 999999" inject a forged
	// seed beside the real one into the SHA-bound inventory,
	// exit 0 — reproducibility provenance forged by arbitrary
	// test printing, the invattr719 class. Test-attributed,
	// embedded-in-text and non-numeric shapes are ordinary
	// output, never provenance.
	if ev.Test == "" {
		if fields := strings.Fields(out); len(fields) == 2 &&
			fields[0] == "-test.shuffle" && isDigits(fields[1]) &&
			!seedSeen[fields[1]] {
			seedSeen[fields[1]] = true
			inv.ShuffleSeeds = append(inv.ShuffleSeeds, fields[1])
		}
	}
	// Package classification comes from package-level output
	// only (invattr719): "[no test files]" / "[build failed]"
	// / "[setup failed]" are go-tool lines with Test empty.
	// Test-attributed output is arbitrary printing — a passing
	// test quoting "[build failed]" must not turn its package
	// build-fail and the inventory red on a green suite.
	if ev.Package == "" || ev.Test != "" {
		return
	}
	switch {
	case buildFailMarker(out):
		// Build-fail is sticky and wins over no-tests in
		// either order: a package that failed to build is
		// never reclassified as merely having no tests.
		outcomes[ev.Package] = "build-fail"
	case strings.Contains(out, "[no test files]"):
		if outcomes[ev.Package] == "" {
			outcomes[ev.Package] = "no-tests"
		}
	}
}

func (inv *Inventory) countTest(ev event, firstOutput map[string]string) {
	sub := strings.Contains(ev.Test, "/")
	switch ev.Action {
	case "pass":
		if sub {
			inv.SubPass++
		} else {
			inv.TopPass++
		}
	case "skip":
		if sub {
			inv.SubSkip++
		} else {
			inv.TopSkip++
		}
	case "fail":
		if sub {
			inv.SubFail++
		} else {
			inv.TopFail++
		}
		inv.Failures = append(inv.Failures, Failure{
			Package:   ev.Package,
			Test:      ev.Test,
			Signature: firstOutput[ev.Package+"\x00"+ev.Test],
		})
	}
}

// hasASCIIAlnum reports whether s contains an ASCII letter
// or digit (invinvis800: genuine compiler/platform
// provenance always does; empty, whitespace, invisible
// format/control and punctuation-only values never do).
func hasASCIIAlnum(s string) bool {
	for _, r := range s {
		if (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
			return true
		}
	}
	return false
}

// isDigits reports whether s is a non-empty run of ASCII
// digits (invseed753: a shuffle seed is a decimal integer).
func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

// mdCodeSpan makes a repo-controlled value safe inside a
// single-backtick code span (invsig736): whitespace runs —
// newlines included — collapse to single spaces so the value
// can never start a forged markdown line, and backticks are
// stripped so it cannot break out of the span. Inside a code
// span no other markdown is parsed.
func mdCodeSpan(s string) string {
	return strings.ReplaceAll(strings.Join(strings.Fields(s), " "), "`", "")
}

// mdText makes free repo-controlled text (a failure
// signature: arbitrary test printing) safe as inline
// markdown (invsig736): whitespace collapses as in
// mdCodeSpan, and markdown/HTML-active characters are
// backslash-escaped so the text cannot forge a heading,
// link, emphasis or raw HTML in the SHA-bound inventory.
func mdText(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	r := strings.NewReplacer(
		`\`, `\\`, "`", "\\`", "*", `\*`, "_", `\_`,
		"[", `\[`, "]", `\]`, "<", `\<`, ">", `\>`,
		"#", `\#`, "|", `\|`,
	)
	return r.Replace(s)
}

// Render prints the inventory as deterministic Markdown.
// Every interpolated value is repo-controlled text and goes
// through mdCodeSpan/mdText (invsig736); only the validated
// hex SHA is printed verbatim.
func (inv Inventory) Render() string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Test failure inventory\n\n")
	fmt.Fprintf(&b, "- SHA: `%s`\n- Compiler: `%s`\n- Platform: `%s`\n", inv.Header.SHA, mdCodeSpan(inv.Header.Compiler), mdCodeSpan(inv.Header.Platform))
	if len(inv.ShuffleSeeds) > 0 {
		seeds := make([]string, len(inv.ShuffleSeeds))
		for i, s := range inv.ShuffleSeeds {
			seeds[i] = mdCodeSpan(s)
		}
		fmt.Fprintf(&b, "- Shuffle seeds: %s\n", strings.Join(seeds, ", "))
	}
	fmt.Fprintf(&b, "\n| Scope | Pass | Fail | Skip |\n|---|---:|---:|---:|\n")
	fmt.Fprintf(&b, "| Top-level tests | %d | %d | %d |\n", inv.TopPass, inv.TopFail, inv.TopSkip)
	fmt.Fprintf(&b, "| Subtests | %d | %d | %d |\n", inv.SubPass, inv.SubFail, inv.SubSkip)
	counts := map[string]int{}
	for _, p := range inv.Packages {
		counts[p.Outcome]++
	}
	if inv.DataRaces > 0 {
		fmt.Fprintf(&b, "\nData races: %d\n", inv.DataRaces)
	}
	fmt.Fprintf(&b, "\nPackages: %d pass, %d fail, %d build-fail, %d no-tests, %d skip, %d unknown (of %d).\n",
		counts["pass"], counts["fail"], counts["build-fail"], counts["no-tests"], counts["skip"], counts["unknown"], len(inv.Packages))
	if inv.ExecutedTests() == 0 {
		fmt.Fprintf(&b, "\nINCOMPLETE: zero executed tests in this stream — not evidence of a passing suite (invempty711).\n")
	} else if inv.PassedTests() == 0 {
		fmt.Fprintf(&b, "\nNO PASSES: zero passed tests in this stream — skipped checks are not passed checks (invskip713).\n")
	}
	if len(inv.Failures) > 0 {
		fmt.Fprintf(&b, "\n## Failures (%d)\n\n", len(inv.Failures))
		for _, f := range inv.Failures {
			fmt.Fprintf(&b, "- `%s` `%s` — %s\n", mdCodeSpan(f.Package), mdCodeSpan(f.Test), mdText(f.Signature))
		}
	}
	for _, outcome := range []string{"fail", "build-fail", "no-tests", "skip", "unknown"} {
		var names []string
		for _, p := range inv.Packages {
			if p.Outcome == outcome {
				names = append(names, p.Name)
			}
		}
		if len(names) > 0 {
			fmt.Fprintf(&b, "\n## Packages: %s (%d)\n\n", outcome, len(names))
			for _, n := range names {
				fmt.Fprintf(&b, "- `%s`\n", mdCodeSpan(n))
			}
		}
	}
	return b.String()
}

// openEvents opens the untrusted events file fail-closed
// (invread738). A bare os.Open followed symlinks (a planted
// green stream, or a foreign file whose first line leaks via
// the render-failure fallback), blocked forever opening a
// FIFO, and read devices — the test/race jobs execute repo
// code in the workspace before the inventory step, so the
// events path is repo-controllable at open time and the gate
// hung or published forged SHA-bound counts instead of
// refusing (exit 2, fallback inventory). Mirror depread737:
// Lstat + regular check, O_NOFOLLOW|O_NONBLOCK open, SameFile
// against the handle so a swap between check and open is
// refused. invevlink774 (Vega invread738 residual): the
// identity binding extends to the inode's exclusive
// ownership and the immediate parent directory — a
// hardlinked events file (one inode serving as both
// test-events.json and race-events.json, so updating
// either name rewrites the other inventory's input) and
// a symlinked parent directory (the invread738 redirect
// one level up, retargeting which stream the SHA-bound
// inventory certifies) rendered green; depmanlink773
// closed the deploymanifest twin. Ancestors above the
// immediate parent stay unrefused, the final-component
// limit every prior leg carries. No total-size cap: Parse streams with a 16 MiB
// line cap, legit race streams are large, and the job
// timeout bounds read time.
func openEvents(path string) (*os.File, error) {
	// invevlink774: the immediate parent directory's
	// identity is bound, like the final component
	// (invread738) and the deploymanifest -dir
	// (depmanlink773). Lstat, never Stat: the parent must
	// be the real directory, not a link retargeting the
	// read outside the named directory. A bare filename
	// (parent ".") and real parents are unchanged.
	parent := filepath.Dir(path)
	pinfo, err := os.Lstat(parent)
	if err != nil {
		return nil, err
	}
	if pinfo.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("parent directory %s of %s is a symlink; refusing to read events outside the named directory", parent, path)
	}
	if !pinfo.IsDir() {
		return nil, fmt.Errorf("parent %s of %s is not a directory (mode %s); refusing to read events", parent, path, pinfo.Mode())
	}
	// invparperm784: the parent directory's mode is bound
	// too, like the events inode's (invperm782). A
	// world-writable non-sticky parent lets any local user
	// unlink/rename-replace the captured stream by name
	// between capture and this read, forging SHA-bound
	// counts without writing the protected inode. Sticky
	// world-writable (1777, the /tmp shape) stays allowed:
	// only the owner can rename there. Group-writable
	// shared layouts stay allowed, as for the file.
	if pinfo.Mode().Perm()&0o002 != 0 && pinfo.Mode()&os.ModeSticky == 0 {
		return nil, fmt.Errorf("parent directory %s of %s is world-writable without the sticky bit (mode %s); refusing to read events anyone can replace by name", parent, path, pinfo.Mode())
	}
	linfo, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !linfo.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file (mode %s); refusing to read events through a link or special file", path, linfo.Mode())
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	finfo, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	if !finfo.Mode().IsRegular() || !os.SameFile(linfo, finfo) {
		f.Close()
		return nil, fmt.Errorf("%s changed between check and open; refusing to read", path)
	}
	// invevlink774: the events inode must be exclusively
	// owned, like the manifest (depmanlink773). The fd
	// stat is the read inode's own link count, not a
	// re-stat of the path.
	if st, ok := finfo.Sys().(*syscall.Stat_t); ok && st.Nlink > 1 {
		f.Close()
		return nil, fmt.Errorf("%s has %d links; refusing to read events hardlinked to another name", path, st.Nlink)
	}
	// invperm782: the events inode must stay exclusively
	// owner-controlled, like its identity (invevlink774)
	// and the deploymanifest bound pair (depperm781). A
	// world-writable stream can be rewritten in place by
	// any local user between `go test -json` capture and
	// this read, so the SHA-bound inventory would certify
	// counts nobody produced; setuid/setgid is a shape no
	// producer redirect writes. Group-writable stays
	// allowed (umask 0002 shared layout). The fd mode is
	// the read inode's own, like the link count above.
	if finfo.Mode().Perm()&0o002 != 0 {
		f.Close()
		return nil, fmt.Errorf("%s is world-writable (mode %s); refusing to read events anyone can rewrite", path, finfo.Mode())
	}
	if finfo.Mode()&os.ModeSetuid != 0 {
		f.Close()
		return nil, fmt.Errorf("%s is setuid (mode %s); refusing to read events no producer redirect writes", path, finfo.Mode())
	}
	if finfo.Mode()&os.ModeSetgid != 0 {
		f.Close()
		return nil, fmt.Errorf("%s is setgid (mode %s); refusing to read events no producer redirect writes", path, finfo.Mode())
	}
	return f, nil
}

// onceFlags registers string flags that may be given at
// most once (invdupflag767, depdupflag766 pattern). Plain
// fs.String flags resolve a repeat last-wins silently, so
// the first -sha/-compiler/-platform a publish script named
// was discarded and the SHA-bound inventory rendered green
// bound to the last occurrence only. Set records the first
// repeated flag name; run refuses it after Parse, before
// the events file is opened or anything rendered. All
// forms (-sha X, -sha=X, --sha X) count as the same flag.
type onceFlags struct{ dup string }

type onceString struct {
	target *string
	name   string
	owner  *onceFlags
	seen   bool
}

func (o *onceString) String() string {
	if o.target == nil {
		return ""
	}
	return *o.target
}

func (o *onceString) Set(v string) error {
	if o.seen && o.owner.dup == "" {
		o.owner.dup = o.name
	}
	o.seen = true
	*o.target = v
	return nil
}

func (o *onceFlags) stringVar(fs *flag.FlagSet, target *string, name, value, usage string) {
	*target = value
	fs.Var(&onceString{target: target, name: name, owner: o}, name, usage)
}

// run is the CLI seam (invout748, deploymanifest pattern):
// exit 1 when the inventory has failures, 2 on usage/input/
// output errors, 0 otherwise. The render write is checked —
// callers redirect stdout to the retained evidence file, so a
// discarded write error (ENOSPC mid-render, broken pipe, short
// write) exited 0 green over a truncated/empty SHA-bound
// inventory, bypassing the callers' empty-file fallback on a
// partial write and leaving inv_status 0 on a total one.
func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("testinventory", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var once onceFlags
	var shaVal, compilerVal, platformVal string
	once.stringVar(fs, &shaVal, "sha", "", "full commit SHA the event stream was produced from (required)")
	once.stringVar(fs, &compilerVal, "compiler", runtime.Version(), "compiler that produced the stream")
	once.stringVar(fs, &platformVal, "platform", runtime.GOOS+"/"+runtime.GOARCH, "platform that produced the stream")
	sha, compiler, platform := &shaVal, &compilerVal, &platformVal
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if once.dup != "" {
		fmt.Fprintf(stderr, "testinventory: duplicate -%s flag; refusing to discard the first occurrence\n", once.dup)
		return 2
	}
	// invhdr750: an explicitly empty -compiler/-platform is
	// not "use the default". `-compiler ""` (unset TOOLCHAIN
	// in a publish script) overwrote the runtime default and
	// rendered blank provenance in the SHA-bound inventory,
	// exit 0 — a toolchain change became indistinguishable
	// from a code change in the retained evidence, the
	// depempty749 class. Whitespace-only collapses to blank
	// in mdCodeSpan the same way. invinvis800 widens the
	// guard: TrimSpace (unicode.IsSpace) excludes format
	// runes (Cf: U+200B, U+FEFF, U+00AD) and control runes
	// (Cc), so invisible-format-only and punctuation-only
	// values passed and rendered near-blank provenance green
	// — the ciinvis798/makeinvis799 class in this tool.
	// Require an ASCII alphanumeric, as genuine go1.27.4 /
	// linux/amd64 provenance always contains one; this
	// subsumes the empty/whitespace refusal. Visit
	// distinguishes given from omitted: omitted keeps the
	// runtime defaults, explicit genuine is unchanged.
	emptyFlag := ""
	fs.Visit(func(f *flag.Flag) {
		if (f.Name == "compiler" && !hasASCIIAlnum(*compiler)) ||
			(f.Name == "platform" && !hasASCIIAlnum(*platform)) {
			emptyFlag = f.Name
		}
	})
	if emptyFlag != "" {
		fmt.Fprintf(stderr, "testinventory: -%s has no alphanumeric provenance (unset variable?); refusing to publish counts with blank provenance\n", emptyFlag)
		return 2
	}

	in := stdin
	if fs.NArg() == 1 {
		f, err := openEvents(fs.Arg(0))
		if err != nil {
			fmt.Fprintln(stderr, "testinventory:", err)
			return 2
		}
		defer f.Close()
		in = f
	} else if fs.NArg() > 1 {
		fmt.Fprintln(stderr, "usage: testinventory -sha <full-sha> [events.json]")
		return 2
	}
	inv, err := Parse(in, Header{SHA: *sha, Compiler: *compiler, Platform: *platform})
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	rendered := inv.Render()
	if n, err := io.WriteString(stdout, rendered); err != nil || n != len(rendered) {
		// io.WriteString passes the count through unchecked,
		// so a short write with a nil error is checked here:
		// either way part of the evidence never landed.
		if err == nil {
			err = io.ErrShortWrite
		}
		fmt.Fprintln(stderr, "testinventory: write inventory:", err)
		return 2
	}
	if inv.HasFailures() {
		return 1
	}
	return 0
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}
