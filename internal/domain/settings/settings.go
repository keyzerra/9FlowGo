// Package settings holds the gateway-wide settings singleton.
package settings

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/keyzerra/9FlowGo/internal/domain/routing"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// ProviderStrategy overrides the account strategy for one provider.
type ProviderStrategy struct {
	AccountStrategy routing.AccountStrategy `json:"fallbackStrategy,omitempty"`
	StickyLimit     int                     `json:"stickyRoundRobinLimit,omitempty"`
	// ProxyPoolID routes a no-auth provider (which has no connection to
	// carry the option) through a fixed proxy pool.
	ProxyPoolID string `json:"proxyPoolId,omitempty"`
	// RotateStrategy spreads a no-auth provider over every active proxy pool
	// ("round-robin" or "random"; "" / "none" = use ProxyPoolID).
	RotateStrategy string `json:"rotateStrategy,omitempty"`
}

// PromptPair is one example user/assistant exchange of a prompt preset.
type PromptPair struct {
	User      string `json:"user"`
	Assistant string `json:"assistant"`
}

// PromptPreset is a named custom system prompt with optional example pairs.
type PromptPreset struct {
	Name   string       `json:"name"`
	System string       `json:"system"`
	Pairs  []PromptPair `json:"pairs"`
}

// PromptConfig lists presets; Active names the one in use.
type PromptConfig struct {
	Active  string         `json:"active"`
	Presets []PromptPreset `json:"presets"`
}

// Settings is the aggregate root (single row).
type Settings struct {
	RequireAPIKey         bool                        `json:"requireApiKey"`
	AccountStrategy       routing.AccountStrategy     `json:"fallbackStrategy"`
	StickyRoundRobinLimit int                         `json:"stickyRoundRobinLimit"`
	ComboStrategy         routing.ComboStrategy       `json:"comboStrategy"`
	ComboStickyLimit      int                         `json:"comboStickyRoundRobinLimit"`
	ProviderStrategies    map[string]ProviderStrategy `json:"providerStrategies,omitempty"`

	// Global outbound proxy (used when a connection has no proxy pool).
	OutboundProxyEnabled bool   `json:"outboundProxyEnabled"`
	OutboundProxyURL     string `json:"outboundProxyUrl"`
	OutboundNoProxy      string `json:"outboundNoProxy"`

	// Token Saver.
	RTKEnabled                   bool          `json:"rtkEnabled"`
	HeadroomEnabled              bool          `json:"headroomEnabled"`
	HeadroomURL                  string        `json:"headroomUrl"`
	HeadroomCompressUserMessages bool          `json:"headroomCompressUserMessages"`
	HeadroomTimeoutMs            int           `json:"headroomTimeoutMs"`
	HeadroomCodeAware            bool          `json:"headroomCodeAware"`          // start flag --code-aware
	HeadroomKompress             *bool         `json:"headroomKompress,omitempty"` // nil = on
	CavemanEnabled               bool          `json:"cavemanEnabled"`
	CavemanLevel                 string        `json:"cavemanLevel"`
	PonytailEnabled              bool          `json:"ponytailEnabled"`
	PonytailLevel                string        `json:"ponytailLevel"`
	CustomPromptEnabled          bool          `json:"customPromptEnabled"`
	CustomPrompt                 string        `json:"customPrompt"`
	CustomPromptConfig           *PromptConfig `json:"customPromptConfig"`
	// REAAllowEnabled appends reverse-engineering guidance (lawful,
	// authorized use only) in place of Claude Code's own security paragraph.
	REAAllowEnabled bool `json:"reaAllowEnabled"`
	// Pxpipe renders bulky Claude-format text context as dense PNG images
	// (billed by pixels instead of tokens). Fail-open.
	PxpipeEnabled   bool `json:"pxpipeEnabled"`
	PxpipeMinChars  int  `json:"pxpipeMinChars"`
	PxpipeTimeoutMs int  `json:"pxpipeTimeoutMs"`

	// ProviderOverrides adds operator headers to a provider's requests.
	ProviderOverrides map[string]ProviderOverride `json:"providerOverrides,omitempty"`

	// Tunnel.
	TunnelDashboardAccess bool   `json:"tunnelDashboardAccess"`
	TunnelShortID         string `json:"tunnelShortId,omitempty"` // stable id for the opt-in tunnel registry
	// TunnelsEnabled lists the tunnels to keep up (restored at startup and
	// restarted by the watchdog), e.g. "cloudflare", "tailscale". Only names
	// of configured tunnel drivers have an effect.
	TunnelsEnabled []string `json:"tunnelsEnabled,omitempty"`
	// TunnelURLs are the last public addresses by tunnel name.
	TunnelURLs map[string]string `json:"tunnelUrls,omitempty"`

	// CCFilterNaming intercepts Claude Code naming requests (isNewTopic)
	// and returns a local response without calling the provider.
	CCFilterNaming bool `json:"ccFilterNaming"`

	// CapacityAdapter holds fallback model pools per input capability
	// (vision, pdf, audioInput, videoInput), used when no routed model can
	// take the request's media.
	CapacityAdapter map[string]CapacityPool `json:"capacityAdapter,omitempty"`

	// MITM proxy: whether it should run, where it sends requests, which
	// tools are redirected, and the encrypted sudo password for auto-start.
	MITMEnabled       bool            `json:"mitmEnabled"`
	MITMRouterBaseURL string          `json:"mitmRouterBaseUrl"`
	DNSToolEnabled    map[string]bool `json:"dnsToolEnabled,omitempty"`
	MITMCertInstalled bool            `json:"mitmCertInstalled,omitempty"`
	MITMSudoEncrypted string          `json:"mitmSudoEncrypted,omitempty"`

	// ProviderThinking forces a reasoning mode per provider when the client
	// sets none: "on", "off" or an effort level ("auto" = leave alone).
	ProviderThinking map[string]ThinkingMode `json:"providerThinking,omitempty"`

	// ClaudeAutoPing and CodexAutoPing keep the 5h quota window of the listed
	// accounts running.
	ClaudeAutoPing *AutoPing `json:"claudeAutoPing,omitempty"`
	CodexAutoPing  *AutoPing `json:"codexAutoPing,omitempty"`

	// UIExtra keeps settings only the dashboard reads (quotaVisibility, ...).
	UIExtra map[string]json.RawMessage `json:"uiExtra,omitempty"`
}

