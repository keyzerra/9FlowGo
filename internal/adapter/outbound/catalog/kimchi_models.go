package catalog

import (
	"strings"
	"sync"

	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// Port of 9router open-sse/services/kimchiModels.js and
// providers/registry/kimchi.js. The live catalog comes from
// {endpoint}/v1/models/metadata?include_in_cli=true; the embedded list is the
// offline copy.

const (
	// KimchiAPI is the default endpoint (KIMCHI_API).
	KimchiAPI = "https://llm.kimchi.dev"
	// KimchiUserAgent is the user agent of the models fetch (KIMCHI_USER_AGENT).
	KimchiUserAgent = "kimchi/0.1.40"
	// KimchiChatUserAgent is the chat transport's user agent (registry).
	KimchiChatUserAgent = "kimchi/0.1.50"
)

// BuildKimchiModelsURL mirrors buildKimchiModelsUrl.
func BuildKimchiModelsURL(endpoint string) string {
	raw := strings.TrimSpace(endpoint)
	if raw == "" {
		raw = KimchiAPI
	}
	return strings.TrimRight(raw, "/") + "/v1/models/metadata?include_in_cli=true"
}

// KimchiRaw is one entry of the metadata endpoint.
type KimchiRaw struct {
	Slug            string   `json:"slug"`
	ID              string   `json:"id"`
	Model           string   `json:"model"`
	Name            string   `json:"name"`
	DisplayName     string   `json:"display_name"`
	DisplayNameCaml string   `json:"displayName"`
	Provider        string   `json:"provider"`
	Reasoning       bool     `json:"reasoning"`
	InputModalities []string `json:"input_modalities"`
}

// KimchiModel is a normalized catalog entry (normalizeKimchiModel).
type KimchiModel struct {
	ID               string
	Name             string
	UpstreamProvider string
	Reasoning        bool
	Vision           bool
}

// NormalizeKimchiModel mirrors normalizeKimchiModel; ok is false when the entry
// carries no usable id.
func NormalizeKimchiModel(r KimchiRaw) (KimchiModel, bool) {
	id := firstNonBlank(r.Slug, r.ID, r.Model, r.Name)
	if strings.TrimSpace(id) == "" {
		return KimchiModel{}, false
	}
	vision := false
	for _, m := range r.InputModalities {
		if m == "image" {
			vision = true
		}
	}
	name := firstNonBlank(r.DisplayName, r.DisplayNameCaml, r.Name, id)
	return KimchiModel{
		ID: strings.TrimSpace(id), Name: strings.TrimSpace(name),
		UpstreamProvider: r.Provider, Reasoning: r.Reasoning, Vision: vision,
	}, true
}

func firstNonBlank(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// kimchiMeta is the process-wide metadata cache (metadataByModelId).
var kimchiMeta struct {
	sync.RWMutex
	byID map[string]KimchiModel
}

// RememberKimchiModels stores live metadata so the executor can tell which
// models an Anthropic backend serves (rememberModels).
func RememberKimchiModels(list []KimchiModel) {
	kimchiMeta.Lock()
	defer kimchiMeta.Unlock()
	if kimchiMeta.byID == nil {
		kimchiMeta.byID = map[string]KimchiModel{}
	}
	for _, m := range list {
		if m.ID == "" {
			continue
		}
		kimchiMeta.byID[m.ID] = m
		kimchiMeta.byID[strings.ToLower(m.ID)] = m
	}
}

// CachedKimchiModelMetadata mirrors getCachedKimchiModelMetadata: a "vendor/id"
// reference is looked up by its last segment.
func CachedKimchiModelMetadata(modelID string) (KimchiModel, bool) {
	if strings.TrimSpace(modelID) == "" {
		return KimchiModel{}, false
	}
	raw := modelID
	if i := strings.LastIndex(raw, "/"); i >= 0 {
		raw = raw[i+1:]
	}
	kimchiMeta.RLock()
	defer kimchiMeta.RUnlock()
	if m, ok := kimchiMeta.byID[raw]; ok {
		return m, true
	}
	m, ok := kimchiMeta.byID[strings.ToLower(raw)]
	return m, ok
}

// ClearKimchiCatalog mirrors clearKimchiCatalog (used by tests).
func ClearKimchiCatalog() {
	kimchiMeta.Lock()
	defer kimchiMeta.Unlock()
	kimchiMeta.byID = nil
}

// kimchiProvider mirrors registry/kimchi.js.
func kimchiProvider() catalog.Provider {
	return catalog.Provider{
		ID: "kimchi", Alias: "kimchi", Name: "Kimchi", Format: shared.FormatOpenAI,
		// Plain OpenAI transport: the original is a DefaultExecutor subclass that
		// only overrides transformRequest (see upstream/kimchi.go).
		BaseURL: KimchiAPI + "/openai/v1/chat/completions", Auth: catalog.AuthBearer,
		Headers: map[string]string{"User-Agent": KimchiChatUserAgent},
		Models: []catalog.Model{
			{ID: "minimax-m3", Name: "MiniMax-M3"},
			{ID: "kimi-k2.7", Name: "Kimi-K2.7"},
			{ID: "kimi-k2.6", Name: "Kimi-K2.6"},
			{ID: "kimi-k2.5", Name: "Kimi-K2.5"},
			{ID: "nemotron-3-ultra-fp4", Name: "Nemotron 3 Ultra FP4"},
			{ID: "minimax-m2.7", Name: "MiniMax-M2.7"},
			{ID: "claude-opus-4-6", Name: "Claude Opus 4.6"},
			{ID: "claude-sonnet-4-6", Name: "Claude Sonnet 4.6"},
		},
	}
}
