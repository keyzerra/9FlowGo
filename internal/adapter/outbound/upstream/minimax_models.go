package upstream

import (
	"context"
	"encoding/json"
	"io"
	"net/http"

	catalogadapter "github.com/keyzerra/9FlowGo/internal/adapter/outbound/catalog"
	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
)

// miniMaxListModels serves ActionListModels for MiniMax, which publishes two
// lists (9router open-sse/services/minimaxModels.js): /v1/models with a Bearer
// key and /anthropic/v1/models with x-api-key. Either may fail; the statically
// declared models stay in the answer so an offline instance still has a list.
func (e *HTTPExecutor) miniMaxListModels(ctx context.Context, call port.UpstreamCall) (*port.UpstreamResponse, error) {
	fetch := func(u string, headers map[string]string) []catalogadapter.MiniMaxRaw {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return nil
		}
		req.Header.Set("Accept", "application/json")
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		resp, err := clientFrom(ctx, e.Client).Do(req)
		if err != nil {
			return nil
		}
		defer resp.Body.Close()
		if resp.StatusCode/100 != 2 {
			return nil
		}
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
		var payload struct {
			Data []json.RawMessage `json:"data"`
		}
		if json.Unmarshal(b, &payload) != nil {
			return nil
		}
		return catalogadapter.MiniMaxLiveModels(payload.Data)
	}
	openai := fetch("https://api.minimax.io/v1/models", map[string]string{"Authorization": "Bearer " + call.Secret})
	anthropic := fetch("https://api.minimax.io/anthropic/v1/models", map[string]string{
		"x-api-key": call.Secret, "anthropic-version": AnthropicVersion,
	})
	static := append([]catalog.Model{}, call.Provider.Models...)
	merged := catalogadapter.MergeMiniMaxModels(static, openai, anthropic)
	if merged == nil {
		return errorResponse(http.StatusBadGateway, "Failed to fetch models: MiniMax returned no models"), nil
	}
	out := make([]any, 0, len(merged))
	for _, m := range merged {
		out = append(out, map[string]any{"id": m.ID, "name": m.Name})
	}
	return jsonResult(map[string]any{"data": out})
}
