package catalog

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// Port of 9router providers/registry/codebuddy-*.js, codebuddyCatalog.js,
// codebuddyModelData.js and codebuddyMetadataOverride.js. The gateway's
// /v3/config is authoritative; the embedded snapshot is the offline copy.

const (
	CodeBuddyCN   = "codebuddy-cn"
	CodeBuddyIntl = "codebuddy-intl"
	// CodeBuddyRefresh is how long live model metadata stays fresh.
	CodeBuddyRefresh = 10 * time.Minute
)

// CodeBuddyRaw is one model of the product config.
type CodeBuddyRaw struct {
	ID                string   `json:"id"`
	Name              string   `json:"name"`
	Aliases           []string `json:"aliases"`
	MaxInputTokens    float64  `json:"maxInputTokens"`
	MaxOutputTokens   float64  `json:"maxOutputTokens"`
	SupportsImages    bool     `json:"supportsImages"`
	SupportsReasoning bool     `json:"supportsReasoning"`
	SupportsToolCall  bool     `json:"supportsToolCall"`
	OnlyReasoning     bool     `json:"onlyReasoning"`
	Reasoning         *struct {
		CanDisableThinking *bool    `json:"canDisableThinking"`
		SupportedEfforts   []string `json:"supportedEfforts"`
	} `json:"reasoning"`
}

// CodeBuddyModel is the normalized metadata of one model.
type CodeBuddyModel struct {
	ID, Name           string
	Aliases            []string
	Vision, Reasoning  bool
	CanDisableThinking bool
	Context, MaxOutput int
	Levels             []string
}

var (
	//go:embed codebuddy_models.json
	codeBuddyJSON []byte

	codeBuddyLegacyAliases = map[string]string{"hy4": "hy4std", "hy4-flash": "hy4flash", "hy4-preview": "hy4-preview-x"}
	// Listed by the product config but rejected by the chat endpoint (11102).
	codeBuddyUnavailable = []string{"glm-5.0", "glm-4.7", "hy4-preview-x"}
	// Published earlier and absent from the current product config.
	codeBuddyLegacy = map[string][]catalog.Model{
		"codebuddy-cn": {
			{ID: "glm-5.2", Name: "GLM-5.2"},
			{ID: "glm-5.1", Name: "GLM-5.1"},
			{ID: "minimax-m3", Name: "MiniMax-M3"},
			{ID: "hy3", Name: "Hy3"},
			{ID: "hy4-preview", Name: "Hy4-Preview"},
			{ID: "glm-5.3", Name: "GLM-5.3"},
			{ID: "glm-5.3-flash", Name: "GLM-5.3-Flash"},
			{ID: "kimi-k3-1", Name: "Kimi-K3"},
			{ID: "kimi-k2.8-preview", Name: "Kimi-K2.8-Preview"},
			{ID: "deepseek-v4-pro", Name: "DeepSeek-V4-Pro"},
			{ID: "deepseek-v4.1-flash", Name: "DeepSeek-V4.1-Flash"},
		},
		"codebuddy-intl": {
			{ID: "glm-5.2", Name: "GLM-5.2"},
			{ID: "glm-5.1", Name: "GLM-5.1"},
			{ID: "glm-5.0-turbo", Name: "GLM-5.0-Turbo"},
			{ID: "glm-5v-turbo", Name: "GLM-5v-Turbo"},
			{ID: "minimax-m3", Name: "MiniMax-M3"},
			{ID: "minimax-m2.7", Name: "MiniMax-M2.7"},
			{ID: "kimi-k2.7", Name: "Kimi-K2.7-Code"},
			{ID: "kimi-k2.6", Name: "Kimi-K2.6"},
			{ID: "kimi-k2.5", Name: "Kimi-K2.5"},
			{ID: "hy3-preview", Name: "Hy3 Preview"},
			{ID: "deepseek-v4-pro", Name: "DeepSeek-V4-Pro"},
			{ID: "deepseek-v4.1-flash", Name: "DeepSeek-V4.1-Flash"},
			{ID: "deepseek-v3-2-volc", Name: "DeepSeek-V3.2"},
		},
	}
	// Metadata of legacy ids the product config no longer describes.
	codeBuddyLegacyInfo = map[string]CodeBuddyModel{
		"glm-5.1":     {Vision: true, Reasoning: true, Context: 200000, MaxOutput: 48000},
		"minimax-m3":  {Vision: true, Reasoning: true, Context: 512000, MaxOutput: 524288},
		"hy4-preview": {Vision: true, Reasoning: true, Context: 1000000, MaxOutput: 64000, Levels: []string{"high"}},
		"hy3":         {Vision: true, Reasoning: true, Context: 192000, MaxOutput: 64000, Levels: []string{"low", "high"}},
		"hy3-preview": {Vision: true, Reasoning: true, Context: 192000, MaxOutput: 64000},
		"kimi-k2.7":   {Vision: true, Reasoning: true, CanDisableThinking: true, Context: 262144, MaxOutput: 262144, Levels: []string{"low", "medium", "high", "max"}},
	}

	codeBuddySnapshot []CodeBuddyRaw
	codeBuddyStatic   map[string]CodeBuddyModel

	codeBuddyMu   sync.RWMutex
	codeBuddyLive = map[string]codeBuddyCatalog{}
)

