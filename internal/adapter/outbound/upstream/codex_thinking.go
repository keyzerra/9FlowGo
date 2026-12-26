package upstream

import (
	"encoding/json"
	"regexp"
	"sort"
	"strings"

	"github.com/keyzerra/9FlowGo/internal/application/port"
)

// Port of 9router open-sse/services/codexThinkingStore.js: encrypted Responses
// reasoning is remembered per visible history prefix and put back in front of
// the same assistant turn when a lossy client (Chat, Claude) sends it again.

const (
	responsesAnchorKind   = "responses-turn"
	responsesRejectedKind = "responses-rejected"
	nativeThinkingChars   = 32 * 1024 * 1024
	legacyEncryptedField  = "reasoning_encrypted_content"
)

var (
	grokReasoningItem = regexp.MustCompile(`(?i)^(?:tco_|rs_[\da-f]{8}-(?:[\da-f]{4}-){3}[\da-f]{12}$)`)
	base64URLValue    = regexp.MustCompile(`^[\w-]+={0,2}$`)
)

type responsesAnchor struct {
	Items     []map[string]any `json:"items"`
	Signature any              `json:"signature,omitempty"`
}

// nativeEnvelope checks the transport shape of a Codex value (Fernet-like
// envelope), not its authenticity.
func nativeEnvelope(v string) bool {
	if !strings.HasPrefix(v, codexPrefix) || !base64URLValue.MatchString(v) {
		return false
	}
	chars := len(v)
	if strings.HasSuffix(v, "==") {
		chars -= 2
	} else if strings.HasSuffix(v, "=") {
		chars--
	}
	if chars%4 == 1 || (chars != len(v) && len(v)%4 != 0) {
		return false
	}
	size := chars*3/4 - (1 + 8 + 16 + 32)
	return size > 0 && size%16 == 0
}

func canKeepReasoning(value any, scope *ThinkingScope, itemID any) bool {
	if !scope.AllowHistory || (!scope.Native && !scope.Replay) {
		return false
	}
	limit := maxFrameChars
	if scope.Native && scope.Codex {
		limit = nativeThinkingChars
	}
	if !isSignature(value, limit) {
		return false
	}
	sig := value.(string)
	if scope.Codex && scope.Capture && readThinking(responsesRejectedKind, []any{scope.Owner, scope.ConnectionID, digest(sig)}) != nil {
		return false
	}
	if known, ok := IssuerMatches(value, scope, limit).(bool); ok {
		return known
	}
	if !scope.Native {
		return false
	}
	grok := grokReasoningItem.MatchString(tsString(itemID))
	if !scope.Codex {
		return !strings.HasPrefix(sig, codexPrefix) && (!grok || scope.Policy.Protocol == "grok")
	}
	return !grok && nativeEnvelope(sig)
}

func isResponsesCall(item map[string]any) bool {
	t := tsString(item["type"])
	return t == "function_call" || t == "custom_tool_call"
}

func isResponsesCallOutput(item map[string]any) bool {
	t := tsString(item["type"])
	return t == "function_call_output" || t == "custom_tool_call_output"
}

// responsesItemHash covers only fields that survive a client round trip.
func responsesItemHash(item map[string]any) string {
	if item == nil {
		return ""
	}
	typ := tsString(item["type"])
	if id := tsString(item["call_id"]); isResponsesCall(item) && id != "" {
		args := item["arguments"]
		if args == nil {
			args = item["input"]
		}
		if s, ok := args.(string); ok {
			var v any
			if json.Unmarshal([]byte(s), &v) == nil {
				args = v
			}
		}
		return digest([]any{typ, id, item["name"], args})
	}
	if isResponsesCallOutput(item) {
		return digest([]any{typ, item["call_id"], item["output"]})
	}
	role := tsString(item["role"])
	if role != "user" && role != "assistant" {
		return digest(item)
	}
	switch c := item["content"].(type) {
	case string:
		if c != "" {
			return digest([]any{role, c})
		}
	case []any:
		if len(c) == 0 {
			return ""
		}
		parts := make([]any, len(c))
		for i, p := range c {
			parts[i] = p
			if s, ok := tsMap(p)["text"].(string); ok {
				parts[i] = s
			}
		}
		if len(parts) == 1 {
			return digest([]any{role, parts[0]})
		}
		return digest([]any{role, parts})
	}
	return ""
}

func supportsCallSignature(item map[string]any) bool {
	return isResponsesCall(item) || tsString(item["type"]) == "mcp_approval_request"
}

