package upstream

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	builtin "github.com/keyzerra/9FlowGo/internal/adapter/outbound/catalog"
	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// ActionListModels asks the executor for the provider's live model list
// (GET {base}/models) instead of sending call.Body. The answer is
// {data:[{id,name?,...}]}.
const ActionListModels = port.ActionListModels

// listModels serves ActionListModels (from 9router
// src/app/api/providers/[id]/models and provider-nodes/validate).
func (e *HTTPExecutor) listModels(ctx context.Context, call port.UpstreamCall) (*port.UpstreamResponse, error) {
	if call.Provider.ID == "minimax" {
		// Two lists, merged over the static ones.
		return e.miniMaxListModels(ctx, call)
	}
	if call.Provider.ID == "grok-cli" {
		// cli-chat-proxy answers /v1/models in several shapes.
		return e.grokCLIListModels(ctx, call)
	}
	if call.Provider.ID == "kimchi" {
		// Kimchi publishes its catalog at /v1/models/metadata, not /models.
		return e.kimchiListModels(ctx, call)
	}
	if call.Provider.ID == "freepi" {
		return e.freepiListModels(ctx, call)
	}
	if call.Provider.ID == "cline" || call.Provider.ID == "clinepass" {
		// Cline / ClinePass live catalog (clinepassModels.js).
		var list []builtin.ClineModel
		apiKey := ""
		accessToken := call.Secret
		if !call.Bearer {
			apiKey, accessToken = call.Secret, ""
		}
		if call.Provider.ID == "clinepass" {
			list = builtin.ResolveClinepassModels(accessToken, apiKey)
		} else {
			list = builtin.ResolveClineModels(accessToken, apiKey)
		}
		out := make([]any, 0, len(list))
		for _, m := range list {
			out = append(out, map[string]any{"id": m.ID, "name": m.Name})
		}
		return jsonResult(map[string]any{"data": out})
	}
	if call.Provider.Executor == catalog.ExecutorBedrock {
		return e.bedrockListModels(ctx, call)
	}
	if call.Provider.Executor != "" && call.Provider.Executor != catalog.ExecutorHTTP {
		return errorResponse(http.StatusBadRequest, "live model list is not available for "+call.Provider.ID), nil
	}
	base := call.Provider.BaseURL
	if call.Provider.ID == "xiaomi-tokenplan" {
		base = firstNonEmpty(call.Provider.Regions[firstNonEmpty(call.Options["region"], call.Provider.DefaultRegion)], base)
	}
	base, err := fillAccountID(strings.TrimRight(base, "/"), call)
	if err != nil {
		return errorResponse(http.StatusBadRequest, err.Error()), nil
	}
	var u string
	switch call.Provider.Format {
	case shared.FormatGemini:
		u = "https://generativelanguage.googleapis.com/v1beta/models?pageSize=1000"
		if strings.Contains(base, "/v1beta") {
			u = base[:strings.Index(base, "/v1beta")] + "/v1beta/models?pageSize=1000"
		}
	case shared.FormatClaude:
		base, _, _ = strings.Cut(base, "?")
		u = strings.TrimSuffix(strings.TrimSuffix(base, "/messages"), "/v1") + "/v1/models"
	default:
		for _, suf := range []string{"/chat/completions", "/responses", "/completions"} {
			base = strings.TrimSuffix(base, suf)
		}
		u = base + "/models"
	}
	if err := checkUpstreamURL(u); err != nil {
		return errorResponse(http.StatusBadRequest, err.Error()), nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	for k, v := range call.Provider.Headers {
		req.Header.Set(k, v)
	}
	setAuth(req, call)
	if call.Provider.Format == shared.FormatClaude {
		req.Header.Set("anthropic-version", AnthropicVersion)
		if req.Header.Get("x-api-key") == "" && call.Secret != "" && !call.Bearer {
			req.Header.Set("x-api-key", call.Secret)
		}
	}
	resp, err := clientFrom(ctx, e.Client).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if resp.StatusCode >= 400 {
		msg := extractUpstreamMessage(b, resp.StatusCode)
		if call.Secret != "" {
			msg = strings.ReplaceAll(msg, call.Secret, "[redacted]")
		}
		return errorResponse(resp.StatusCode, "Failed to fetch models: "+msg), nil
	}
	var raw map[string]any
	var list []any
	if json.Unmarshal(b, &raw) == nil {
		list = arr(raw["data"])
		if list == nil {
			list = arr(raw["models"])
		}
	} else {
		_ = json.Unmarshal(b, &list)
	}
	out := make([]any, 0, len(list))
	for _, it := range list {
		m := obj(it)
		id := firstNonEmpty(str(m, "id"), strings.TrimPrefix(str(m, "name"), "models/"))
		if id == "" {
			continue
		}
		entry := map[string]any{"id": id, "name": firstNonEmpty(str(m, "display_name"), str(m, "displayName"), str(m, "name"), id)}
		// access_tier tells a plan-bound list from the rest; some providers
		// answer with one it cannot serve.
		for _, k := range []string{"context_length", "owned_by", "created", "access_tier", "accessible"} {
			if v, ok := m[k]; ok {
				entry[k] = v
			}
		}
		// Anthropic and some OpenAI compatible servers, vLLM among them, have
		// their own names for the context window.
		for _, k := range []string{"max_input_tokens", "max_model_len"} {
			if n, ok := m[k].(float64); ok && n > 0 && entry["context_length"] == nil {
				entry["context_length"] = n
			}
		}
		out = append(out, entry)
	}
	return jsonResult(map[string]any{"data": out})
}
