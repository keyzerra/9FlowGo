package upstream

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/keyzerra/9FlowGo/internal/application/port"
)

// Port of 9router open-sse/executors/xiaomi-mimo.js — v2.6 models route to
// the MiMo account service (weekly quota) when a desktop session exists,
// else the default cloud API path (sk- key).

var mimoAccountModels = map[string]bool{"mimo-v2.6-pro": true, "mimo-v2.6-flash": true, "mimo-v2.6-pro-ultraspeed": true}

func init() { providerHooks["xiaomi-mimo"] = (*HTTPExecutor).executeMimo }

func mimoBareModel(m string) string {
	if i := strings.Index(m, "/"); i >= 0 {
		return m[i+1:]
	}
	return m
}

func (e *HTTPExecutor) executeMimo(ctx context.Context, call port.UpstreamCall) (*port.UpstreamResponse, error) {
	if !mimoAccountModels[mimoBareModel(call.Model)] {
		return nil, errUseDefault
	}
	cookie, _ := e.MimoAccountCookie(ctx, call)
	if cookie == "" {
		return nil, errUseDefault
	}
	resp, err := e.mimoAccountRequest(ctx, call, cookie)
	if err != nil || resp.Status != http.StatusUnauthorized {
		return resp, err
	}
	resp.Body.Close()
	InvalidateMimoAccountCookieCache()
	if fresh, _ := e.MimoAccountCookie(ctx, call); fresh != "" {
		return e.mimoAccountRequest(ctx, call, fresh)
	}
	return nil, errUseDefault
}

func (e *HTTPExecutor) mimoAccountRequest(ctx context.Context, call port.UpstreamCall, cookie string) (*port.UpstreamResponse, error) {
	var body map[string]any
	if err := json.Unmarshal(call.Body, &body); err != nil {
		return errorResponse(http.StatusBadRequest, "invalid request body"), nil
	}
	orig := shallowCopy(body)
	StripUnsupportedParams("xiaomi-mimo", call.Model, body)
	// Bridge reasoning_effort to output_config.effort (MiMo Desktop behavior).
	raw := firstAny(body["reasoning_effort"], orig["reasoning_effort"], asMapAny(orig["output_config"])["effort"])
	if raw != nil {
		delete(body, "reasoning_effort")
		norm := strings.ToLower(jsString(raw))
		if norm == "xhigh" {
			norm = "high"
		}
		oc := shallowCopy(asMapAny(body["output_config"]))
		if oc == nil {
			oc = map[string]any{}
		}
		oc["effort"] = norm
		body["output_config"] = oc
	}
	if body["temperature"] == nil {
		body["temperature"] = 1.0
	}
	if body["top_p"] == nil {
		body["top_p"] = 0.95
	}
	b, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	u := ResolveMimoServerBase(psdString(call, "region")) + "/api/route/chat/completions"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if call.Stream {
		req.Header.Set("Accept", "text/event-stream")
	} else {
		req.Header.Set("Accept", "application/json")
	}
	req.Header.Set("User-Agent", MimoAPIUA)
	req.Header.Set("Cookie", cookie)
	resp, err := e.send(ctx, call, req)
	if err != nil {
		return nil, err
	}
	return upstreamResponse(resp), nil
}
