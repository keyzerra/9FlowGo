package upstream

import (
	"context"
	"io"
	"net/http"
	"strconv"

	catalogadapter "github.com/keyzerra/9FlowGo/internal/adapter/outbound/catalog"
	"github.com/keyzerra/9FlowGo/internal/application/port"
)

// grokCLIListModels serves ActionListModels from cli-chat-proxy's /v1/models
// (9router open-sse/services/grokCliModels.js). A 401/403 is reported as is:
// the gateway refreshes OAuth credentials and retries at its own level.
func (e *HTTPExecutor) grokCLIListModels(ctx context.Context, call port.UpstreamCall) (*port.UpstreamResponse, error) {
	u := GrokCLIBaseURL + catalogadapter.GrokCLIModelsPath
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	h := req.Header
	h.Set("Accept", "application/json")
	h.Set("User-Agent", GrokCLIUserAgent)
	h.Set("x-xai-token-auth", "xai-grok-cli")
	h.Set("x-grok-client-version", GrokCLIVersion)
	h.Set("x-grok-client-identifier", GrokCLIClientIdentifier)
	h.Set("x-grok-client-mode", "headless")
	if call.Secret != "" {
		h.Set("Authorization", "Bearer "+call.Secret)
	}
	if email := psdString(call, "email"); email != "" {
		h.Set("x-email", email)
	}
	if id := firstNonEmptyStr(psdString(call, "userId"), psdString(call, "principalId")); id != "" {
		h.Set("x-userid", id)
	}
	resp, err := e.send(ctx, call, req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if resp.StatusCode >= 400 {
		detail := string(b)
		if len(detail) > 160 {
			detail = detail[:160]
		}
		msg := "Grok CLI model discovery failed (" + strconv.Itoa(resp.StatusCode) + ")"
		if detail != "" {
			msg += ": " + detail
		}
		return errorResponse(resp.StatusCode, msg), nil
	}
	models := catalogadapter.ParseGrokCLIModels(b)
	if len(models) == 0 {
		return errorResponse(http.StatusBadGateway, "Grok CLI returned no selectable models."), nil
	}
	out := make([]any, 0, len(models))
	for _, m := range models {
		entry := map[string]any{"id": m.ID, "name": m.Name}
		if m.ContextLength > 0 {
			entry["context_length"] = m.ContextLength
		}
		if m.MaxOutputTokens > 0 {
			entry["max_output_tokens"] = m.MaxOutputTokens
		}
		out = append(out, entry)
	}
	return jsonResult(map[string]any{"data": out})
}
