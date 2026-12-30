package config

import (
	"fmt"
	"os"
	"strings"
)

// LoadForAgent applies the same session-only OpenRouter opt-in as the Windows
// host. The config editor uses Load, so running it cannot save this override.
func LoadForAgent(path string) (*Config, error) {
	cfg, err := Load(path)
	if err != nil {
		return nil, err
	}
	switch strings.TrimSpace(os.Getenv("ORION_FREE_POOL")) {
	case "", "0":
		// ActiveProvider prefers the provider entry to the global model.
		// Keep a model typed into the local Ollama prompt session-only.
		if model := strings.TrimSpace(os.Getenv("ORION_MODEL")); model != "" &&
			strings.EqualFold(cfg.DefaultProvider, "ollama") {
			key, _ := cfg.canonicalProviderKey("ollama")
			p := cfg.Providers[key]
			p.Model = model
			cfg.Providers[key] = p
		}
		return cfg, nil
	case "1":
	default:
		return nil, fmt.Errorf("ORION_FREE_POOL must be 0 or 1")
	}
	if !strings.EqualFold(cfg.DefaultProvider, "openrouter") ||
		strings.TrimSpace(os.Getenv("ORION_MODEL")) != "" || len(cfg.FallbackProviders) != 0 {
		return nil, fmt.Errorf("ORION_FREE_POOL requires OpenRouter without ORION_MODEL or fallback providers")
	}
	key, ok := cfg.canonicalProviderKey("openrouter")
	p := cfg.Providers[key]
	if !ok || strings.TrimRight(p.BaseURL, "/") != "https://openrouter.ai/api/v1" {
		return nil, fmt.Errorf("ORION_FREE_POOL requires the official OpenRouter endpoint")
	}
	var pool FreePoolConfig
	if p.FreePool != nil {
		pool = *p.FreePool
	}
	pool.Enabled = true
	p.FreePool = &pool
	if err := validateFreePool(key, "openrouter", p); err != nil {
		return nil, err
	}
	cfg.Providers[key] = p
	return cfg, nil
}
