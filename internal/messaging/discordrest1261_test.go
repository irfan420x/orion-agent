package messaging

import (
	"strings"
	"testing"
)

// discordrest1261: the REST base (ORION_DISCORD_API_BASE_URL via
// WithDiscordRESTBaseURL) is concatenated with the API path and
// carries the bot token in the Authorization header, so a spoofing
// or path-swallowing base shape must be refused at construction —
// before any request can send the token to an unnamed/wrong host
// or in cleartext. The error must echo no part of the URL (a
// userinfo secret must not ride it into the daemon log).
func TestDiscordRESTBaseURLValidation1261(t *testing.T) {
	cfg := DiscordConfig{Token: "test-token", AllowedUserIDs: []string{"1"}}
	bad := []string{
		"https://:443/api/v10",                     // empty host dials localhost
		"https://discord.com@evil.example/api/v10", // userinfo spoof
		"https://user:s3cr3t@discord.com/api/v10",  // userinfo secret
		"https://discord.com/api/v10?x=1",          // query swallows path
		"https://discord.com/api/v10?",             // bare force-query
		"https://discord.com/api/v10#frag",         // fragment swallows path
		"https://discord.com/api/v10#",             // bare fragment
		"ftp://discord.com/api/v10",                // non-http(s) scheme
		"discord.com/api/v10",                      // no scheme/host
		"http://discord.com/api/v10",               // token cleartext
		"http://192.168.1.5:8080/api/v10",          // token cleartext LAN
		"https://discord.com:99999/api/v10",        // port out of range
		"https://discord.com:0/api/v10",            // port zero
	}
	for _, base := range bad {
		gw, err := NewDiscordGateway(cfg, WithDiscordRESTBaseURL(base))
		if err == nil {
			t.Errorf("base %q: accepted (restBaseURL=%q), want refusal", base, gw.restBaseURL)
			continue
		}
		if strings.Contains(err.Error(), "s3cr3t") || strings.Contains(err.Error(), "evil.example") {
			t.Errorf("base %q: error echoes URL part: %v", base, err)
		}
	}
	good := []string{
		"", // default
		"https://discord.com/api/v10",
		"https://discord.com/api/v10/",
		"http://127.0.0.1:8080/api/v10", // httptest / staging
		"http://localhost:8080/api/v10",
		"http://[::1]:8080/api/v10",
	}
	for _, base := range good {
		if _, err := NewDiscordGateway(cfg, WithDiscordRESTBaseURL(base)); err != nil {
			t.Errorf("base %q: refused (%v), want accepted", base, err)
		}
	}
}
