package domain_test

import (
	"errors"
	"testing"
	"time"

	"github.com/keyzerra/9FlowGo/internal/domain/access"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/combo"
	"github.com/keyzerra/9FlowGo/internal/domain/connection"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
	"github.com/keyzerra/9FlowGo/internal/domain/usage"
)

func TestConnectionCoolDownAndRecover(t *testing.T) {
	now := time.Now()
	c, err := connection.New("id1", "openai", "main", connection.AuthAPIKey, 0, "sk-abcdefghijkl", now)
	if err != nil {
		t.Fatal(err)
	}
	c.CoolDown("gpt-4o", now.Add(time.Minute), 2, 429, "rate limit", now)
	c.CoolDown("o3", now.Add(time.Hour), 2, 429, "rate limit", now)
	if !c.IsLockedFor("gpt-4o", now) || c.IsLockedFor("gpt-5", now) {
		t.Fatal("lock must be per model")
	}
	c.MarkSuccess("gpt-4o", now)
	if c.IsLockedFor("gpt-4o", now) {
		t.Fatal("succeeded model must be unlocked")
	}
	if c.Status != connection.StatusUnavailable || c.BackoffLevel != 2 {
		t.Fatal("error state stays while another lock is active")
	}
	c.MarkSuccess("o3", now)
	if c.Status != connection.StatusActive || c.BackoffLevel != 0 || c.LastError != "" {
		t.Fatalf("expected full reset, got %+v", c)
	}
	if c.MaskedSecret() != "sk-...ijkl" {
		t.Fatalf("mask: %s", c.MaskedSecret())
	}
}

func TestConnectionAccountWideLock(t *testing.T) {
	now := time.Now()
	c, _ := connection.New("id", "p", "", connection.AuthAPIKey, 1, "key-123456789", now)
	c.CoolDown("", now.Add(time.Minute), 0, 402, "billing", now)
	if !c.IsLockedFor("anything", now) {
		t.Fatal("account-wide lock must block all models")
	}
}

func TestParseModelString(t *testing.T) {
	ref, bare := catalog.ParseModelString("openrouter/meta/llama-3")
	if bare || ref.Provider != "openrouter" || ref.Model != "meta/llama-3" {
		t.Fatalf("got %+v %v", ref, bare)
	}
	if _, bare := catalog.ParseModelString("fast"); !bare {
		t.Fatal("bare name expected")
	}
	if _, bare := catalog.ParseModelString("/x"); !bare {
		t.Fatal("leading slash is not provider/model")
	}
}

func TestProviderNodeValidation(t *testing.T) {
	if _, err := catalog.NewProviderNode("1", "local", "", shared.FormatOpenAI, "file:///etc/passwd"); !errors.Is(err, shared.ErrInvalid) {
		t.Fatal("non-http scheme must be rejected")
	}
	n, err := catalog.NewProviderNode("1", "local", "", shared.FormatOpenAI, "http://127.0.0.1:8080/v1/")
	if err != nil {
		t.Fatal(err)
	}
	if p := n.ToProvider(); p.BaseURL != "http://127.0.0.1:8080/v1/chat/completions" || p.ID != "local" {
		t.Fatalf("got %+v", p)
	}
}

func TestComboInvariants(t *testing.T) {
	now := time.Now()
	if _, err := combo.New("1", "a/b", []string{"x/y"}, "", now); err == nil {
		t.Fatal("slash in name must fail")
	}
	c, err := combo.New("1", "c", []string{" a/b ", "a/b", "", "d/e"}, "", now)
	if err != nil || len(c.Models) != 3 { // repeats stay, as in 9router
		t.Fatalf("trim failed: %v %v", c, err)
	}
}

// Keys must stay byte-compatible with src/shared/utils/apiKey.js.
func TestKeyFormatCompatibleWithJS(t *testing.T) {
	f := access.KeyFormat{Secret: []byte("s3cret")}
	// CRC computed with Node: HMAC-SHA256("s3cret", "abcd1234abcd1234"+"abc123")[:8]
	if !f.Verify("sk-abcd1234abcd1234-abc123-5aeab74d") {
		t.Fatal("JS-generated key must verify")
	}
	if f.Verify("sk-abcd1234abcd1234-abc123-00000000") {
		t.Fatal("bad CRC must fail")
	}
	k, _, err := f.Generate("abcd1234abcd1234")
	if err != nil || !f.Verify(k) {
		t.Fatalf("generated key must verify: %s %v", k, err)
	}
}

func TestAPIKeyAllows(t *testing.T) {
	k := &access.APIKey{Active: true, Restricted: true, Allow: []string{"Main", "openai/gpt-4o"}}
	if !k.Allows(access.Target{Combo: "main"}) {
		t.Fatal("combo match is case-insensitive")
	}
	if !k.Allows(access.Target{Model: catalog.ModelRef{Provider: "openai", Model: "gpt-4o"}}) {
		t.Fatal("model must be allowed")
	}
	if k.Allows(access.Target{Model: catalog.ModelRef{Provider: "openai", Model: "o3"}}) {
		t.Fatal("unlisted model must be denied")
	}
	past := time.Now().Add(-time.Hour)
	k.ExpiresAt = &past
	if err := k.Usable(time.Now()); !errors.Is(err, shared.ErrUnauthorized) {
		t.Fatal("expired key must be unusable")
	}
}

func TestPricingCost(t *testing.T) {
	p := usage.Pricing{Input: 3, Output: 15}
	got := p.Cost(usage.TokenUsage{Prompt: 1_000_000, Completion: 100_000})
	if got != 4.5 {
		t.Fatalf("got %v", got)
	}
}