// ThinkingMode is one ProviderThinking entry.
type ThinkingMode struct {
	Mode string `json:"mode"`
}

// AutoPing selects accounts, by connection id: Connections are pinged when
// their window resets, Schedules at fixed times of day.
type AutoPing struct {
	Enabled     bool                       `json:"enabled"`
	Connections map[string]bool            `json:"connections"`
	Schedules   map[string]json.RawMessage `json:"schedules"`
}

// Public returns s without secrets, for API responses.
func (s Settings) Public() Settings {
	s.MITMSudoEncrypted = ""
	return s
}

// CapacityPool is one capability's fallback pool.
type CapacityPool struct {
	Enabled    bool     `json:"enabled"`
	RoundRobin bool     `json:"roundRobin"`
	Models     []string `json:"models"`
}

// DetailLog reports whether request details are kept for the Usage page's
// Details tab, and how many (enableObservability, observabilityMaxRecords).
func (s Settings) DetailLog() (on bool, keep int) {
	_ = json.Unmarshal(s.UIExtra["enableObservability"], &on)
	_ = json.Unmarshal(s.UIExtra["observabilityMaxRecords"], &keep)
	if keep <= 0 {
		keep = 1000
	}
	return on, keep
}

// UnmarshalJSON accepts what 9router does: a pool without "enabled" is on, and
// the old form is a bare list of models or {model} objects.
func (p *CapacityPool) UnmarshalJSON(b []byte) error {
	type plain CapacityPool
	v := plain{Enabled: true}
	if b = bytes.TrimSpace(b); len(b) > 0 && b[0] == '[' {
		var items []json.RawMessage
		if err := json.Unmarshal(b, &items); err != nil {
			return err
		}
		for _, it := range items {
			var o struct {
				Model string `json:"model"`
			}
			if json.Unmarshal(it, &o.Model) != nil {
				_ = json.Unmarshal(it, &o)
			}
			if o.Model != "" {
				v.Models = append(v.Models, o.Model)
			}
		}
	} else if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	*p = CapacityPool(v)
	return nil
}

// CapacityKeys are the capabilities a pool can be declared for.
var CapacityKeys = []string{"vision", "pdf", "audioInput", "videoInput"}

// Caveman and ponytail intensity levels.
var (
	CavemanLevels  = []string{"lite", "full", "ultra", "wenyan-lite", "wenyan", "wenyan-ultra"}
	PonytailLevels = []string{"lite", "full", "ultra"}
)

// DefaultHeadroomURL is where the headroom proxy listens unless the operator
// says otherwise: HEADROOM_URL (a proxy in another container), else local.
func DefaultHeadroomURL() string {
	if u := strings.TrimSpace(os.Getenv("HEADROOM_URL")); u != "" {
		return u
	}
	return "http://localhost:8787"
}

