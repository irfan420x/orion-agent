package tools

import (
	"context"
	"strings"
	"testing"
)

// r346: drivePage final-URL sanity must fail closed. Before, an
// unparseable final URL skipped the scheme switch entirely and an
// http/https final URL was never re-checked against the SSRF
// guard, so content from a private/credentialed landing could be
// reported if interception missed it.
func TestBrowserFinalURL346Refuses(t *testing.T) {
	guard := newBrowserGuard(nil)
	for _, raw := range []string{
		"http://[::1",                        // unparseable: was fail-open
		"https://example.com/\x7f",           // control char: unparseable
		"http://127.0.0.1/admin",             // loopback final host
		"https://10.0.0.5/",                  // private final host
		"https://user:secret@93.184.216.34/", // embedded credentials
		"https:///no-host",                   // no host
		"file:///etc/passwd",                 // disallowed scheme (as today)
		"chrome://settings",                  // disallowed scheme (as today)
		"",                                   // empty
	} {
		err := checkBrowserFinalURL346(context.Background(), guard, raw)
		if err == nil {
			t.Errorf("final URL %q accepted, want refusal", raw)
			continue
		}
		if strings.Contains(err.Error(), "secret") {
			t.Errorf("final URL %q refusal echoes credential: %v", raw, err)
		}
	}
}

func TestBrowserFinalURL346AllowsInnocent(t *testing.T) {
	guard := newBrowserGuard(nil)
	for _, raw := range []string{
		"https://93.184.216.34/page?x=1",
		"http://93.184.216.34/",
		"data:text/html,<title>hi</title>",
		"about:blank",
	} {
		if err := checkBrowserFinalURL346(context.Background(), guard, raw); err != nil {
			t.Errorf("innocent final URL %q refused: %v", raw, err)
		}
	}
}
