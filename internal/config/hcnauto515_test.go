package config

import (
	"strings"
	"testing"
)

// hcnauto515 (Atlas e5cb7307): a custom provider with an explicit
// base_url is a server-side aggregator (HCN) — custom/auto must
// resolve like or-free/auto and openrouter/auto, so the Telegram
// /model picker button for the configured model stops failing.
func TestResolveRouteCustomAutoWithBaseURL515(t *testing.T) {
	cfg := loadMergedConfig(t, `"default_provider":"custom","providers":{"custom":{"base_url":"https://hcn.example.invalid/v1","model":"auto"}}`)
	for _, route := range []string{"custom/auto", "CUSTOM/AUTO", " custom/auto "} {
		provider, modelName, err := cfg.ResolveRoute(route)
		if err != nil {
			t.Fatalf("ResolveRoute(%q): %v", route, err)
		}
		if provider != "custom" || modelName != "auto" {
			t.Errorf("ResolveRoute(%q) = %q/%q, want custom/auto", route, provider, modelName)
		}
	}
	// Bare auto follows the configured custom aggregator when it
	// is the default provider running model auto.
	provider, modelName, err := cfg.ResolveRoute("auto")
	if err != nil || provider != "custom" || modelName != "auto" {
		t.Errorf("ResolveRoute(auto) = %q/%q, %v; want custom/auto", provider, modelName, err)
	}
	if explain := cfg.AutoRouteExplanation(); !strings.Contains(explain, "custom/auto") {
		t.Errorf("AutoRouteExplanation() = %q, want it to name custom/auto", explain)
	}
	// Bare provider form still resolves the configured model.
	provider, modelName, err = cfg.ResolveRoute("custom")
	if err != nil || provider != "custom" || modelName != "auto" {
		t.Errorf("ResolveRoute(custom) = %q/%q, %v; want custom/auto", provider, modelName, err)
	}
}

func TestResolveRouteCustomAutoGuards515(t *testing.T) {
	// Custom in the fallback chain (not default) still accepts
	// the explicit form; bare auto keeps or-free precedence.
	cfg := loadMergedConfig(t, `"default_provider":"or-free","fallback_providers":["custom"],"providers":{"custom":{"base_url":"https://hcn.example.invalid/v1","model":"auto"}}`)
	provider, modelName, err := cfg.ResolveRoute("custom/auto")
	if err != nil || provider != "custom" || modelName != "auto" {
		t.Errorf("ResolveRoute(custom/auto) = %q/%q, %v; want custom/auto", provider, modelName, err)
	}
	provider, modelName, err = cfg.ResolveRoute("auto")
	if err != nil || provider != "or-free" || modelName != "or-free" {
		t.Errorf("ResolveRoute(auto) = %q/%q, %v; want or-free/or-free precedence", provider, modelName, err)
	}
	// A custom entry without an explicit base_url (unvalidated
	// config) must not invent an aggregator endpoint.
	bare := &Config{
		DefaultProvider: "custom",
		Providers: map[string]ProviderConfig{
			"custom": {Name: "custom", Model: "auto"},
		},
	}
	if _, _, err := bare.ResolveRoute("custom/auto"); err == nil ||
		!strings.Contains(err.Error(), "base_url") {
		t.Errorf("ResolveRoute(custom/auto) without base_url err = %v, want base_url error", err)
	}
	// Non-aggregator providers still refuse auto.
	cfg2 := loadMergedConfig(t, `"default_provider":"ollama"`)
	if _, _, err := cfg2.ResolveRoute("deepseek/auto"); err == nil {
		t.Error("ResolveRoute(deepseek/auto): expected error, got nil")
	}
	if _, _, err := cfg2.ResolveRoute("custom/auto"); err == nil {
		t.Error("ResolveRoute(custom/auto) unconfigured: expected error, got nil")
	}
}
