// M-H4: free_pool config block — parse, validate, round-trip.
package config

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func loadFreePoolConfig(t *testing.T, body string) (*Config, error) {
	t.Helper()
	for _, env := range []string{"ORION_PROVIDER", "ORION_API_KEY", "ORION_MODEL", "ORION_PRICE_REFRESH"} {
		t.Setenv(env, "")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	full := `{"data_dir":` + strconv.Quote(dir) + `,` + body + `}`
	if err := os.WriteFile(path, []byte(full), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	return Load(path)
}

func TestFreePoolConfigParsesAndValidates(t *testing.T) {
	t.Run("agent session", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "config.json")
		t.Run("local model", func(t *testing.T) {
			t.Setenv("ORION_PROVIDER", "ollama")
			t.Setenv("ORION_MODEL", "local:custom")
			t.Setenv("ORION_FREE_POOL", "0")
			cfg, err := LoadForAgent(path)
			if err != nil {
				t.Fatal(err)
			}
			active, err := cfg.ActiveProvider()
			if err != nil || active.Model != "local:custom" {
				t.Fatal("lost Ollama selection")
			}
		})
		t.Setenv("ORION_PROVIDER", "openrouter")
		t.Setenv("ORION_API_KEY", "offline-test-key")
		t.Setenv("ORION_MODEL", "")
		t.Setenv("ORION_FREE_POOL", "1")
		cfg, err := LoadForAgent(path)
		if err != nil {
			t.Fatal(err)
		}
		active, err := cfg.ActiveProvider()
		if err != nil || active.FreePool == nil || !active.FreePool.Enabled {
			t.Fatal("free pool not enabled")
		}
		plain, err := Load(path)
		if err != nil || plain.Providers["openrouter"].FreePool != nil {
			t.Fatal("session override reached config editor")
		}
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatal("wrote session settings")
		}
		for _, body := range []string{
			`{"providers":{"openrouter":{"base_url":"https://example.invalid/api"}}}`,
			`{"fallback_providers":["ollama"]}`,
		} {
			if err := os.WriteFile(path, []byte(body), 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := LoadForAgent(path); err == nil {
				t.Fatal("accepted incompatible config")
			}
		}
		if err := os.WriteFile(path, []byte("{}"), 0600); err != nil {
			t.Fatal(err)
		}
		for k, value := range map[string]string{"ORION_PROVIDER": "ollama", "ORION_MODEL": "paid", "ORION_FREE_POOL": "maybe", "ORION_API_KEY": ""} {
			t.Run(k, func(t *testing.T) {
				t.Setenv(k, value)
				if _, err := LoadForAgent(path); err == nil {
					t.Fatal("expected rejection")
				}
			})
		}
	})
	cfg, err := loadFreePoolConfig(t, `"default_provider":"openrouter","providers":{"openrouter":{"api_key":"test-fake-key","model":"meta/muse-ember-1.1:free","free_pool":{"enabled":true,"max_attempts":3,"refresh_seconds":300,"cooldown_seconds":120,"require_tools":false}}}`)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	entry := cfg.Providers["openrouter"]
	if entry.FreePool == nil || !entry.FreePool.Enabled || entry.FreePool.MaxAttempts != 3 ||
		entry.FreePool.RefreshSeconds != 300 || entry.FreePool.CooldownSeconds != 120 ||
		entry.FreePool.RequireTools == nil || *entry.FreePool.RequireTools {
		t.Errorf("free_pool = %+v, want enabled/3/300/120/require_tools=false", entry.FreePool)
	}
	// Default off: entries without the block carry nil.
	if cfg.Providers["deepseek"].FreePool != nil {
		t.Errorf("deepseek free_pool = %+v, want nil (default off)", cfg.Providers["deepseek"].FreePool)
	}
}

func TestFreePoolConfigRejectsBadBlocks(t *testing.T) {
	cases := []struct {
		name string
		body string
		want string
	}{
		{"non-openrouter", `"providers":{"deepseek":{"api_key":"k","free_pool":{"enabled":true}}}`, "only supported on the openrouter"},
		{"no key", `"providers":{"openrouter":{"free_pool":{"enabled":true}}}`, "requires an API key"},
		{"attempts too high", `"providers":{"openrouter":{"api_key":"k","free_pool":{"enabled":true,"max_attempts":99}}}`, "max_attempts"},
		{"refresh too low", `"providers":{"openrouter":{"api_key":"k","free_pool":{"enabled":true,"refresh_seconds":10}}}`, "refresh_seconds"},
		{"cooldown too low", `"providers":{"openrouter":{"api_key":"k","free_pool":{"enabled":true,"cooldown_seconds":1}}}`, "cooldown_seconds"},
		{"bounds checked while disabled", `"providers":{"openrouter":{"api_key":"k","free_pool":{"enabled":false,"max_attempts":99}}}`, "max_attempts"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := loadFreePoolConfig(t, `"default_provider":"ollama",`+tc.body)
			if err == nil {
				t.Fatalf("Load succeeded, want error containing %q", tc.want)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %v, want containing %q", err, tc.want)
			}
		})
	}
}

// Save round-trip: an enabled block survives; absent blocks stay
// absent (no "free_pool":{} noise on every provider).
func TestFreePoolConfigSaveRoundTrip(t *testing.T) {
	cfg, err := loadFreePoolConfig(t, `"default_provider":"openrouter","providers":{"openrouter":{"api_key":"test-fake-key","free_pool":{"enabled":true,"max_attempts":2}}}`)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	path := filepath.Join(t.TempDir(), "config.json")
	if err := cfg.Save(path); err != nil {
		t.Fatalf("Save: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read saved: %v", err)
	}
	if strings.Count(string(raw), `"free_pool"`) != 1 {
		t.Errorf("saved config has %d free_pool blocks, want exactly 1:\n%s", strings.Count(string(raw), `"free_pool"`), raw)
	}
	reloaded, err := Load(path)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	fp := reloaded.Providers["openrouter"].FreePool
	if fp == nil || !fp.Enabled || fp.MaxAttempts != 2 {
		t.Errorf("reloaded free_pool = %+v, want enabled max_attempts=2", fp)
	}
}
