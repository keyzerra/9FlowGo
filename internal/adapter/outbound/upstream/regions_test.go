package upstream

import (
	"testing"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

func TestResolveURLRegions(t *testing.T) {
	p := catalog.Provider{ID: "xiaomi-tokenplan", Regions: map[string]string{"sgp": "https://sgp.example/v1", "cn": "https://cn.example/v1/"}, DefaultRegion: "sgp"}
	u, err := resolveURL(port.UpstreamCall{Provider: p})
	if err != nil || u != "https://sgp.example/v1/chat/completions" {
		t.Fatalf("default region: %q %v", u, err)
	}
	u, _ = resolveURL(port.UpstreamCall{Provider: p, Options: map[string]string{"region": "cn"}})
	if u != "https://cn.example/v1/chat/completions" {
		t.Fatalf("chosen region: %q", u)
	}
	if _, err := resolveURL(port.UpstreamCall{Provider: p, Options: map[string]string{"region": "mars"}}); err == nil {
		t.Fatal("unknown region is a config error")
	}
}

func TestResolveURLKimiKeys(t *testing.T) {
	p := catalog.Provider{ID: "kimi", Format: shared.FormatOpenAI, BaseURL: "https://code.example/v1/chat/completions"}
	if u, _ := resolveURL(port.UpstreamCall{Provider: p, Secret: "sk-kimi-abc"}); u != p.BaseURL {
		t.Fatalf("Kimi Code key keeps the coding API: %q", u)
	}
	if u, _ := resolveURL(port.UpstreamCall{Provider: p, Secret: "sk-platform"}); u != kimiPlatformURL {
		t.Fatalf("platform key goes to Moonshot: %q", u)
	}
	p.Format = shared.FormatClaude
	if u, _ := resolveURL(port.UpstreamCall{Provider: p, Secret: "sk-platform"}); u != "https://api.moonshot.ai/anthropic/v1/messages" {
		t.Fatalf("platform key, Claude transport: %q", u)
	}
}

func TestResolveURLRegionClaudeTransport(t *testing.T) {
	p := catalog.Provider{ID: "xiaomi-tokenplan", Format: shared.FormatClaude, Regions: map[string]string{"sgp": "https://sgp.example/v1"}, DefaultRegion: "sgp"}
	if u, _ := resolveURL(port.UpstreamCall{Provider: p}); u != "https://sgp.example/anthropic/v1/messages" {
		t.Fatalf("claude transport of a region provider: %q", u)
	}
}
