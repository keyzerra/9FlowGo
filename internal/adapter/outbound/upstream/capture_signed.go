package upstream

import (
	"encoding/json"

	"github.com/keyzerra/9FlowGo/internal/application/port"
)

// CaptureSignedTurns replays a chat/OpenAI or Gemini upstream stream and records
// the turn's signing fields for replay. Mirrors captureSignedTurns in
// thoughtSignatureStore.js. One reader, no tee: the body is bound to its stream
// only, and the returned response still carries the original bytes.
func CaptureSignedTurns(resp *port.UpstreamResponse, scope *ThinkingScope) *port.UpstreamResponse {
	if scope == nil || !scope.Capture || scope.Prefix == "" || (!scope.Gemini && scope.Policy.Adapter != "chat") {
		return resp
	}
	message := map[string]any{"role": "assistant"}
	if scope.Gemini {
		message = map[string]any{"role": "model", "parts": []any{}}
	}
	return ObserveThinking(resp, func(ev map[string]any, isJSON bool, _ string) bool {
		if scope.Gemini {
			return captureGeminiEvent(scope, message, ev, isJSON)
		}
		return captureChatEvent(scope, message, ev, isJSON)
	})
}

func captureChatEvent(scope *ThinkingScope, message map[string]any, ev map[string]any, isJSON bool) bool {
	if tsBool(ev["error"]) || tsBool(ev["done"]) {
		return false
	}
	choices, ok := ev["choices"].([]any)
	if !ok || len(choices) == 0 {
		return true
	}
	if len(choices) != 1 {
		return false
	}
	choice := tsMap(choices[0])
	if choice == nil {
		return false
	}
	if idx, ok := tsIntOK(choice["index"]); ok && idx > 0 {
		return false
	}
	if delta := tsMap(choice["delta"]); delta != nil && !mergeChatDelta(message, delta) {
		return false
	}
	detailLen := 0
	if d, ok := message[reasoningDetails].([]any); ok {
		detailLen = len(d)
	}
	blockLen := 0
	if b, ok := message[thinkingBlocks].([]any); ok {
		blockLen = len(b)
	}
	if detailLen+blockLen > maxThinkingItems {
		return false
	}
	if !isJSON && tsString(choice["finish_reason"]) == "" {
		return true
	}
	reason := tsString(choice["finish_reason"])
	if reason == "" || reason == "stop" || reason == "tool_calls" {
		// Spread choice.message (if present) onto the accumulated message.
		for k, v := range tsMap(choice["message"]) {
			message[k] = v
		}
		message["role"] = "assistant"
		rememberTurn(scope, message)
	}
	return false
}

func captureGeminiEvent(scope *ThinkingScope, message map[string]any, ev map[string]any, isJSON bool) bool {
	if tsBool(ev["error"]) || tsBool(ev["done"]) {
		return false
	}
	root := tsMap(ev["response"])
	if root == nil {
		root = ev
	}
	candidates, _ := root["candidates"].([]any)
	if len(candidates) == 0 {
		return true
	}
	if len(candidates) != 1 {
		return false
	}
	candidate := tsMap(candidates[0])
	if candidate == nil {
		return false
	}
	if idx, ok := tsIntOK(candidate["index"]); ok && idx > 0 {
		return false
	}
	parts, _ := message["parts"].([]any)
	content := tsMap(candidate["content"])
	contentParts, _ := content["parts"].([]any)
	partList := make([]any, len(parts))
	copy(partList, parts)
	for _, raw := range contentParts {
		part := tsMap(raw)
		if part == nil {
			continue
		}
		if len(partList) > 0 {
			last := tsMap(partList[len(partList)-1])
			if last != nil && isString(part["text"]) && isString(last["text"]) && thoughtValue(part) == nil &&
				thoughtValue(last) == nil && tsBool(last["thought"]) == tsBool(part["thought"]) &&
				part["functionCall"] == nil && last["functionCall"] == nil {
				last["text"] = tsString(last["text"]) + tsString(part["text"])
				continue
			}
		}
		partList = append(partList, part)
		if len(partList) > maxThinkingItems {
			return false
		}
	}
	message["parts"] = partList
	if !tsBool(candidate["finishReason"]) && !isJSON {
		return true
	}
	finish := tsString(candidate["finishReason"])
	if finish == "" || finish == "STOP" {
		rememberTurn(scope, message)
	}
	return false
}

func isString(v any) bool {
	_, ok := v.(string)
	return ok
}

