package main

import (
	"strings"
	"testing"
)

// Synthetic `go test -json` stream: one passing package with a
// subtest, one failing package, one build failure, one no-test
// package, and a shuffle seed line. Expected values below are
// derived by hand from this fixture, not from the parser.
const fixture = `{"Action":"run","Package":"example.com/a","Test":"TestAlpha"}
{"Action":"output","Package":"example.com/a","Test":"TestAlpha","Output":"-test.shuffle 12345\n"}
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
}

func TestParseRequiresSHABinding(t *testing.T) {
	if _, err := Parse(strings.NewReader(fixture), Header{}); err == nil {
		t.Error("Parse without SHA succeeded; counts must be SHA-bound only")
	}
}

func TestRenderIsDeterministicAndSHABound(t *testing.T) {
	inv, err := Parse(strings.NewReader(fixture), Header{SHA: "abc123", Compiler: "go1.27.4", Platform: "linux/amd64"})
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	out := inv.Render()
	for _, needle := range []string{"abc123", "go1.27.4", "linux/amd64", "example.com/c", "build-fail", "TestBroken", "12345"} {
		if !strings.Contains(out, needle) {
			t.Errorf("render missing %q:\n%s", needle, out)
		}
	}
	if inv.Render() != out {
		t.Error("render not deterministic")
	}
}