// Default returns the settings used on first boot.
func Default() Settings {
	return Settings{
		RequireAPIKey:         true,
		AccountStrategy:       routing.FillFirst,
		StickyRoundRobinLimit: 3,
		ComboStrategy:         routing.ComboFallback,
		ComboStickyLimit:      1,
		RTKEnabled:            true,
		HeadroomURL:           DefaultHeadroomURL(),
		HeadroomTimeoutMs:     3000,
		CavemanLevel:          "full",
		PonytailLevel:         "full",
		TunnelDashboardAccess: true,
		PxpipeMinChars:        25000,
		PxpipeTimeoutMs:       15000,
		MITMRouterBaseURL:     "http://localhost:20128",
	}
}

var shortIDRe = regexp.MustCompile(`^[a-z0-9]{1,32}$`)

func oneOf(v string, list []string) bool {
	for _, x := range list {
		if v == x {
			return true
		}
	}
	return false
}

// Validate enforces invariants.
// ProviderOverride is per-provider request customization.
type ProviderOverride struct {
	Headers map[string]string `json:"headers,omitempty"`
}

var (
	overrideHeaderName = regexp.MustCompile(`^[A-Za-z0-9-]+$`)
	blockedOverride    = map[string]bool{"host": true, "content-length": true, "content-type": true, "connection": true,
		"transfer-encoding": true, "authorization": true, "cookie": true, "x-api-key": true, "x-goog-api-key": true,
		"api-key": true, "proxy-authorization": true, "x-forwarded-for": true, "x-real-ip": true, "forwarded": true}
)

// ValidateOverride checks override headers: at most 20, token names,
// no CR/LF, values up to 8 KiB, and no auth, hop-by-hop or client-IP headers.
func ValidateOverride(o ProviderOverride) error {
	if len(o.Headers) > 20 {
		return fmt.Errorf("%w: Too many headers (max 20)", shared.ErrInvalid)
	}
	for k, v := range o.Headers {
		if !overrideHeaderName.MatchString(k) {
			return fmt.Errorf("%w: Invalid header name: %s", shared.ErrInvalid, k)
		}
		if strings.ContainsAny(v, "\r\n\x00") {
			return fmt.Errorf("%w: Invalid value for header %s", shared.ErrInvalid, k)
		}
		if len(v) > 8192 {
			return fmt.Errorf("%w: Header %s value too long (max 8192)", shared.ErrInvalid, k)
		}
		if blockedOverride[strings.ToLower(k)] {
			return fmt.Errorf("%w: Header %s cannot be overridden", shared.ErrInvalid, k)
		}
	}
	return nil
}

func (s Settings) Validate() error {
	for _, o := range s.ProviderOverrides {
		if err := ValidateOverride(o); err != nil {
			return err
		}
	}
	okAcc := func(a routing.AccountStrategy) bool {
		return a == "" || a == routing.FillFirst || a == routing.RoundRobin
	}
	if !okAcc(s.AccountStrategy) {
		return fmt.Errorf("%w: unknown fallbackStrategy %q", shared.ErrInvalid, s.AccountStrategy)
	}
	for p, ps := range s.ProviderStrategies {
		switch ps.RotateStrategy {
		case "", "none", "round-robin", "random":
		default:
			return fmt.Errorf("%w: unknown rotateStrategy %q for %s", shared.ErrInvalid, ps.RotateStrategy, p)
		}
		if !okAcc(ps.AccountStrategy) {
			return fmt.Errorf("%w: unknown fallbackStrategy %q for %s", shared.ErrInvalid, ps.AccountStrategy, p)
		}
	}
	if s.ComboStrategy != "" && s.ComboStrategy != routing.ComboFallback && s.ComboStrategy != routing.ComboRoundRobin {
		return fmt.Errorf("%w: unsupported comboStrategy %q", shared.ErrInvalid, s.ComboStrategy)
	}
	for k, p := range s.CapacityAdapter {
		if !oneOf(k, CapacityKeys) {
			return fmt.Errorf("%w: unknown capacityAdapter capability %q", shared.ErrInvalid, k)
		}
		if len(p.Models) > 20 {
			return fmt.Errorf("%w: capacityAdapter.%s: at most 20 models", shared.ErrInvalid, k)
		}
		for _, m := range p.Models {
			if m == "" || len(m) > 256 || strings.ContainsAny(m, "\r\n\x00") {
				return fmt.Errorf("%w: capacityAdapter.%s: invalid model id", shared.ErrInvalid, k)
			}
		}
	}
	if s.StickyRoundRobinLimit < 0 || s.ComboStickyLimit < 0 {
		return fmt.Errorf("%w: sticky limits must be >= 0", shared.ErrInvalid)
	}
	if s.CavemanLevel != "" && !oneOf(s.CavemanLevel, CavemanLevels) {
		return fmt.Errorf("%w: unknown cavemanLevel %q", shared.ErrInvalid, s.CavemanLevel)
	}
	if s.PonytailLevel != "" && !oneOf(s.PonytailLevel, PonytailLevels) {
		return fmt.Errorf("%w: unknown ponytailLevel %q", shared.ErrInvalid, s.PonytailLevel)
	}
	if s.TunnelShortID != "" && !shortIDRe.MatchString(s.TunnelShortID) {
		return fmt.Errorf("%w: tunnelShortId must be 1-32 lowercase letters or digits", shared.ErrInvalid)
	}
	if len(s.TunnelsEnabled) > 8 {
		return fmt.Errorf("%w: at most 8 tunnelsEnabled entries", shared.ErrInvalid)
	}
	for _, t := range s.TunnelsEnabled {
		if !shortIDRe.MatchString(strings.ReplaceAll(t, "-", "")) {
			return fmt.Errorf("%w: tunnelsEnabled entries must be tunnel provider names", shared.ErrInvalid)
		}
	}
	if len(s.CustomPrompt) > maxPromptConfig {
		return fmt.Errorf("%w: customPrompt too long", shared.ErrInvalid)
	}
	return nil
}

