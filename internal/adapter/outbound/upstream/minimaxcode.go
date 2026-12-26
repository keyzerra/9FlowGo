package upstream

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/translator"
	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
)

// Port of 9router executors/minimax-code.js and the minimaxHeaders hook.

var miniMaxQuota = regexp.MustCompile(`(?i)insufficient|balance|credit|quota|exhaust|limit|余额|积分|额度|不足|用完|上限`)

func init() { customExecutors[catalog.ExecutorMiniMaxCode] = (*HTTPExecutor).executeMiniMaxCode }

func (e *HTTPExecutor) executeMiniMaxCode(ctx context.Context, call port.UpstreamCall) (*port.UpstreamResponse, error) {
	if call.Action == port.ActionListModels {
		return e.miniMaxCodeModels(ctx, call)
	}
	var body map[string]any
	if json.Unmarshal(call.Body, &body) != nil || body == nil {
		return errorResponse(http.StatusBadRequest, "invalid request body"), nil
	}
	miniMaxCodeThinking(call.Model, call.ClientBody, body)
	if m, ok := body["model"].(string); ok {
		body["model"] = strings.TrimSpace(agThinkingSuffix.ReplaceAllString(m, ""))
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	call.Body, call.Bearer = raw, true
	if !call.Lease {
		resp, err := e.sendMiniMaxCode(ctx, call)
		if err != nil {
			return nil, err
		}
		return miniMaxQuotaResponse(resp), nil
	}

	// Lease connections store no token: borrow one per request, and take a
	// fresh lease once when upstream rejects it.
	m, dir := leaseManagerOf(call)
	for attempt := 0; ; attempt++ {
		if call.Secret, err = m.token(ctx, dir, e.now()); err != nil {
			return nil, err
		}
		resp, err := e.sendMiniMaxCode(ctx, call)
		if err != nil {
			return nil, err
		}
		if resp.Status != http.StatusUnauthorized || attempt > 0 {
			return miniMaxQuotaResponse(resp), nil
		}
		resp.Body.Close()
		m.invalidate(call.Secret)
	}
}

func (e *HTTPExecutor) sendMiniMaxCode(ctx context.Context, call port.UpstreamCall) (*port.UpstreamResponse, error) {
	// The gateway may hold the headers back until generation has finished.
	ctx, cancel := context.WithCancel(ctx)
	timeout := time.Duration(envInt("MINIMAX_CODE_RESPONSE_HEADERS_TIMEOUT_MS", envInt("FETCH_CONNECT_TIMEOUT_MS", 60_000))) * time.Millisecond
	timer := time.AfterFunc(timeout, cancel)
	resp, err := e.sendWithRetry(ctx, call, defaultRetry, func() (*http.Request, error) {
		req, err := e.httpRequest(ctx, call)
		if err != nil {
			return nil, err
		}
		_, offset := e.now().Zone()
		req.Header.Set("x-api-key", "sk-xxx")
		req.Header.Set("X-Mavis-Timezone-Offset", strconv.Itoa(offset))
		if req.Header.Get("X-Mavis-Session-Id") == "" {
			req.Header.Set("X-Mavis-Session-Id", copilotRequestID())
		}
		return req, nil
	})
	inTime := timer.Stop()
	if err != nil {
		cancel()
		if !inTime {
			err = errors.New("fetch connect timeout")
		}
		return nil, err
	}
	out := upstreamResponse(resp)
	out.Body = &cancelBody{ReadCloser: resp.Body, cancel: cancel}
	return out, nil
}

// cancelBody releases the request context once the body is closed.
type cancelBody struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (b *cancelBody) Close() error {
	defer b.cancel()
	return b.ReadCloser.Close()
}

// miniMaxXHigh lists the models with known levels that include xhigh.
var miniMaxXHigh = map[string]bool{"minimax-m4": true, "minimax-m3.1-flash": true, "minimax-m3.1-flash-preview": true,
	"minimax-m2.7": true, "minimax-m2.7-highspeed": true}

func miniMaxCodeThinking(model string, client, body map[string]any) {
	m := strings.ToLower(strings.TrimSpace(agThinkingSuffix.ReplaceAllString(model, "")))
	// Only M3 can switch thinking off, and it does not advertise xhigh. The
	// generic *minimax-m3* pattern gives unlisted M3 variants the same switch.
	canDisable := strings.HasPrefix(m, "minimax-m3") && !strings.HasPrefix(m, "minimax-m3.1-flash")
	translator.ApplyClaudeAdaptive(model, client, body, translator.ClaudeAdaptive{CanDisable: canDisable, XHigh: miniMaxXHigh[m]})
}

// miniMaxQuotaResponse mirrors normalizeQuotaResponse: a 402/403 that names
// the balance becomes a 429 so that the next account is tried; any other 403
// is a real auth refusal and passes through.
func miniMaxQuotaResponse(resp *port.UpstreamResponse) *port.UpstreamResponse {
	if resp.Status != http.StatusPaymentRequired && resp.Status != http.StatusForbidden {
		return resp
	}
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	resp.Body.Close()
	resp.Body = io.NopCloser(bytes.NewReader(b))
	if !miniMaxQuota.Match(b) {
		return resp
	}
	var msg any = strings.TrimSpace(string(b))
	var v map[string]any
	if json.Unmarshal(b, &v) == nil {
		for _, c := range []any{asMapAny(v["error"])["message"], v["message"], v["msg"], asMapAny(v["base_resp"])["status_msg"]} {
			if c != nil {
				msg = c
				break
			}
		}
	}
	out, _ := json.Marshal(map[string]any{"type": "error", "error": map[string]any{
		"type": "rate_limit_error", "message": "usage limit reached: " + jsString(msg)}})
	resp.Status, resp.ContentType, resp.Body = http.StatusTooManyRequests, "application/json", io.NopCloser(bytes.NewReader(out))
	return resp
}

// miniMaxCodeModels reads the public model catalog of the site.
func (e *HTTPExecutor) miniMaxCodeModels(ctx context.Context, call port.UpstreamCall) (*port.UpstreamResponse, error) {
	region := "en"
	if call.Provider.ID == "minimax-code" {
		region = "cn"
	}
	u := strings.TrimSuffix(call.Provider.BaseURL, "/llm/v1/messages") + "/models?region=" + region + "&buildEnv=prod"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := e.send(ctx, call, req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return upstreamResponse(resp), nil
	}
	defer resp.Body.Close()
	var raw any
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&raw); err != nil {
		return errorResponse(http.StatusBadGateway, "invalid model list"), nil
	}
	models := parseMiniMaxCodeModels(raw)
	if len(models) == 0 {
		return errorResponse(http.StatusBadGateway, "empty model list"), nil
	}
	return jsonResult(map[string]any{"data": models})
}