type codeBuddyCatalog struct {
	models  map[string]CodeBuddyModel // by id and alias
	fetched time.Time
}

func init() {
	if err := json.Unmarshal(codeBuddyJSON, &codeBuddySnapshot); err != nil {
		panic(fmt.Sprintf("codebuddy_models.json: %v", err))
	}
	var list []CodeBuddyModel
	for _, r := range codeBuddySnapshot {
		list = append(list, NormalizeCodeBuddyModel(r))
	}
	codeBuddyStatic = indexCodeBuddy(list)
}

func indexCodeBuddy(list []CodeBuddyModel) map[string]CodeBuddyModel {
	out := map[string]CodeBuddyModel{}
	for _, m := range list {
		for _, a := range m.Aliases {
			out[a] = m
		}
	}
	for _, m := range list { // an id wins over another model's alias
		out[m.ID] = m
	}
	for alias, id := range codeBuddyLegacyAliases {
		if m, ok := out[id]; ok && m.ID == id {
			out[alias] = m
		}
	}
	return out
}

// NormalizeCodeBuddyModel mirrors normalizeCodeBuddyModel.
func NormalizeCodeBuddyModel(r CodeBuddyRaw) CodeBuddyModel {
	m := CodeBuddyModel{ID: r.ID, Name: r.Name, Aliases: r.Aliases, Vision: r.SupportsImages, Reasoning: r.SupportsReasoning,
		CanDisableThinking: true, Context: int(r.MaxInputTokens), MaxOutput: int(r.MaxOutputTokens)}
	if m.Name == "" {
		m.Name = r.ID
	}
	if r.ID == "kimi-k2.8-preview" {
		m.Context = 300000 // the default length; 1M needs an opt-in that is never sent
	}
	if r.SupportsReasoning {
		if r.Reasoning != nil && r.Reasoning.CanDisableThinking != nil {
			m.CanDisableThinking = *r.Reasoning.CanDisableThinking
		} else {
			m.CanDisableThinking = !r.OnlyReasoning
		}
		if r.Reasoning != nil {
			m.Levels = slices.DeleteFunc(slices.Clone(r.Reasoning.SupportedEfforts), func(s string) bool { return strings.TrimSpace(s) == "" })
		}
	}
	return m
}

// IsCodeBuddyChatModel keeps media-only and unavailable entries out.
func IsCodeBuddyChatModel(r CodeBuddyRaw) bool {
	return r.ID != "" && r.ID != "default" && !slices.Contains(codeBuddyUnavailable, r.ID) &&
		r.SupportsToolCall && r.MaxInputTokens > 0 && r.MaxOutputTokens > 0
}

// SetCodeBuddyCatalog stores the live metadata of a provider and returns the
// models to publish: the live ones and the legacy ids.
func SetCodeBuddyCatalog(provider string, live []CodeBuddyRaw, now time.Time) []catalog.Model {
	var list []CodeBuddyModel
	for _, r := range live {
		if IsCodeBuddyChatModel(r) {
			list = append(list, NormalizeCodeBuddyModel(r))
		}
	}
	if len(list) == 0 { // keep the previous catalog
		return nil
	}
	codeBuddyMu.Lock()
	codeBuddyLive[provider] = codeBuddyCatalog{models: indexCodeBuddy(list), fetched: now}
	codeBuddyMu.Unlock()
	return publishCodeBuddy(provider, list)
}