// opaqueReasoning is the item's signed value (nil when absent or empty).
func opaqueReasoning(item map[string]any) any {
	if tsString(item["type"]) == "reasoning" {
		return firstAny(item["encrypted_content"], item["signature"])
	}
	if supportsCallSignature(item) {
		return firstAny(item["thought_signature"])
	}
	return nil
}

func rememberReasoning(items map[int]map[string]any, scope *ThinkingScope) {
	order := make([]int, 0, len(items))
	for i := range items {
		order = append(order, i)
	}
	sort.Ints(order)
	prefix := scope.Prefix
	var changes []thinkingChange
	var pending []map[string]any
	seen := map[string]bool{}
	for _, i := range order {
		item := items[i]
		value := opaqueReasoning(item)
		signed := isSignature(value)
		if value != nil && !signed {
			return
		}
		if signed {
			sig := value.(string)
			if IssuerMatches(value, scope) == false || seen[sig] {
				return
			}
			seen[sig] = true
			changes = append(changes, thinkingChange{Kind: thinkingIssuerKind, ID: digest(sig),
				Value: map[string]any{"owner": scope.Owner, "provider": scope.Provider}})
			if tsString(item["type"]) == "reasoning" {
				pending = append(pending, item)
			}
		}
		if prefix == "" || (!isResponsesCall(item) && tsString(item["role"]) != "assistant") {
			continue
		}
		marker := responsesItemHash(item)
		if marker == "" {
			return
		}
		prefix = digest([]any{prefix, marker})
		var signature any
		if signed && isResponsesCall(item) {
			signature = value
		}
		if len(pending) > 0 || signature != nil {
			changes = append(changes, thinkingChange{Kind: responsesAnchorKind, ID: prefix, Value: responsesAnchor{Items: pending, Signature: signature}})
			pending = nil
		} else if scope.Policy.Scope != "session" && readThinking(responsesAnchorKind, prefix) != nil {
			changes = append(changes, thinkingChange{Kind: responsesAnchorKind, ID: prefix})
		}
	}
	writeThinking(changes)
}

// CaptureReasoning mirrors captureReasoning: remember the encrypted reasoning
// of a completed Responses turn while it streams to the client.
func CaptureReasoning(resp *port.UpstreamResponse, scope *ThinkingScope) *port.UpstreamResponse {
	if scope == nil || !scope.TrackIssuer {
		return resp
	}
	items := map[int]map[string]any{}
	return ObserveThinking(resp, func(ev map[string]any, isJSON bool, typ string) bool {
		if !isEmptyJS(ev["error"]) || tsBool(ev["done"]) || typ == "response.failed" || typ == "response.incomplete" {
			return false
		}
		if item := tsMap(ev["item"]); typ == "response.output_item.done" && item != nil {
			index := len(items)
			if ev["output_index"] != nil {
				i, ok := tsIntOK(ev["output_index"])
				if !ok {
					return false
				}
				index = i
			}
			if index < 0 || index >= maxThinkingItems {
				return false
			}
			items[index] = item
		}
		if !isJSON && typ != "response.completed" && typ != "response.done" {
			return true
		}
		result := ev
		if !isJSON {
			result = tsMap(ev["response"])
		}
		if result == nil || !isEmptyJS(result["error"]) {
			return false
		}
		if st := tsString(result["status"]); st != "" && st != "completed" {
			return false
		}
		if out, ok := result["output"].([]any); ok {
			if len(out) > maxThinkingItems {
				return false
			}
			for i, x := range out {
				item := tsMap(x)
				if _, has := items[i]; item != nil && (!has || opaqueReasoning(item) != nil) {
					items[i] = item
				}
			}
		}
		rememberReasoning(items, scope)
		return false
	})
}

func replayReasoningItem(item map[string]any, scope *ThinkingScope) map[string]any {
	if !scope.Codex {
		return tsCopy(item)
	}
	summary, ok := item["summary"].([]any)
	if !ok {
		summary = []any{}
	}
	return map[string]any{"type": item["type"], "encrypted_content": item["encrypted_content"], "summary": summary}
}