// rememberTurn persists one completed assistant/model turn under its visible
// marker id, writing the captured signing payload (or a null tombstone).
func rememberTurn(scope *ThinkingScope, msg map[string]any) {
	if scope == nil || scope.Prefix == "" {
		return
	}
	visible := turnMarker(msg, scope.Gemini)
	if visible == nil {
		return
	}
	id := digest([]any{scope.Prefix, visible})
	var captured *turnPayload
	if scope.Gemini {
		captured = geminiPayload(msg)
	} else {
		captured = chatPayload(msg, scope.Policy)
	}
	if captured == nil {
		if readThinking(thinkingTurnKind, id) != nil {
			writeThinking([]thinkingChange{{Kind: thinkingTurnKind, ID: id, Value: nil}})
		}
		return
	}
	if len(captured.Signatures) > maxThinkingItems {
		return
	}
	if b, _ := json.Marshal(captured); len(b) > maxFrameChars {
		return
	}
	changes, ok := issuerChanges(captured.Signatures, scope)
	if !ok {
		return
	}
	changes = append(changes, thinkingChange{Kind: thinkingTurnKind, ID: id, Value: captured})
	writeThinking(changes)
}

func mergeDetails(details []any, incoming []any) bool {
	for _, raw := range incoming {
		part := tsMap(raw)
		if part == nil || isArray(raw) {
			return false
		}
		index := -1
		if i, ok := tsIntOK(part["index"]); ok {
			index = i
		}
		found := -1
		if index >= 0 {
			for j := range details {
				cur := tsMap(details[j])
				if cur == nil {
					continue
				}
				ci, _ := tsIntOK(cur["index"])
				if ci == index && (part["type"] == nil || cur["type"] == nil || cur["type"] == part["type"]) &&
					(part["id"] == nil || cur["id"] == nil || cur["id"] == part["id"]) {
					found = j
					break
				}
			}
		}
		if found < 0 {
			if len(details) >= maxThinkingItems {
				return false
			}
			details = append(details, deepCopyV(part))
			continue
		}
		current := tsMap(details[found])
		merged := tsCopy(current)
		for k, v := range part {
			if v != nil {
				merged[k] = v
			}
		}
		for _, key := range detailDeltaFields {
			if s, ok := part[key].(string); ok {
				merged[key] = tsString(current[key]) + s
			}
		}
		details[found] = merged
	}
	return true
}

var detailDeltaFields = []string{"text", "signature", "data", "summary"}

// mergeChatDelta folds one OpenAI chat delta into the accumulated message.
func mergeChatDelta(message, delta map[string]any) bool {
	// reasoning_signature (concat)
	if s := tsString(delta["reasoning_signature"]); s != "" {
		message["reasoning_signature"] = tsString(message["reasoning_signature"]) + s
	}
	// reasoning_opaque (replace + withContent)
	if s := tsString(delta["reasoning_opaque"]); s != "" {
		message["reasoning_opaque"] = s
	}
	// encrypted_content (replace + rejectConflict)
	if s := tsString(delta["encrypted_content"]); s != "" {
		if cur := tsString(message["encrypted_content"]); cur != "" && cur != s {
			return false
		}
		message["encrypted_content"] = s
	}
	if s, ok := delta["content"].(string); ok {
		message["content"] = tsString(message["content"]) + s
	} else if arr, ok := delta["content"].([]any); ok {
		content, _ := message["content"].([]any)
		message["content"] = append(content, arr...)
	}
	if arr, ok := delta[reasoningDetails].([]any); ok {
		details, _ := message[reasoningDetails].([]any)
		if !mergeDetails(details, arr) {
			return false
		}
		message[reasoningDetails] = details
	}
	if arr, ok := delta[thinkingBlocks].([]any); ok {
		blocks, _ := message[thinkingBlocks].([]any)
		message[thinkingBlocks] = append(blocks, arr...)
	}
	for _, raw := range tsSlice(delta["tool_calls"]) {
		part := tsMap(raw)
		if part == nil {
			continue
		}
		calls, _ := message["tool_calls"].([]any)
		index := 0
		if i, ok := tsIntOK(part["index"]); ok {
			index = i
		}
		if index < 0 || index >= maxThinkingItems {
			return false
		}
		var call map[string]any
		if index < len(calls) {
			call = tsMap(calls[index])
		}
		if call == nil {
			call = map[string]any{"function": map[string]any{}}
		}
		if id, ok := part["id"].(string); ok {
			call["id"] = id
		}
		fn := tsMap(call["function"])
		if fn == nil {
			fn = map[string]any{}
		}
		deltaFn := tsMap(part["function"])
		if deltaFn != nil {
			for _, field := range []string{"name", "arguments"} {
				if s, ok := deltaFn[field].(string); ok {
					fn[field] = tsString(fn[field]) + s
				}
			}
		}
		call["function"] = fn
		merged := tsCopy(withToolMetadata(call, map[string]any{}))
		merged = withToolMetadata(merged, mergeToolFields(toolMetadata(call), toolMetadata(part)))
		if index < len(calls) {
			calls[index] = merged
		} else {
			for len(calls) <= index {
				calls = append(calls, nil)
			}
			calls[index] = merged
		}
		message["tool_calls"] = calls
	}
	return true
}

func mergeToolFields(a, b map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range a {
		out[k] = v
	}
	for k, v := range b {
		out[k] = v
	}
	return out
}
