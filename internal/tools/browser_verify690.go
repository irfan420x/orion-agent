package tools

// r690 lane A verify690 (deferred verify689 lean gap): the
// standalone verify action discarded verifyState650's pass bool
// and always appended the lean snapshot (2000 chars + 50
// element lines, leansnap653), resent in history on every later
// step/turn. Chain assert_text PASS already omits the dump
// (r682) and core r655 anchoredVerifyVerdict655 parses only
// the first line and delivers PASS as a deterministic final
// with no provider call, so the dump after a standalone PASS
// is pure token waste.
//
// Pure platform-independent core (Windows-ready): plain values
// in, result text out; the only wiring is the verify case in
// browser_session.go. FAIL keeps the snapshot for diagnosis;
// an explicit max_chars is honoured exactly (dump kept even on
// PASS), matching the leansnap653 contract. Dialog evidence
// stays on the verdict line either way.

import "fmt"

// verifyResult690 shapes the standalone verify result: PASS at
// default caps returns the anchored verdict line only; every
// other case keeps the snapshot below it, byte-identical to
// the pre-r690 format.
func verifyResult690(engine, verdict string, pass bool, dialog, snap string, maxCharsExplicit bool) string {
	head := fmt.Sprintf("Browser session (%s): %s%s", engine, verdict, dialog)
	if pass && !maxCharsExplicit {
		return head
	}
	return head + "\n" + snap
}