// PrepareReasoningInput mirrors prepareReasoningInput: drop reasoning this
// account cannot decrypt and restore what a lossy client left out. It advances
// scope.Prefix to the end of the request.
func PrepareReasoningInput(input []any, scope *ThinkingScope, body map[string]any) []any {
	if scope == nil {
		return input
	}
	outputs, present := map[string]bool{}, map[any]bool{}
	if scope.Translated && scope.Replay {
		for _, x := range input {
			item := tsMap(x)
			if isResponsesCallOutput(item) {
				outputs[tsString(item["call_id"])] = true
			}
			if v := opaqueReasoning(item); v != nil {
				present[v] = true
			}
		}
	}
	prefix := ""
	if scope.Translated && scope.Capture {
		prefix = HistorySeed(scope, body)
	}
	result := make([]any, 0, len(input))
	hasReasoning := false
	for _, x := range input {
		item := tsMap(x)
		typ := tsString(item["type"])
		if typ == "reasoning" {
			value := opaqueReasoning(item)
			enc, sig := firstAny(item["encrypted_content"]), firstAny(item["signature"])
			summary, _ := item["summary"].([]any)
			switch {
			case value != nil && canKeepReasoning(value, scope, item["id"]) && (!scope.Codex || enc != nil) &&
				(sig == nil || enc == nil || canKeepReasoning(sig, scope, nil)):
				result = append(result, replayReasoningItem(item, scope))
				hasReasoning = true
			case !scope.Codex && value == nil && isEmptyJS(item[legacyEncryptedField]) && isEmptyJS(thoughtValue(item)):
				result = append(result, item)
			case len(summary) > 0:
				result = append(result, map[string]any{"type": typ, "summary": summary})
			}
			continue
		}
		if thoughtTypes[typ] {
			continue
		}
		clean := x
		if item != nil && (!isEmptyJS(item["role"]) || supportsCallSignature(item)) {
			c := tsCopy(item)
			for _, f := range privateReasoningFields {
				delete(c, f)
			}
			if v := opaqueReasoning(item); !scope.Codex && v != nil && canKeepReasoning(v, scope, nil) {
				c["thought_signature"] = v
			}
			if parts, ok := item["content"].([]any); ok && tsString(item["role"]) == "assistant" {
				kept := make([]any, 0, len(parts))
				for _, p := range parts {
					if !thoughtTypes[tsString(tsMap(p)["type"])] {
						kept = append(kept, p)
					}
				}
				if len(kept) == 0 && len(parts) > 0 {
					continue
				}
				c["content"] = kept
			}
			clean = c
		}
		if prefix != "" {
			marker := responsesItemHash(item)
			if marker == "" {
				prefix = ""
			} else {
				prefix = digest([]any{prefix, marker})
				matched := tsString(item["role"]) == "assistant"
				if isResponsesCall(item) {
					matched = outputs[tsString(item["call_id"])]
				}
				if matched && !hasReasoning && scope.Replay {
					if saved, ok := readThinking(responsesAnchorKind, prefix).(responsesAnchor); ok && replayable(saved, scope, present) {
						if n := len(result); n > 0 && len(saved.Items) > 0 {
							if last := tsMap(result[n-1]); tsString(last["type"]) == "reasoning" && opaqueReasoning(last) == nil {
								result = result[:n-1]
							}
						}
						for _, r := range saved.Items {
							result = append(result, replayReasoningItem(r, scope))
							present[opaqueReasoning(r)] = true
						}
						if isResponsesCall(item) && saved.Signature != nil && !scope.Codex && IssuerMatches(saved.Signature, scope) == true {
							tsMap(clean)["thought_signature"] = saved.Signature
						}
					}
				}
			}
		}
		hasReasoning = false
		result = append(result, clean)
	}
	scope.Prefix = prefix
	return result
}

func replayable(saved responsesAnchor, scope *ThinkingScope, present map[any]bool) bool {
	for _, r := range saved.Items {
		if v := opaqueReasoning(r); present[v] || !canKeepReasoning(v, scope, r["id"]) {
			return false
		}
	}
	return true
}

// RejectReasoningInput mirrors rejectReasoningInput: remember which encrypted
// values this account refused. Other accounts keep their own history.
func RejectReasoningInput(input []any, scope *ThinkingScope) {
	if scope == nil || !scope.Capture || !scope.Codex {
		return
	}
	var changes []thinkingChange
	for _, x := range input {
		item := tsMap(x)
		if tsString(item["type"]) != "reasoning" || !isSignature(item["encrypted_content"], nativeThinkingChars) {
			continue
		}
		changes = append(changes, thinkingChange{Kind: responsesRejectedKind,
			ID: []any{scope.Owner, scope.ConnectionID, digest(item["encrypted_content"])}, Value: true})
	}
	writeThinking(changes)
}
