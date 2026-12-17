package tools

// execenv r254: env-residual exact legs (SSL_CERT_* r236,
// DBUS_SESSION_BUS_ADDRESS r245, FONTCONFIG_* r251) are right for
// model-driven shell/code children but broke the documented
// browser/desktop-helper/launch contracts that need the daemon's
// own session values. scrubEnvKeeping bypasses only the exact-name
// leg for listed names at those sites; the plain scrubEnv used by
// shell/code/TTS/hooks must keep dropping all five, and a
// secret-shaped value under a kept name must still drop.

import (
	"strings"
	"testing"
)

func TestExecEnv254ShellScrubStillDropsNeededVars(t *testing.T) {
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path=/run/user/1000/bus")
	t.Setenv("SSL_CERT_FILE", "/etc/ssl/certs/ca-certificates.crt")
	t.Setenv("SSL_CERT_DIR", "/etc/ssl/certs")
	t.Setenv("FONTCONFIG_FILE", "/etc/fonts/fonts.conf")
	t.Setenv("FONTCONFIG_PATH", "/etc/fonts")
	// Innocents stay byte-identical.
	t.Setenv("ENV", "/home/fakeuser/.shrc")
	t.Setenv("DBUS_SESSION_BUS_ADDRESS_EXTRA", "unix:path=/tmp/extra-bus")

	joined := strings.Join(scrubEnv(), "\n")
	for _, gone := range []string{
		"DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/1000/bus",
		"SSL_CERT_FILE=",
		"SSL_CERT_DIR=",
		"FONTCONFIG_FILE=",
		"FONTCONFIG_PATH=",
	} {
		if strings.Contains(joined, gone) {
			t.Errorf("scrubEnv kept %q; shell leg reopened", gone)
		}
	}
	for _, keep := range []string{
		"ENV=/home/fakeuser/.shrc",
		"DBUS_SESSION_BUS_ADDRESS_EXTRA=unix:path=/tmp/extra-bus",
	} {
		if !strings.Contains(joined, keep) {
			t.Errorf("scrubEnv dropped innocent %q", keep)
		}
	}
}

func TestExecEnv254BrowserKeepsNeededVars(t *testing.T) {
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path=/run/user/1000/bus,guid=0123456789abcdef0123456789abcdef")
	t.Setenv("SSL_CERT_FILE", "/etc/ssl/certs/ca-certificates.crt")
	t.Setenv("SSL_CERT_DIR", "/etc/ssl/certs")
	t.Setenv("FONTCONFIG_FILE", "/etc/fonts/fonts.conf")
	t.Setenv("FONTCONFIG_PATH", "/etc/fonts")

	joined := strings.Join(browserChildEnv(), "\n")
	for _, keep := range []string{
		"DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/1000/bus",
		"SSL_CERT_FILE=/etc/ssl/certs/ca-certificates.crt",
		"SSL_CERT_DIR=/etc/ssl/certs",
		"FONTCONFIG_FILE=/etc/fonts/fonts.conf",
		"FONTCONFIG_PATH=/etc/fonts",
	} {
		if !strings.Contains(joined, keep) {
			t.Errorf("browserChildEnv dropped needed %q", keep)
		}
	}
}

func TestExecEnv254KeptNameSecretValueStillDrops(t *testing.T) {
	// Fake secret shape under a kept name: the value legs must
	// still apply even though the exact-name leg is bypassed.
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path=/tmp/bus,note=sk-FAKEFAKEFAKEFAKE")
	t.Setenv("SSL_CERT_FILE", "/etc/ssl/sk-FAKEFAKEFAKEFAKE.pem")

	joined := strings.Join(browserChildEnv(), "\n")
	if strings.Contains(joined, "sk-FAKEFAKEFAKEFAKE") {
		t.Errorf("browserChildEnv kept secret-shaped value under kept name")
	}
	if strings.Contains(joined, "DBUS_SESSION_BUS_ADDRESS=") {
		t.Errorf("browserChildEnv kept DBUS_SESSION_BUS_ADDRESS with secret-shaped value")
	}
}
