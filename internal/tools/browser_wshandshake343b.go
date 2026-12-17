package tools

// r343 lane B: DevTools websocket dial refusal echo sanitization.
//
// dialCDPWebSocket echoed endpoint-supplied strings raw: the
// handshake-refused status line (bounded only by the 16KiB
// handshake budget, control/ESC chars intact, from whatever
// loopback service answers the port — spoofed/broken endpoint
// or port race) and the scheme/host/port from a spoofed
// /json/list webSocketDebuggerUrl (unbounded length). That
// error reaches the model result, so a hostile endpoint could
// inject fake result lines / terminal escapes and kilobytes
// of text — the class sanitizeSessionField exists for, and
// every sibling browser-controlled string (dialog/auth/crash
// evidence, exceptionDetails, protoerr341b protocol errors)
// already goes through it. The dial leg was the remaining
// unsanitized echo. Innocent refusals stay byte-identical.
// Residual: validateDebuggerWSURL raw echo — sole caller
// discards its error, not surfaced; live proof UNVERIFIED.

import "fmt"

func wsHandshakeRefused343b(status string) error {
	clean := sanitizeSessionField(status, 200)
	if clean == "" {
		clean = "(empty status line)"
	}
	return fmt.Errorf("DevTools handshake refused: %s", clean)
}

func wsSchemeRefused343b(scheme string) error {
	return fmt.Errorf("DevTools websocket URL scheme %q, want ws",
		sanitizeSessionField(scheme, 32))
}

func wsHostRefused343b(host string) error {
	return fmt.Errorf("refusing DevTools websocket to non-loopback host %q (want a loopback IP literal)",
		sanitizeSessionField(host, 200))
}

func wsPortRefused343b(host string) error {
	return fmt.Errorf("refusing DevTools websocket without explicit loopback port %q",
		sanitizeSessionField(host, 200))
}