const maxPromptConfig = 1 << 20

// Validate checks the prompt presets; its messages are shown in the editor.
func (c *PromptConfig) Validate() error {
	if c == nil {
		return nil
	}
	if b, err := json.Marshal(c); err != nil || len(b) > maxPromptConfig {
		return errors.New("Prompt presets exceed 1 MB")
	}
	names, active := map[string]bool{}, c.Active == "" && len(c.Presets) == 0
	for _, p := range c.Presets {
		name := strings.TrimSpace(p.Name)
		if name == "" || name != p.Name {
			return errors.New("Enter a preset name")
		}
		key := strings.ToLower(name)
		if names[key] {
			return errors.New("Preset names must be unique")
		}
		names[key] = true
		active = active || p.Name == c.Active
		for _, pair := range p.Pairs {
			if strings.TrimSpace(pair.User) == "" || strings.TrimSpace(pair.Assistant) == "" {
				return errors.New("Complete both messages in each pair")
			}
		}
	}
	if !active {
		return errors.New("Invalid active preset")
	}
	return nil
}

// SetCustomPrompt is the older single-prompt setting: it edits the active
// preset's system text, never its pairs.
func (s *Settings) SetCustomPrompt(text string) {
	if c := s.CustomPromptConfig; c != nil {
		next := *c
		next.Presets = slices.Clone(c.Presets)
		for i := range next.Presets {
			if next.Presets[i].Name == c.Active {
				next.Presets[i].System = text
				s.CustomPromptConfig, s.CustomPrompt = &next, ""
				return
			}
		}
	}
	s.CustomPromptConfig, s.CustomPrompt = &PromptConfig{}, ""
	if text != "" {
		s.CustomPromptConfig = &PromptConfig{Active: "Default", Presets: []PromptPreset{{Name: "Default", System: text, Pairs: []PromptPair{}}}}
	}
}

// ActivePrompt returns the custom system prompt and example pairs in effect.
func (s Settings) ActivePrompt() (string, []PromptPair) {
	if !s.CustomPromptEnabled {
		return "", nil
	}
	if c := s.CustomPromptConfig; c != nil {
		for _, p := range c.Presets {
			if p.Name == c.Active {
				return p.System, p.Pairs
			}
		}
		return "", nil
	}
	return s.CustomPrompt, nil
}

// AccountStrategyFor returns the effective strategy and sticky limit for provider.
func (s Settings) AccountStrategyFor(provider string) (routing.AccountStrategy, int) {
	strategy, sticky := s.AccountStrategy, s.StickyRoundRobinLimit
	if ps, ok := s.ProviderStrategies[provider]; ok {
		if ps.AccountStrategy != "" {
			strategy = ps.AccountStrategy
		}
		if ps.StickyLimit > 0 {
			sticky = ps.StickyLimit
		}
	}
	if strategy == "" {
		strategy = routing.FillFirst
	}
	return strategy, sticky
}
