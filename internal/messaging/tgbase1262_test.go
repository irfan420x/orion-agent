package messaging

import (
	"strings"
	"testing"
)

// tgbase1262: the Telegram base URL (ORION_TELEGRAM_BASE_URL via
// SetDefaultBaseURL, or WithBaseURL) was concatenated verbatim as
// base + "/bot<token>/<method>" with zero validation, so a query or
// fragment swallowed the token-bearing path, userinfo spoofed the
// host and echoed its password in transport errors (redact scrubs
// only the token), an empty hostname dialled localhost, and plain
// http to a remote host sent the token in cleartext. Construction
// must refuse those shapes, echoing no part of the URL.
func TestTelegramBaseURLRefused1262(t *testing.T) {
	refuse := []string{
		"https://api.telegram.org?x=1",
		"https://api.telegram.org?",
		"https://api.telegram.org?api_key=QUERYSECRET1262",
		"https://api.telegram.org#frag",
		"https://api.telegram.org#",
		"https://user:USERSECRET1262@api.telegram.org",
		"https://api.telegram.org@evil.example.invalid",
		"https://:443",
		"https://",
		"ftp://api.telegram.org",
		"api.telegram.org",
		"//api.telegram.org",
		"https://api.telegram.org/a b",
		"https://api .telegram.org",
		"https://api.telegram.org:0",
		"https://api.telegram.org:65536",
		"https://api.telegram.org:99999",
		"http://api.telegram.org",
		"http://192.168.1.10:8081",
	}
	for _, base := range refuse {
		g, err := NewTelegramGateway(testToken, WithBaseURL(base))
		if err == nil {
			t.Errorf("base %q: gateway constructed (baseURL=%q), want refusal", base, g.baseURL)
			continue
		}
		for _, secret := range []string{"QUERYSECRET1262", "USERSECRET1262", testToken} {
			if strings.Contains(err.Error(), secret) {
				t.Errorf("base %q: error echoes secret: %v", base, err)
			}
		}
	}
}

func TestTelegramBaseURLAccepted1262(t *testing.T) {
	accept := []string{
		"https://api.telegram.org",
		"https://api.telegram.org/",
		"https://proxy.example.invalid/bot-api",
		"https://proxy.example.invalid/a%23b",
		"http://127.0.0.1:8081",
		"http://localhost:8081",
		"http://[::1]:8081",
	}
	for _, base := range accept {
		g, err := NewTelegramGateway(testToken, WithBaseURL(base))
		if err != nil {
			t.Errorf("base %q: refused: %v", base, err)
			continue
		}
		if g == nil || g.baseURL == "" {
			t.Errorf("base %q: empty gateway baseURL", base)
		}
	}
}

// The env path (ORION_TELEGRAM_BASE_URL -> SetDefaultBaseURL -> gateway
// with no WithBaseURL) must be refused at construction too, not just
// the explicit option.
func TestTelegramDefaultBaseURLRefused1262(t *testing.T) {
	old := DefaultBaseURLValue()
	defer SetDefaultBaseURL(old)
	SetDefaultBaseURL("https://api.telegram.org?x=1")
	if _, err := NewTelegramGateway(testToken); err == nil {
		t.Fatal("query default base URL: gateway constructed, want refusal")
	}
	SetDefaultBaseURL("https://api.telegram.org")
	if _, err := NewTelegramGateway(testToken); err != nil {
		t.Fatalf("default base URL refused: %v", err)
	}
}
