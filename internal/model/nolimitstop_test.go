package model

import (
	"net/http"
	"testing"
	"time"
)

// Irfan 2027-01-01: no provider limit stop anywhere — try every
// alternative (key/model/provider) first; stop only when repeated
// failure leaves no alternative.
func TestBillingRotatesCredential(t *testing.T) {
	if !isRotatingStatus(http.StatusPaymentRequired) {
		t.Error("402 must rotate to the next key (another key may have balance)")
	}
}

func TestNextAlternativeTriesBenchedUntried(t *testing.T) {
	now := time.Now()
	c := NewFailoverChain([]string{"deepseek", "openai", "ollama"}, fakeChainProvider)
	c.now = func() time.Time { return now }
	c.MarkFailed("deepseek", FailoverBilling)
	c.MarkFailed("openai", FailoverRateLimit)
	c.MarkFailed("ollama", FailoverRateLimit)
	// deepseek tried this turn; openai/ollama benched but untried:
	// an alternative exists, so the turn must not stop on the bench.
	next, ok := c.NextAlternative(map[string]bool{"deepseek": true})
	if !ok || next != "openai" {
		t.Errorf("NextAlternative = %q,%v, want openai,true (benched but untried)", next, ok)
	}
	if _, ok := c.NextAlternative(map[string]bool{"deepseek": true, "openai": true, "ollama": true}); ok {
		t.Error("NextAlternative all attempted: want none (no alternative left)")
	}
}

func TestFreePoolDefaultTriesAllModels(t *testing.T) {
	p, err := newFreePoolProvider(ProviderConfig{Name: "openrouter", APIKey: "k"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if p.maxAttempts != 0 {
		t.Errorf("default maxAttempts = %d, want 0 (all ranked models are alternatives)", p.maxAttempts)
	}
}
