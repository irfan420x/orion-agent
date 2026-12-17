package tools

// r342b: CDP Page.navigate errorText shaping.
//
// drivePage echoed the browser-supplied errorText raw into the
// tool error — bounded only by the 8MiB CDP message cap, with
// newlines/control intact, so a hostile or compromised browser
// endpoint could inject fake result lines and unbounded text
// into the model context. Every sibling browser-controlled
// string (exceptionDetails, dialog/auth/crash evidence, titles,
// labels) is sanitizeSessionField'd; this leg was the exception.
//
// Cap 300 runes matches exceptionDetails. Innocent values
// (net::ERR_NAME_NOT_RESOLVED) pass byte-identical. A
// control-only errorText sanitizes to empty; navigation still
// failed, so report a generic reason instead of falling
// through to the load wait.

func browserNavErrorText342b(errorText string) string {
	if shaped := sanitizeSessionField(errorText, 300); shaped != "" {
		return shaped
	}
	return "unknown navigation error"
}
