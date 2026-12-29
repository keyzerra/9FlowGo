package upstream

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/useragent"
)

// Port of 9router open-sse/services/nous.js.

const (
	NousInferenceBaseURL = "https://inference-api.nousresearch.com/v1"
	NousChatCompletions  = NousInferenceBaseURL + "/chat/completions"
	NousModelsURL        = NousInferenceBaseURL + "/models"
	NousPortalBaseURL    = "https://portal.nousresearch.com"
	NousDeviceCodeURL    = NousPortalBaseURL + "/api/oauth/device/code"
	NousTokenURL         = NousPortalBaseURL + "/api/oauth/token"
	NousAgentKeyURL      = NousPortalBaseURL + "/api/oauth/agent-key"
	NousOAuthClientID    = "hermes-cli"
	NousOAuthScope       = "inference:invoke inference:mint_agent_key"
	// NousValidationModel is used while the list of models cannot be read.
	NousValidationModel = "upstage/solar-mini-4-5:free"
)

// NousModel is one normalized model entry.
type NousModel struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	ContextLength   int    `json:"contextLength,omitempty"`
	MaxOutputTokens int    `json:"maxOutputTokens,omitempty"`
	Description     string `json:"description,omitempty"`
}

func nousAsPositiveInteger(v any) int {
	var f float64
	switch t := v.(type) {
	case float64:
		f = t
	case string:
		n, err := strconv.ParseFloat(strings.TrimSpace(t), 64)
		if err != nil {
			return 0
		}
		f = n
	default:
		return 0
	}
	if f <= 0 || f != float64(int64(f)) {
		return 0
	}
	return int(f)
}

func nousIsTextCapable(model map[string]any) bool {
	arch, _ := model["architecture"].(map[string]any)
	mods, ok := arch["output_modalities"].([]any)
	if !ok || len(mods) == 0 {
		return true
	}
	for _, m := range mods {
		if m == "text" {
			return true
		}
	}
	return false
}

func nousGetRawModels(payload any) []map[string]any {
	var items []any
	switch p := payload.(type) {
	case []any:
		items = p
	case map[string]any:
		for _, k := range []string{"data", "models", "results"} {
			if a, ok := p[k].([]any); ok {
				items = a
				break
			}
		}
	}
	out := make([]map[string]any, 0, len(items))
	for _, it := range items {
		if m, ok := it.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

func nousIsZeroPrice(v any) bool {
	if v == nil {
		return false
	}
	switch t := v.(type) {
	case float64:
		return t == 0
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(t), 64)
		return err == nil && f == 0
	}
	return false
}

// NormalizeNousModels mirrors normalizeNousModels: filter text-capable models,
// sort first-party (nousresearch/*) models first while keeping upstream order
// within both groups.
func NormalizeNousModels(payload any) []NousModel {
	out := make([]NousModel, 0)
	for _, model := range nousGetRawModels(payload) {
		if !nousIsTextCapable(model) {
			continue
		}
		id, _ := model["id"].(string)
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		ctxLen := model["context_length"]
		if ctxLen == nil {
			ctxLen = gaipObj(model["top_provider"])["context_length"]
		}
		entry := NousModel{ID: id, Name: jsString(model["name"])}
		if entry.Name == "" {
			entry.Name = id
		}
		entry.ContextLength = nousAsPositiveInteger(ctxLen)
		entry.MaxOutputTokens = nousAsPositiveInteger(gaipObj(model["top_provider"])["max_completion_tokens"])
		entry.Description = jsString(model["description"])
		out = append(out, entry)
	}
	sort.SliceStable(out, func(i, j int) bool {
		return strings.HasPrefix(out[i].ID, "nousresearch/") && !strings.HasPrefix(out[j].ID, "nousresearch/")
	})
	return out
}

// NormalizeNousFreeModels mirrors normalizeNousFreeModels: the live zero-cost
// text catalogue sorted by context length descending.
func NormalizeNousFreeModels(payload any) []NousModel {
	filtered := make([]map[string]any, 0)
	for _, model := range nousGetRawModels(payload) {
		ctxLen := model["context_length"]
		if ctxLen == nil {
			ctxLen = gaipObj(model["top_provider"])["context_length"]
		}
		pricing, _ := model["pricing"].(map[string]any)
		if nousIsTextCapable(model) && nousIsZeroPrice(pricing["prompt"]) &&
			nousIsZeroPrice(pricing["completion"]) && nousAsPositiveInteger(ctxLen) >= 200000 {
			filtered = append(filtered, model)
		}
	}
	out := NormalizeNousModels(filtered)
	sort.SliceStable(out, func(i, j int) bool { return out[i].ContextLength > out[j].ContextLength })
	return out
}

// NousProbeRequest is createNousApiKeyProbe: the credential probe uses a free
// model with one token so validating never spends paid credits.
func NousProbeRequest(apiKey, model string) (url string, body []byte, headers map[string]string) {
	payload := map[string]any{
		"model":      model,
		"messages":   []any{map[string]any{"role": "user", "content": "ping"}},
		"max_tokens": 1,
		"stream":     false,
	}
	b, _ := json.Marshal(payload)
	return NousChatCompletions, b,
		map[string]string{"Authorization": "Bearer " + apiKey, "Content-Type": "application/json"}
}

// NousIsAPIKeyAccepted mirrors isNousApiKeyAccepted.
func NousIsAPIKeyAccepted(status int) bool { return status >= 200 && status < 300 }

// NousAPIKeyValidationError mirrors getNousApiKeyValidationError.
func NousAPIKeyValidationError(status int) string {
	if status == 401 || status == 403 {
		return "Invalid or inactive API key"
	}
	return "Unable to verify API key (Nous returned " + strconv.Itoa(status) + ")"
}

// NousFreeModel names a model that costs nothing now. They come and go: with
// one that is gone, Nous answers 404 to a good key too.
func NousFreeModel(ctx context.Context, client *http.Client) string {
	if client == nil {
		client = &http.Client{Transport: useragent.Wrap(nil)}
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, NousModelsURL, nil)
	if err != nil {
		return NousValidationModel
	}
	resp, err := client.Do(req)
	if err != nil {
		return NousValidationModel
	}
	defer resp.Body.Close()
	var list any
	if json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(&list) != nil {
		return NousValidationModel
	}
	return nousFreeModel(list)
}

func nousFreeModel(list any) string {
	for _, m := range nousGetRawModels(list) {
		id := strings.TrimSpace(jsString(m["id"]))
		if strings.HasSuffix(id, ":free") && nousIsTextCapable(m) {
			return id
		}
	}
	return NousValidationModel
}

// ProbeNousAPIKey performs the one-token credential probe.
func ProbeNousAPIKey(ctx context.Context, client *http.Client, apiKey string) (int, error) {
	url, body, headers := NousProbeRequest(apiKey, NousFreeModel(ctx, client))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	if client == nil {
		client = &http.Client{Transport: useragent.Wrap(nil)}
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode, nil
}