// parseMiniMaxCodeModels is the "minimax-code" filter of suggested-models:
// chat models of provider "minimax", largest context first.
func parseMiniMaxCodeModels(raw any) []any {
	if m := asMapAny(raw); m != nil {
		if v := firstAny(m["data"], m["models"]); v != nil {
			raw = v
		}
	}
	if list, ok := raw.([]any); ok && len(list) > 0 {
		raw = list[0]
	}
	providers, _ := asMapAny(raw)["providers"].([]any)
	var out []any
	for _, p := range providers {
		if asMapAny(p)["providerId"] != "minimax" {
			continue
		}
		models := asMapAny(asMapAny(asMapAny(p)["config"])["models"])
		ids := make([]string, 0, len(models))
		for id := range models {
			ids = append(ids, id)
		}
		slices.Sort(ids) // JSON object order is lost: ties are listed by id
		for _, id := range ids {
			m := asMapAny(models[id])
			if strings.TrimSpace(id) == "" || m == nil {
				continue
			}
			entry := map[string]any{"id": id, "name": firstNonEmpty(jsString(m["name"]), id)}
			context := asMapAny(m["limit"])["context"]
			n, ok := context.(float64)
			if s, isText := context.(string); !ok && isText {
				n, _ = strconv.ParseFloat(strings.TrimSpace(s), 64)
			}
			if n > 0 {
				entry["contextLength"] = n
			}
			out = append(out, entry)
		}
		break
	}
	size := func(v any) float64 { n, _ := v.(map[string]any)["contextLength"].(float64); return n }
	slices.SortStableFunc(out, func(a, b any) int { return int(size(b) - size(a)) })
	return out
}
