package mcp

import (
	"strings"
	"testing"
)

// mcpnul622: Validate exists to fail here, with the server named,
// instead of letting exec reject the launch later with a generic
// error (its own comment for env keys). That must cover every
// string handed to exec — command, args, env values — not only
// env keys; and an env key carrying whitespace/control is
// accepted by execve but unreadable as a normal variable, so the
// operator's entry would silently do nothing.
func TestMCPNul622ValidateRejectsExecRejectedStrings(t *testing.T) {
	bad := []struct {
		name string
		cfg  ServerConfig
		want string // substring naming the offending field/key
	}{
		{"command NUL", ServerConfig{Command: "/bin/tr\x00ue"}, "command"},
		{"arg NUL", ServerConfig{Command: "/bin/true", Args: []string{"ok", "a\x00b"}}, "arg 1"},
		{"env value NUL", ServerConfig{Command: "/bin/true", Env: map[string]string{"TOKEN": "a\x00b"}}, "TOKEN"},
		{"env key leading space", ServerConfig{Command: "/bin/true", Env: map[string]string{" TOKEN": "x"}}, "env key"},
		{"env key inner space", ServerConfig{Command: "/bin/true", Env: map[string]string{"TO KEN": "x"}}, "env key"},
		{"env key newline", ServerConfig{Command: "/bin/true", Env: map[string]string{"TOKEN\n": "x"}}, "env key"},
	}
	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.cfg.Validate()
			if err == nil {
				t.Fatalf("Validate accepted %s; want rejection", tc.name)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %q does not name %q", err, tc.want)
			}
		})
	}
}

func TestMCPNul622ValidateKeepsValidConfigs(t *testing.T) {
	good := []ServerConfig{
		{Command: "/bin/true"},
		{Command: "true", Args: []string{"--flag=value with spaces", ""}},
		{Command: "/opt/my server/run", Args: []string{"a=b"}},
		{Command: "/bin/true", Env: map[string]string{"TOKEN": "a=b c", "EMPTY": "", "A1_B": "x"}},
	}
	for i, cfg := range good {
		if err := cfg.Validate(); err != nil {
			t.Errorf("valid config %d rejected: %v", i, err)
		}
	}
}
