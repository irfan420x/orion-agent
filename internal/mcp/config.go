package mcp

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unicode"
)

// Config is the parsed <DataDir>/mcp.json. The only search path is
// the user data dir (see the package doc); there is no cwd, repo,
// or environment fallback.
type Config struct {
	// MCPServers maps server name to its launch config.
	MCPServers map[string]ServerConfig `json:"mcpServers"`
}

// ServerConfig is one MCP server's launch config.
type ServerConfig struct {
	// Command is the server executable: an absolute path, or a
	// bare name resolved through PATH. A relative path with a
	// separator is refused (see resolveServerCommand).
	Command string `json:"command"`
	// Args are the command-line arguments, verbatim.
	Args []string `json:"args"`
	// Env holds extra environment variables for the server child.
	// They are the operator's explicit choice (see the package
	// doc) and overlay the scrubbed process environment.
	Env map[string]string `json:"env"`
	// Sandbox confines the server to the Orion sandbox (the same
	// namespace/chroot + seccomp confinement shell_exec uses):
	// the server can only see /usr (read-only) and the sandbox
	// work dir, and can never read the agent's config, keys, or
	// home directory. It defaults to ON (nil means sandboxed):
	// a server that needs host access — a filesystem server over
	// the operator's real directories, a binary installed
	// outside /usr — must opt out explicitly with
	// "sandbox": false, and an opted-out server is FULLY TRUSTED
	// code, equivalent to a hook: it runs as the daemon uid with
	// full filesystem access and can read the agent's config.
	// Opting out is logged loudly at startup.
	Sandbox *bool `json:"sandbox,omitempty"`
}

// sandboxEnabled reports whether this server runs confined. The
// default is confined (a nil Sandbox pointer means "sandboxed");
// only an explicit "sandbox": false opts out.
func (s ServerConfig) sandboxEnabled() bool {
	return s.Sandbox == nil || *s.Sandbox
}

// maxConfigBytes caps mcp.json: a config file is small, and an
// unbounded file is either a mistake or an attempt to smuggle data
// past review.
const maxConfigBytes = 1024 * 1024 // 1 MiB

// Bounded state-file read (statecap14 r262): the 1MiB cap used to
// be checked only after a plain os.ReadFile had loaded the whole
// file, and a FIFO at the mcp.json path blocked startup forever.
// O_NONBLOCK open, regular file only, cap+1 read, refuse over-cap
// (never truncate). Symlink-to-regular preserved (follow variant,
// statecap3/6/7 policy; local helper until internal/statefile
// promotes).
func readMCPConfigBounded(path string) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("mcp config %q is not a regular file; refusing to load", path)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxConfigBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxConfigBytes {
		return nil, fmt.Errorf("mcp: config %q is over the %d byte cap", path, maxConfigBytes)
	}
	return data, nil
}

// LoadConfig reads <dataDir>/mcp.json. A missing file means "no MCP
// servers configured" (an empty Config, nil error) — MCP is
// optional, and its absence must never fail startup. An empty
// dataDir is the same. A present but malformed file is an error the
// caller logs; no servers start from a file that cannot be parsed.
func LoadConfig(dataDir string) (*Config, error) {
	cfg := &Config{MCPServers: map[string]ServerConfig{}}
	if strings.TrimSpace(dataDir) == "" {
		return cfg, nil
	}
	path := filepath.Join(dataDir, "mcp.json")
	data, err := readMCPConfigBounded(path)
	if err != nil {
		if os.IsNotExist(err) {
			return cfg, nil
		}
		return nil, fmt.Errorf("mcp: read config %q: %w", path, err)
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return cfg, nil
	}
	if err := json.Unmarshal(data, cfg); err != nil {
		return nil, fmt.Errorf("mcp: parse config %q: %w", path, err)
	}
	if cfg.MCPServers == nil {
		cfg.MCPServers = map[string]ServerConfig{}
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return cfg, nil
}

// Validate checks every configured server: the name must match
// namePattern, the command must be non-empty (and, when it carries
// a path separator, absolute), and no string handed to exec —
// command, args, env keys or values — may carry a NUL, nor may an
// env key carry '=' or whitespace/control (exec would reject the
// NULs later with a confusing unnamed error, and a padded env key
// is accepted by execve but unreadable as a normal variable, so
// the entry would silently do nothing; fail here with the server
// named). PATH resolution of bare names happens at Start, not
// here, so a server installed after config load still starts.
func (c *Config) Validate() error {
	if c == nil {
		return errors.New("mcp: config is nil")
	}
	for name, srv := range c.MCPServers {
		if !namePattern.MatchString(name) {
			return fmt.Errorf("mcp: invalid server name %q (want letters, digits, _ or -)", name)
		}
		if err := srv.Validate(); err != nil {
			return fmt.Errorf("mcp: server %q: %w", name, err)
		}
	}
	return nil
}

// Validate checks one server's launch config.
func (s ServerConfig) Validate() error {
	if strings.TrimSpace(s.Command) == "" {
		return errors.New("command must not be empty")
	}
	if strings.ContainsRune(s.Command, '\x00') {
		return errors.New("command contains NUL")
	}
	if strings.ContainsRune(s.Command, os.PathSeparator) && !filepath.IsAbs(s.Command) {
		return fmt.Errorf("command %q is a relative path; use an absolute path or a bare command name", s.Command)
	}
	for i, arg := range s.Args {
		if strings.ContainsRune(arg, '\x00') {
			return fmt.Errorf("arg %d contains NUL", i)
		}
	}
	for k, v := range s.Env {
		if strings.TrimSpace(k) == "" {
			return errors.New("env key must not be empty")
		}
		if strings.ContainsAny(k, "=\x00") {
			return fmt.Errorf("env key %q contains '=' or NUL", k)
		}
		for _, r := range k {
			if unicode.IsSpace(r) || unicode.IsControl(r) {
				return fmt.Errorf("env key %q contains whitespace or control characters", k)
			}
		}
		if strings.ContainsRune(v, '\x00') {
			return fmt.Errorf("env value for key %q contains NUL", k)
		}
	}
	return nil
}
