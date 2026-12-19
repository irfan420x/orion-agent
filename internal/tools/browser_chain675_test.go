package tools

import (
	"strings"
	"testing"
)

// r675: scrubErrURLs674 must scrub any-case schemes; engine
// errors may embed HTTPS://host/cb?code=SECRET verbatim.
func TestChain675ScrubAnyCaseScheme(t *testing.T) {
	for _, in := range []string{
		"navigate failed: HTTPS://id.example/cb?code=SECRET675 done",
		"navigate failed: Https://id.example/cb?code=SECRET675 done",
		"navigate failed: HTTP://user:pw675@id.example/cb#frag675 done",
	} {
		out := scrubErrURLs674(in)
		for _, secret := range []string{"SECRET675", "pw675", "frag675"} {
			if strings.Contains(out, secret) {
				t.Errorf("secret %q leaked: %q -> %q", secret, in, out)
			}
		}
		if !strings.Contains(out, "id.example/cb") {
			t.Errorf("host/path lost: %q -> %q", in, out)
		}
	}
	// Innocents byte-identical, incl. scheme-like prose.
	for _, in := range []string{
		"plain error, no url",
		"see https://example.com/docs for help",
		"the http protocol and httpsx://not-a-url stay",
	} {
		if out := scrubErrURLs674(in); out != in {
			t.Errorf("innocent changed: %q -> %q", in, out)
		}
	}
}
