package upstream

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// Port of 9router open-sse/executors/claude.js: the default transport plus
// signed-thinking capture/replay and one retry without restored blocks when
// Anthropic rejects them.

func init() { customExecutors[catalog.ExecutorClaude] = (*HTTPExecutor).executeClaude }

func (e *HTTPExecutor) executeClaude(ctx context.Context, call port.UpstreamCall) (*port.UpstreamResponse, error) {
	var body map[string]any
	if json.Unmarshal(call.Body, &body) != nil || body == nil {
		return e.defaultExecute(ctx, call)
	}
	model := stripClaudeThinkingSuffix(call.Model)
	srcFormat := call.SourceFormat
	if srcFormat == "" {
		srcFormat = call.Provider.Format
	}
	scope := ReasoningScope(ThinkingScopeInput{
		Provider: call.Provider.ID, Model: model, ConnectionID: call.ConnectionID,
		APIKey: call.ClientKey, Headers: call.ClientHeaders, Body: call.ClientBody,
		SourceFormat: srcFormat, TargetFormat: shared.FormatClaude,
		AccountChanged: call.AccountChanged,
	})
	PrepareClaudeTurns(body, scope)

	raw, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	next := call
	next.Body = raw
	next.Provider.Executor = ""
	resp, err := e.executeOnce(ctx, next)
	if err != nil {
		return nil, err
	}
	// One retry without restored thinking on an explicit Anthropic rejection.
	if resp != nil && resp.Status == http.StatusBadRequest && scope != nil &&
		scope.Policy.Recovery == "retry" {
		if recovery := BuildThinkingRecoveryBody(resp, body, scope); recovery != nil {
			AddDefaultThinkingClaude(recovery, scope.Policy.TextOnly)
			raw, err := json.Marshal(recovery)
			if err == nil {
				retry := call
				retry.Body = raw
				retry.Provider.Executor = ""
				if r2, err2 := e.executeOnce(ctx, retry); err2 != nil {
					return nil, err2
				} else {
					resp = r2
				}
			}
		}
	}
	if resp == nil || resp.Status < 200 || resp.Status >= 300 {
		return resp, nil
	}
	storeBlocks := srcFormat != shared.FormatClaude
	return CaptureClaudeThinking(resp, scope, storeBlocks), nil
}

// defaultExecute runs the plain HTTP path for a provider whose custom executor
// is bypassed.
func (e *HTTPExecutor) defaultExecute(ctx context.Context, call port.UpstreamCall) (*port.UpstreamResponse, error) {
	next := call
	next.Provider.Executor = ""
	return e.executeOnce(ctx, next)
}

// stripClaudeThinkingSuffix removes a "model(level)" reasoning suffix.
func stripClaudeThinkingSuffix(model string) string {
	clean := agThinkingSuffix.ReplaceAllString(model, "")
	if clean == "" {
		return model
	}
	return clean
}

// addDefaultThinkingClaude mirrors translator/formats/claude.js addDefaultThinking:
// re-inserts a placeholder thinking block ahead of tool_use content so the
// request remains valid after a restored thinking block was stripped.
func AddDefaultThinkingClaude(body map[string]any, textOnly bool) {
	th, _ := body["thinking"].(map[string]any)
	typ, _ := th["type"].(string)
	if typ != "enabled" && !(textOnly && typ == "adaptive") {
		return
	}
	messages, ok := body["messages"].([]any)
	if !ok || len(messages) == 0 {
		return
	}
	last, _ := messages[len(messages)-1].(map[string]any)
	if last == nil || last["role"] != "user" {
		return
	}
	for i, raw := range messages {
		msg, _ := raw.(map[string]any)
		if msg == nil || msg["role"] != "assistant" {
			continue
		}
		content, ok := msg["content"].([]any)
		if !ok {
			continue
		}
		hasThinking, hasTool := false, false
		for _, b := range content {
			bm, _ := b.(map[string]any)
			switch bm["type"] {
			case "thinking", "redacted_thinking":
				hasThinking = true
			case "tool_use":
				hasTool = true
			}
		}
		if hasThinking || !hasTool {
			continue
		}
		placeholder := map[string]any{"type": "thinking", "thinking": "."}
		if !textOnly {
			placeholder["signature"] = defaultThinkingClaudeSignature
		}
		clone := make(map[string]any, len(msg))
		for k, v := range msg {
			clone[k] = v
		}
		clone["content"] = append([]any{placeholder}, content...)
		messages[i] = clone
	}
	body["messages"] = messages
}
