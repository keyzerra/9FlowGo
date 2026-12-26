package upstream

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/keyzerra/9FlowGo/internal/application/port"
)

// Port of 9router open-sse/executors/chatgpt.js — "Sign in with ChatGPT"
// plan usage on the public Responses API. It is the default Responses
// transport with a sanitised body (the plan endpoint rejects several
// parameters and hosted tool types) and a plan-scope gate.
//
// Provider is a plain OpenAI-Responses catalog entry (see providers_more.go);
// the hook only engages for that provider id.

func init() { providerHooks["chatgpt"] = (*HTTPExecutor).executeChatGPT }

// chatgptPlanScope is CHATGPT_PLAN_SCOPE in config/chatgpt.js.
const chatgptPlanScope = "chatgpt.tokens.use.direct"

// chatgptOmitFields is OMIT_FIELDS: params the plan endpoint rejects.
var chatgptOmitFields = []string{
	"background", "conversation", "max_output_tokens", "max_tokens", "max_completion_tokens",
	"max_tool_calls", "metadata", "moderation", "multi_agent", "prompt",
	"prompt_cache_retention", "safety_identifier", "temperature", "top_logprobs",
	"top_p", "truncation", "user", "previous_response_id",
}

// chatgptHostedTools are server-side tools the plan endpoint runs itself.
var chatgptHostedTools = map[string]bool{"web_search": true, "web_search_preview": true}

// chatgptClientTools are the only client tools that stay usable; they move
// into an additional_tools input item.
var chatgptClientTools = map[string]bool{"function": true, "custom": true}

// errChatGPTInvalidTools marks a body the plan endpoint rejects outright.
var errChatGPTInvalidTools = errors.New("invalid ChatGPT tools")

// hasChatGPTPlanScope mirrors hasChatGptPlanScope(scopes): the stored token
// must carry the direct-plan scope.
func hasChatGPTPlanScope(value any) bool {
	list, ok := value.([]any)
	if !ok {
		return false
	}
	for _, s := range list {
		if v, ok := s.(string); ok && v == chatgptPlanScope {
			return true
		}
	}
	return false
}

// chatgptSanitizeTools mirrors sanitizeTools: keep only hosted and client
// tool types, flatten namespace wrappers, reject non-object entries.
func chatgptSanitizeTools(tools any, depth int) ([]any, error) {
	if depth > 5 {
		return nil, errChatGPTInvalidTools
	}
	list, ok := tools.([]any)
	if !ok {
		return nil, errChatGPTInvalidTools
	}
	out := make([]any, 0, len(list))
	for _, item := range list {
		obj, ok := item.(map[string]any)
		if !ok {
			return nil, errChatGPTInvalidTools
		}
		typ := jsString(obj["type"])
		if typ == "namespace" {
			sub, err := chatgptSanitizeTools(obj["tools"], depth+1)
			if err != nil {
				return nil, err
			}
			out = append(out, sub...)
			continue
		}
		if chatgptHostedTools[typ] || chatgptClientTools[typ] {
			out = append(out, obj)
		}
	}
	return out, nil
}

// prepareChatGPTRequest mirrors prepareChatGptRequest(model, source).
func prepareChatGPTRequest(model string, source map[string]any) (map[string]any, error) {
	body := map[string]any{}
	for k, v := range source {
		if strings.HasPrefix(k, "_") {
			continue
		}
		body[k] = v
	}
	body["model"] = model
	body["store"] = false
	body["stream"] = true
	for _, key := range chatgptOmitFields {
		delete(body, key)
	}

	var input []any
	switch v := body["input"].(type) {
	case string:
		input = []any{map[string]any{"role": "user", "content": v}}
	case []any:
		input = make([]any, 0, len(v))
		for _, it := range v {
			obj, ok := it.(map[string]any)
			if !ok {
				input = append(input, it)
				continue
			}
			item := map[string]any{}
			for k, val := range obj {
				item[k] = val
			}
			if jsString(item["type"]) == "additional_tools" {
				tools, err := chatgptSanitizeTools(item["tools"], 0)
				if err != nil {
					return nil, err
				}
				item["tools"] = tools
			}
			if jsString(item["role"]) == "system" {
				item["role"] = "developer"
			}
			input = append(input, item)
		}
	default:
		input = []any{}
	}
	body["input"] = input

	if raw, present := body["tools"]; present {
		supported, err := chatgptSanitizeTools(raw, 0)
		if err != nil {
			return nil, err
		}
		kept, client := []any{}, []any{}
		for _, t := range supported {
			obj, _ := t.(map[string]any)
			if obj != nil && chatgptClientTools[jsString(obj["type"])] {
				client = append(client, t)
			} else {
				kept = append(kept, t)
			}
		}
		body["tools"] = kept
		if len(client) > 0 {
			body["input"] = append([]any{map[string]any{"type": "additional_tools", "role": "developer", "tools": client}}, input...)
		}
	}
	return body, nil
}

// executeChatGPT mirrors ChatGptExecutor.execute: gate on the plan scope,
// sanitise the request (401-style 400 on unusable tools) and dispatch on the
// default Responses transport.
func (e *HTTPExecutor) executeChatGPT(ctx context.Context, call port.UpstreamCall) (*port.UpstreamResponse, error) {
	if !hasChatGPTPlanScope(psd(call)["scopes"]) {
		return errorResponse(http.StatusForbidden, "ChatGPT plan usage has not been authorized. Sign in again and allow plan usage."), nil
	}
	var source map[string]any
	if json.Unmarshal(call.Body, &source) != nil {
		source = map[string]any{}
	}
	body, err := prepareChatGPTRequest(call.Model, source)
	if err != nil {
		return errorResponse(http.StatusBadRequest, "This request contains unsupported ChatGPT input or tools. Check the ChatGPT preview limitations."), nil
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return errorResponse(http.StatusBadRequest, "This request contains unsupported ChatGPT input or tools. Check the ChatGPT preview limitations."), nil
	}
	call.Body = raw
	call.Stream = true
	call.Bearer = true

	u, err := resolveURL(call)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("User-Agent", "9flow-go")
	if call.Secret != "" {
		req.Header.Set("Authorization", "Bearer "+call.Secret)
	}
	resp, err := e.send(ctx, call, req)
	if err != nil {
		return nil, err
	}
	return upstreamResponse(resp), nil
}
