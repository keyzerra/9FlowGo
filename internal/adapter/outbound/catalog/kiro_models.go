package catalog

import (
	"math"
	"strconv"
	"strings"

	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// Port of 9router open-sse/providers/registry/kiro.js and
// open-sse/services/kiroModels.js.
//
// SECURITY: the original marks Kiro deprecated with RISK_NOTICE — the account
// may be banned for using it outside the Kiro IDE, which this impersonates.

// Kiro endpoints. Job traffic may go to any of the three surfaces; which one
// comes first depends on the sign-in method (see upstream/kiro.go).
const (
	KiroChatPath    = "/generateAssistantResponse"
	KiroRuntimeHost = "https://runtime.us-east-1.kiro.dev"
	KiroCWHost      = "https://codewhisperer.us-east-1.amazonaws.com"
	KiroQHost       = "https://q.us-east-1.amazonaws.com"
)

// KiroBaseURLs are the surfaces in registry order.
var KiroBaseURLs = []string{KiroRuntimeHost + KiroChatPath, KiroCWHost + KiroChatPath, KiroQHost + KiroChatPath}

// kiroProvider is the static Kiro entry; the live catalog overlays it.
func kiroProvider() catalog.Provider {
	return catalog.Provider{
		ID: "kiro", Alias: "kr", Name: "Kiro AI", Format: shared.FormatKiro,
		BaseURL: KiroBaseURLs[0], Auth: catalog.AuthBearer, Executor: catalog.ExecutorKiro,
		Headers: map[string]string{"Content-Type": "application/json", "Accept": "application/vnd.amazon.eventstream"},
		Models:  kiroModels(),
	}
}

// kiroVariantNames are the suffixes of the synthetic variants, in list order.
var kiroVariantNames = []struct{ suffix, label string }{
	{"", ""},
	{"-thinking", " (Thinking)"},
	{"-agentic", " (Agentic)"},
	{"-thinking-agentic", " (Thinking + Agentic)"},
}

// kiroVariants expands one upstream model into its 9router variants. "auto"
// gets no agentic variants: Kiro picks the model server-side, so the
// chunked-write prompt is meaningless there.
//
// upstreamID names the upstream model on every variant, as the live catalog
// does (resolveKiroModels sets upstreamModelId). The gateway then sends that
// id, so such a variant loses its suffix — and with it the thinking hint —
// before the translator sees it, exactly as the original does.
func kiroVariants(upstream, display string, strip []string, upstreamID bool) []catalog.Model {
	out := make([]catalog.Model, 0, 4)
	for _, v := range kiroVariantNames {
		if upstream == "auto" && strings.Contains(v.suffix, "agentic") {
			continue
		}
		m := catalog.Model{ID: upstream + v.suffix, Name: display + v.label, Strip: strip}
		if upstreamID {
			m.Upstream = upstream
		}
		out = append(out, m)
	}
	return out
}

// kiroModels is the registry's static list (registry/kiro.js), in its order.
func kiroModels() []catalog.Model {
	var out []catalog.Model
	add := func(id, name string) {
		out = append(out, kiroVariants(id, name, nil, false)...)
	}
	// Opus: the registry lists all four variants of each.
	add("claude-opus-5.5", "Claude Opus 5.5")
	add("claude-opus-5", "Claude Opus 5")
	add("claude-opus-4.8", "Claude Opus 4.8")
	add("claude-opus-4.7", "Claude Opus 4.7")
	add("claude-opus-4.5", "Claude Opus 4.5")
	// The rest: base entries first, then the variant blocks, as the registry
	// orders them.
	base := []catalog.Model{
		{ID: "claude-sonnet-5", Name: "Claude Sonnet 5"},
		{ID: "claude-sonnet-4.5", Name: "Claude Sonnet 4.5"},
		{ID: "claude-haiku-4.5", Name: "Claude Haiku 4.5"},
		{ID: "deepseek-3.2", Name: "DeepSeek 3.2", Strip: []string{"image", "audio"}},
		{ID: "qwen3-coder-next", Name: "Qwen3 Coder Next", Strip: []string{"image", "audio"}},
		{ID: "glm-5", Name: "GLM 5"},
		{ID: "MiniMax-M2.5", Name: "MiniMax M2.5"},
		{ID: "gpt-5.6-sol", Name: "GPT 5.6 Sol", Upstream: "gpt-5.6-sol"},
		{ID: "gpt-5.6-terra", Name: "GPT 5.6 Terra", Upstream: "gpt-5.6-terra"},
		{ID: "gpt-5.6-luna", Name: "GPT 5.6 Luna", Upstream: "gpt-5.6-luna"},
	}
	out = append(out, base...)
	variant := []struct{ id, name string }{
		{"claude-sonnet-5", "Claude Sonnet 5"}, {"claude-sonnet-4.5", "Claude Sonnet 4.5"},
		{"claude-haiku-4.5", "Claude Haiku 4.5"}, {"gpt-5.6-sol", "GPT 5.6 Sol"},
		{"gpt-5.6-terra", "GPT 5.6 Terra"}, {"gpt-5.6-luna", "GPT 5.6 Luna"},
	}
	for _, v := range kiroVariantNames[1:] {
		for _, m := range variant {
			out = append(out, catalog.Model{ID: m.id + v.suffix, Name: m.name + v.label, Upstream: m.id})
		}
	}
	return out
}

// KiroLiveModel is one entry of ListAvailableModels.
type KiroLiveModel struct {
	ModelID        string  `json:"modelId"`
	ID             string  `json:"id"`
	ModelName      string  `json:"modelName"`
	RateMultiplier float64 `json:"rateMultiplier"`
	Description    string  `json:"description"`
	TokenLimits    struct {
		MaxInputTokens float64 `json:"maxInputTokens"`
	} `json:"tokenLimits"`
}

// KiroLiveModels expands a live catalog into 9router variants (resolveKiroModels).
func KiroLiveModels(raw []KiroLiveModel) []catalog.Model {
	var out []catalog.Model
	for _, m := range raw {
		id := m.ModelID
		if id == "" {
			id = m.ID
		}
		if id == "" {
			continue
		}
		out = append(out, kiroVariants(kiroStripSynthetic(id), kiroDisplayName(m.ModelName, id, m.RateMultiplier), nil, true)...)
	}
	return out
}

// kiroStripSynthetic drops suffixes an upstream id should not carry (defensive).
func kiroStripSynthetic(id string) string {
	id = strings.TrimSuffix(id, "-agentic")
	return strings.TrimSuffix(id, "-thinking")
}

// kiroDisplayName is formatDisplayName: "Kiro <name>" plus the credit rate
// when it is not 1.0x.
func kiroDisplayName(name, id string, rate float64) string {
	base := strings.TrimSpace(name)
	if base == "" {
		base = strings.TrimSpace(id)
	}
	if base == "" {
		base = "Kiro"
	}
	if math.IsNaN(rate) || math.IsInf(rate, 0) || math.Abs(rate-1) < 1e-9 || rate <= 0 {
		return "Kiro " + base
	}
	return "Kiro " + base + " (" + strconv.FormatFloat(rate, 'f', 1, 64) + "x credit)"
}
