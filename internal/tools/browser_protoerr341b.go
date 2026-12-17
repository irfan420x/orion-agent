package tools

// r341 lane B: protocol error echo sanitization.
//
// cdpClient.readLoop shaped CDP/BiDi error replies raw
// (`CDP error %d: %s`, `BiDi error %s: %s`): the code and
// message are browser-supplied (BiDi messages can embed
// page-influenced URL/title text) and were bounded only by
// maxCDPMessageBytes (8 MiB), newlines intact. That error
// reaches the model result, so a hostile or broken endpoint
// could inject fake result lines ("Browser page: ...",
// "Origin: ...") and unbounded text — the exact class
// sanitizeSessionField exists for, and every sibling
// browser-controlled string (dialog/auth/crash evidence,
// exceptionDetails on both legs, snapshot/extract fields,
// navtimeout299 cause) already goes through it. Protocol
// errors were the remaining unsanitized echo.
//
// Shape is preserved byte-for-byte for innocent errors:
// navtimeout299 parses the "BiDi error <code>:" prefix, so
// the code is de-controlled/capped and stripped of ':' (a
// colon in a hostile code must not forge the classifier's
// code boundary), the message capped at 300 runes like
// exceptionDetails. No URL/page content beyond the capped
// message is reported (go-security-audit: log/result
// injection + unbounded input).

import (
	"fmt"
	"strings"
)

func cdpProtocolError341b(code int, message string) error {
	return fmt.Errorf("CDP error %d: %s", code,
		sanitizeSessionField(message, 300))
}

func bidiProtocolError341b(code, message string) error {
	code = sanitizeSessionField(strings.ReplaceAll(code, ":", " "), 64)
	if code == "" {
		code = "unknown error"
	}
	return fmt.Errorf("BiDi error %s: %s", code,
		sanitizeSessionField(message, 300))
}
