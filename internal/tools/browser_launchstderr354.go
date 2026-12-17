package tools

import "strings"

// r354 lane A: Chromium launch stderr tail shaping.
//
// launchBrowser echoed the stderr tail raw into both
// launch-failure tool errors (deadline + early-exit legs) —
// bounded only by the 8192-byte cappedBuffer, newlines/ANSI/
// control intact, so browser-supplied text could inject fake
// result lines and ~8KiB of token burn into the model context.
// Every sibling browser-controlled string (naverr342b
// errorText, protoerr341b protocol errors, exceptionDetails,
// dialog/auth/crash evidence) is sanitizeSessionField'd; the
// launch tail was the exception.
//
// Keep the LAST 600 runes before shaping: the fatal cause
// (missing lib, sandbox refusal) sits at the end of the tail,
// and head-truncation would cut exactly that. Innocent short
// stderr passes byte-identical; a control-only tail shapes to
// empty and the existing no-tail error leg fires.

func browserLaunchStderr354(tail string) string {
	tail = strings.TrimSpace(tail)
	if r := []rune(tail); len(r) > 600 {
		tail = string(r[len(r)-600:])
	}
	return sanitizeSessionField(tail, 600)
}