func publishCodeBuddy(provider string, list []CodeBuddyModel) []catalog.Model {
	var out []catalog.Model
	add := func(m catalog.Model) {
		if !slices.ContainsFunc(out, func(o catalog.Model) bool { return o.ID == m.ID }) {
			out = append(out, m)
		}
	}
	for _, m := range list {
		add(catalog.Model{ID: m.ID, Name: m.Name, ThinkingLevels: m.Levels})
	}
	for _, m := range codeBuddyLegacy[provider] {
		if m.ThinkingLevels = codeBuddyStatic[m.ID].Levels; m.ThinkingLevels == nil {
			m.ThinkingLevels = codeBuddyLegacyInfo[m.ID].Levels
		}
		add(m)
	}
	return out
}

// CodeBuddyStale reports whether the live metadata should be fetched again.
func CodeBuddyStale(provider string, now time.Time) bool {
	codeBuddyMu.RLock()
	defer codeBuddyMu.RUnlock()
	return now.Sub(codeBuddyLive[provider].fetched) >= CodeBuddyRefresh
}

// CodeBuddyModelInfo returns the live metadata of a model, else the snapshot's.
func CodeBuddyModelInfo(provider, model string) (CodeBuddyModel, bool) {
	if provider != CodeBuddyCN && provider != CodeBuddyIntl {
		return CodeBuddyModel{}, false
	}
	id := model[strings.LastIndex(model, "/")+1:]
	if i := strings.LastIndex(id, "("); i > 0 && strings.HasSuffix(strings.TrimSpace(id), ")") {
		id = id[:i]
	}
	id = strings.TrimSpace(id)
	codeBuddyMu.RLock()
	live := codeBuddyLive[provider]
	if live.models == nil && provider == CodeBuddyIntl {
		live = codeBuddyLive[CodeBuddyCN] // same catalog
	}
	codeBuddyMu.RUnlock()
	if m, ok := live.models[id]; ok {
		return m, true
	}
	if m, ok := codeBuddyLegacyInfo[id]; ok {
		m.ID, m.Name = id, id
		return m, true
	}
	m, ok := codeBuddyStatic[id]
	return m, ok
}

// CodeBuddyCaps answers capability lookups for CodeBuddy models and passes
// every other provider on.
type CodeBuddyCaps struct {
	Next interface {
		Caps(provider, model string) map[string]any
	}
}

func (c CodeBuddyCaps) Caps(provider, model string) map[string]any {
	m, ok := CodeBuddyModelInfo(provider, model)
	if !ok || m.Context == 0 {
		return c.Next.Caps(provider, model)
	}
	out := map[string]any{"vision": m.Vision, "reasoning": m.Reasoning, "pdf": false, "audioInput": false, "videoInput": false,
		"tools": true, "thinkingCanDisable": m.CanDisableThinking, "thinkingFormat": "openai", "contextWindow": m.Context, "maxOutput": m.MaxOutput}
	if len(m.Levels) > 0 {
		out["thinkingLevels"] = m.Levels
	}
	return out
}

func codeBuddyProvider(id string) catalog.Provider {
	p := catalog.Provider{
		ID: id, Alias: "cbcn", Name: "CodeBuddy CN", Format: shared.FormatOpenAI,
		BaseURL: "https://copilot.tencent.com/v2/chat/completions", Auth: catalog.AuthBearer, Executor: catalog.ExecutorCodeBuddy,
	}
	client := "CLI"
	if id == CodeBuddyIntl {
		p.Alias, p.Name, p.BaseURL, client = "cbai", "CodeBuddy", "https://www.codebuddy.ai/v2/chat/completions", "IDE"
	}
	p.Headers = map[string]string{
		"User-Agent": client + "/2.108.1 CodeBuddy/2.108.1", "X-Product": "SaaS", "X-IDE-Type": client, "X-IDE-Name": client,
		"x-requested-with": "XMLHttpRequest", "x-codebuddy-request": "1",
	}
	var list []CodeBuddyModel
	for _, r := range codeBuddySnapshot {
		if IsCodeBuddyChatModel(r) {
			list = append(list, NormalizeCodeBuddyModel(r))
		}
	}
	p.Models = publishCodeBuddy(id, list)
	return p
}
