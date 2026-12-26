package upstream

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strings"

	catalogadapter "github.com/keyzerra/9FlowGo/internal/adapter/outbound/catalog"
	"github.com/keyzerra/9FlowGo/internal/application/port"
)

// Port of 9router open-sse/executors/kimchi.js. Kimchi is a plain OpenAI
// gateway, so the original only overrides transformRequest: it folds a
// top-level `system` into the messages, drops the Anthropic-shaped keys its
// gateway rejects, and strips cache_control / signature / echoed
// reasoning_content artifacts.

// kimchiGatewayDrops are the top-level keys the gateway refuses
// (TOP_LEVEL_OPENAI_GATEWAY_DROPS).
var kimchiGatewayDrops = []string{
	"anthropic_version",
	"anthropic_beta",
	"client_metadata",
	"mcp_servers",
	"stop_sequences",
	"thinking",
	"top_k",
}

// kimchiReasoningPlaceholderMax is the length below which an echoed
// reasoning_content is taken for the injected placeholder and left alone
// (REASONING_PLACEHOLDER_MAX_LEN).
const kimchiReasoningPlaceholderMax = 8

// kimchiTrim is String.prototype.trim (TrimSpace plus BOM, minus U+0085).
func kimchiTrim(s string) string {
	return strings.TrimFunc(s, func(r rune) bool {
		switch r {
		case '\t', '\n', '\v', '\f', '\r', ' ', 0xa0, 0x1680, 0x2028, 0x2029, 0x202f, 0x205f, 0x3000, 0xfeff:
			return true
		}
		return r >= 0x2000 && r <= 0x200a
	})
}

var kimchiAnthropicModel = regexp.MustCompile(`(?i)(^|[-_/])(claude|anthropic)([-_/]|$)`)

// kimchiSystemText mirrors systemToText.
func kimchiSystemText(system any) string {
	switch v := system.(type) {
	case string:
		return v
	case []any:
		var parts []string
		for _, p := range v {
			switch part := p.(type) {
			case string:
				if part != "" {
					parts = append(parts, part)
				}
			case map[string]any:
				if t, ok := part["text"].(string); ok && t != "" {
					parts = append(parts, t)
				}
			}
		}
		return strings.Join(parts, "\n")
	}
	return ""
}

// kimchiMergeSystem mirrors mergeTopLevelSystem.
func kimchiMergeSystem(body map[string]any) {
	if body["system"] == nil {
		return
	}
	messages, ok := body["messages"].([]any)
	if !ok {
		return
	}
	text := kimchiTrim(kimchiSystemText(body["system"]))
	if text == "" {
		return
	}
	for _, raw := range messages {
		msg, ok := raw.(map[string]any)
		if !ok || jsString(msg["role"]) != "system" {
			continue
		}
		switch c := msg["content"].(type) {
		case string:
			msg["content"] = text + "\n\n" + c
		case []any:
			msg["content"] = append([]any{map[string]any{"type": "text", "text": text}}, c...)
		}
		return
	}
	body["messages"] = append([]any{map[string]any{"role": "system", "content": text}}, messages...)
}

// kimchiStripMessages mirrors stripMessageArtifacts.
func kimchiStripMessages(body map[string]any) {
	messages, ok := body["messages"].([]any)
	if !ok {
		return
	}
	for _, raw := range messages {
		msg, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		delete(msg, "cache_control")
		content, ok := msg["content"].([]any)
		if !ok {
			continue
		}
		for _, p := range content {
			if part, ok := p.(map[string]any); ok {
				delete(part, "cache_control")
				delete(part, "signature")
			}
		}
	}
}

// kimchiStripTools mirrors stripToolArtifacts.
func kimchiStripTools(body map[string]any) {
	tools, ok := body["tools"].([]any)
	if !ok {
		return
	}
	for _, t := range tools {
		if tool, ok := t.(map[string]any); ok {
			delete(tool, "cache_control")
		}
	}
}

// kimchiStripReasoning mirrors stripReasoningContent: only a real thinking
// block goes, never the injected placeholder.
func kimchiStripReasoning(body map[string]any) {
	messages, ok := body["messages"].([]any)
	if !ok {
		return
	}
	for _, raw := range messages {
		msg, ok := raw.(map[string]any)
		if !ok || jsString(msg["role"]) != "assistant" {
			continue
		}
		if rc, ok := msg["reasoning_content"].(string); ok && len(rc) > kimchiReasoningPlaceholderMax {
			delete(msg, "reasoning_content")
		}
	}
}

// IsAnthropicBackedKimchiModel mirrors isAnthropicBackedKimchiModel: live
// metadata first, then the name.
func IsAnthropicBackedKimchiModel(model string) bool {
	if m, ok := catalogadapter.CachedKimchiModelMetadata(model); ok && m.UpstreamProvider == "anthropic" {
		return true
	}
	return kimchiAnthropicModel.MatchString(model)
}

// KimchiTransformBody applies the executor's transformRequest to a final
// request body. An unparsable body is passed through untouched.
func KimchiTransformBody(raw []byte, model string) []byte {
	var body map[string]any
	if err := json.Unmarshal(raw, &body); err != nil || body == nil {
		return raw
	}
	kimchiMergeSystem(body)
	for _, k := range kimchiGatewayDrops {
		delete(body, k)
	}
	delete(body, "system")
	if IsAnthropicBackedKimchiModel(model) {
		delete(body, "reasoning_effort")
		delete(body, "reasoning")
		delete(body, "thinking")
	}
	kimchiStripMessages(body)
	kimchiStripTools(body)
	kimchiStripReasoning(body)
	out, err := json.Marshal(body)
	if err != nil {
		return raw
	}
	return out
}

// kimchiListModels serves ActionListModels from Kimchi's own metadata endpoint
// (services/kimchiModels.js), and remembers the metadata so
// IsAnthropicBackedKimchiModel can use it.
func (e *HTTPExecutor) kimchiListModels(ctx context.Context, call port.UpstreamCall) (*port.UpstreamResponse, error) {
	endpoint := call.Options["kimchiEndpoint"]
	u := catalogadapter.BuildKimchiModelsURL(endpoint)
	if err := checkUpstreamURL(u); err != nil {
		return errorResponse(http.StatusBadRequest, err.Error()), nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", catalogadapter.KimchiUserAgent)
	if call.Secret != "" {
		req.Header.Set("Authorization", "Bearer "+call.Secret)
	}
	resp, err := clientFrom(ctx, e.Client).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if resp.StatusCode >= 400 {
		return errorResponse(resp.StatusCode, "Failed to fetch models: "+extractUpstreamMessage(b, resp.StatusCode)), nil
	}
	var payload struct {
		Models []catalogadapter.KimchiRaw `json:"models"`
	}
	_ = json.Unmarshal(b, &payload)
	out := make([]any, 0, len(payload.Models))
	var remember []catalogadapter.KimchiModel
	for _, raw := range payload.Models {
		m, ok := catalogadapter.NormalizeKimchiModel(raw)
		if !ok {
			continue
		}
		remember = append(remember, m)
		out = append(out, map[string]any{"id": m.ID, "name": m.Name})
	}
	catalogadapter.RememberKimchiModels(remember)
	return jsonResult(map[string]any{"data": out})
}
