package permissions

import (
	"strings"
	"testing"
)

// r682: the approval card names the verify leg like every leg.
func TestChainVerify682Gate(t *testing.T) {
	args := `{"action":"chain","expect_origin":"https://www.spotify.com","steps":[{"click_text":"Cancel Premium"},{"assert_text":"Spotify Free"}]}`
	s := browserSummary(args)
	for _, want := range []string{"https://www.spotify.com", `"Cancel Premium"`, "verify", `"Spotify Free"`} {
		if !strings.Contains(s, want) {
			t.Errorf("summary missing %q: %s", want, s)
		}
	}
}
