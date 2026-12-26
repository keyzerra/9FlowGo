package upstream

import (
	"bytes"
	"encoding/json"
	"io"
	"regexp"
	"strings"

	"github.com/keyzerra/9FlowGo/internal/application/port"
)

// Port of 9router/open-sse/services/claudeThinkingStore.js.
//
// Anthropic can reject thinking blocks that were not signed for the exact
// assistant turn. The store binds all signed blocks of a turn to the visible
// history (and its tool-call ids), restores them when a client cannot replay
// them, and removes them again when Anthropic rejects the restored turn.

const claudeTurnKind = "claude-turn"

// StoreClaudeThinking saves the signed blocks of one completed Claude turn.
func StoreClaudeThinking(scope *ThinkingScope, content []any, storeBlocks bool) bool {
	owner := claudeBindingKey(scope)
	if owner == "" || content == nil || len(content) > maxThinkingItems {
		return false
	}
	textOnly := scope != nil && scope.Policy.TextOnly
	values := make([]any, len(content))
	for i, part := range content {
		values[i] = claudeSignedValue(part)
	}
	var changes []thinkingChange
	if !textOnly {
		var ok bool
		changes, ok = issuerChanges(values, scope)
		if !ok {
			return false
		}
	} else {
		changes = []thinkingChange{}
	}
	blocks, blocksOK := collectClaudeBlocks(content, textOnly)
	if scope != nil && scope.Owner != "" {
		scope.Prefix = advanceClaudePrefix(scope.Prefix, "assistant", content)
	}
	ids := claudeToolIDs(content)
	id := claudeTurnID(scope, ids)
	if blocksOK && id != nil {
		changes = append(changes, thinkingChange{Kind: claudeTurnKind, ID: id,
			Value: &claudeTurnPayload{Blocks: blocks, Tools: claudeToolIndexes(content)}})
	} else if id != nil && readThinking(claudeTurnKind, id) != nil {
		changes = append(changes, thinkingChange{Kind: claudeTurnKind, ID: id})
	}
	written := writeThinking(changes)
	return written && blocksOK && id != nil
}

// RestoreClaudeThinking returns the saved blocks for each tool call id.
func RestoreClaudeThinking(scope *ThinkingScope, toolUseIDs []string) []map[string][]map[string]any {
	saved := readClaudeTurn(claudeTurnID(scope, toolUseIDs))
	if saved == nil || saved.Blocks == nil || saved.Tools == nil {
		return nil
	}
	out := make([]map[string][]map[string]any, 0, len(toolUseIDs))
	for i, toolUseID := range toolUseIDs {
		prev := -1
		if i > 0 {
			prev = saved.Tools[i-1]
		}
		max := -1
		if i < len(saved.Tools) {
			max = saved.Tools[i]
		}
		var blocks []map[string]any
		for _, entry := range saved.Blocks {
			if entry.Index > prev && entry.Index < max {
				blocks = append(blocks, entry.Block)
			}
		}
		out = append(out, map[string][]map[string]any{toolUseID: blocks})
	}
	return out
}

// ClaudeSignatureMatch mirrors claudeSignatureMatch(signature, binding).
func ClaudeSignatureMatch(signature any, scope *ThinkingScope) any {
	if !isSignature(signature) {
		return nil
	}
	if scope != nil && !scope.AllowHistory {
		return false
	}
	return IssuerMatches(signature, scope)
}

// PrepareClaudeTurns restores signed thinking blocks into an outgoing body.
func PrepareClaudeTurns(body map[string]any, scope *ThinkingScope) {
	if scope == nil || !scope.Capture {
		return
	}
	messages, ok := body["messages"].([]any)
	if !ok {
		return
	}
	prefix := HistorySeed(scope, body)
	scope.Restored = map[int]RestoredTurn{}
	textOnly := scope.Policy.TextOnly
	active := scope.Replay && tsString(tsMap(body["thinking"])["type"]) != "disabled" &&
		(!textOnly || len(tsSlice(body["tools"])) > 0)
	out := make([]any, len(messages))
	for index, raw := range messages {
		msg := tsMap(raw)
		if msg == nil {
			out[index] = raw
			continue
		}
		prefix = advanceClaudePrefix(prefix, tsString(msg["role"]), msg["content"])
		if !active || prefix == "" || tsString(msg["role"]) != "assistant" {
			out[index] = msg
			continue
		}
		parts, isArray := msg["content"].([]any)
		if !isArray {
			parts = []any{map[string]any{"type": "text", "text": msg["content"]}}
		}
		ids := claudeToolIDs(parts)
		id := claudeTurnID(scopeWithPrefix(scope, prefix), ids)
		saved := readClaudeTurn(id)
		if saved == nil || len(saved.Blocks) == 0 {
			out[index] = msg
			continue
		}
		if textOnly {
			skip := false
			for _, part := range parts {
				if isClaudeThinkingBlock(part) && strings.TrimSpace(tsString(tsMap(part)["thinking"])) != "" {
					skip = true
					break
				}
			}
			if skip {
				out[index] = msg
				continue
			}
		}
		content := []any{}
		for _, part := range parts {
			if !isClaudeThinkingBlock(part) {
				content = append(content, part)
			}
		}
		supplied := []any{}
		for _, part := range parts {
			if value := claudeSignedValue(part); value != nil {
				supplied = append(supplied, value)
			}
		}
		bad := false
		for _, value := range supplied {
			found := false
			for _, entry := range saved.Blocks {
				if signaturesEqual(claudeSignedValue(entry.Block), value) {
					found = true
					break
				}
			}
			if !found {
				bad = true
				break
			}
		}
		if bad {
			out[index] = msg
			continue
		}
		for _, entry := range saved.Blocks {
			if entry.Index > len(content) || (!textOnly && IssuerMatches(claudeSignedValue(entry.Block), scope) == false) {
				bad = true
				break
			}
			content = append(content, nil)
			copy(content[entry.Index+1:], content[entry.Index:])
			content[entry.Index] = entry.Block
		}
		if bad {
			out[index] = msg
			continue
		}
		if len(supplied) == len(saved.Blocks) {
			same := true
			for _, entry := range saved.Blocks {
				if entry.Index >= len(parts) || !signaturesEqual(claudeSignedValue(parts[entry.Index]), claudeSignedValue(entry.Block)) {
					same = false
					break
				}
			}
			if same {
				out[index] = msg
				continue
			}
		}
		scope.Restored[index] = RestoredTurn{ID: id, Blocks: saved.Blocks}
		copyMsg := tsCopy(msg)
		copyMsg["content"] = content
		out[index] = copyMsg
	}
	body["messages"] = out
	scope.Prefix = prefix
}

func scopeWithPrefix(scope *ThinkingScope, prefix string) *ThinkingScope {
	copy := *scope
	copy.Prefix = prefix
	return &copy
}

var thinkingRejectedRE = []*regexp.Regexp{
	regexp.MustCompile(`(?i)invalid\s+[` + "`" + `'"]?signature[` + "`" + `'"]?\s+in\s+[` + "`" + `'"]?thinking[` + "`" + `'"]?\s+block`),
	regexp.MustCompile(`(?i)thinking[` + "`" + `'"]?\s+or\s+[` + "`" + `'"]?redacted_thinking[` + "`" + `'"]?\s+blocks\s+in\s+the\s+latest\s+assistant\s+message\s+cannot\s+be\s+modified`),
}

var rejectedIndexRE = regexp.MustCompile(`messages\.(\d+)\.content`)

// BuildThinkingRecoveryBody strips restored thinking after an explicit
// Anthropic rejection. The response body is buffered and restored for the
// caller (the JS used response.clone()).
func BuildThinkingRecoveryBody(resp *port.UpstreamResponse, body map[string]any, scope *ThinkingScope) map[string]any {
	if scope == nil || claudeBindingKey(scope) == "" || resp == nil {
		return nil
	}
	messages, ok := body["messages"].([]any)
	if !ok {
		return nil
	}
	errorText := ""
	if resp.Body != nil {
		b, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		resp.Body = io.NopCloser(bytes.NewReader(b))
		errorText = string(b)
	}
	matched := false
	for _, re := range thinkingRejectedRE {
		if re.MatchString(errorText) {
			matched = true
			break
		}
	}
	if !matched {
		return nil
	}
	rejectedIndex := -1
	if m := rejectedIndexRE.FindStringSubmatch(errorText); len(m) == 2 {
		rejectedIndex = atoi(m[1])
	}
	var changed []thinkingChange
	out := make([]any, len(messages))
	for index, raw := range messages {
		msg := tsMap(raw)
		if (rejectedIndex >= 0 && rejectedIndex != index) || tsString(msg["role"]) != "assistant" {
			out[index] = raw
			continue
		}
		parts, ok := msg["content"].([]any)
		if !ok {
			out[index] = raw
			continue
		}
		restored := scope.Restored[index]
		var id any
		if scope.Owner != "" {
			id = restored.ID
		} else {
			ids := claudeToolIDs(parts)
			stringIDs := make([]string, len(ids))
			for i, v := range ids {
				stringIDs[i] = v
			}
			id = claudeTurnID(scope, stringIDs)
		}
		stored := restored.Blocks
		if len(stored) == 0 {
			saved := readClaudeTurn(id)
			if saved != nil {
				stored = saved.Blocks
			}
		}
		if len(stored) == 0 {
			out[index] = raw
			continue
		}
		content := []any{}
		for _, block := range parts {
			value := claudeSignedValue(block)
			if value != nil {
				found := false
				for _, entry := range stored {
					if signaturesEqual(claudeSignedValue(entry.Block), value) {
						found = true
						break
					}
				}
				if found {
					continue
				}
			}
			content = append(content, block)
		}
		if len(content) == len(parts) {
			out[index] = raw
			continue
		}
		changed = append(changed, thinkingChange{Kind: claudeTurnKind, ID: id})
		copyMsg := tsCopy(msg)
		copyMsg["content"] = content
		out[index] = copyMsg
	}
	if len(changed) == 0 {
		return nil
	}
	writeThinking(changed)
	result := tsCopy(body)
	result["messages"] = out
	return result
}

func atoi(s string) int {
	n := 0
	for _, r := range s {
		if r < '0' || r > '9' {
			return -1
		}
		n = n*10 + int(r-'0')
	}
	return n
}

// CaptureClaudeThinking buffers one Claude response and stores its turn.
func CaptureClaudeThinking(resp *port.UpstreamResponse, scope *ThinkingScope, storeBlocks bool) *port.UpstreamResponse {
	blocks := map[int]map[string]any{}
	stop := ""
	maxIndex := -1
	return ObserveThinking(resp, func(ev map[string]any, isJSON bool, typ string) bool {
		if tsBool(ev["error"]) || tsBool(ev["done"]) {
			return false
		}
		if typ == "content_block_start" || typ == "content_block_delta" {
			index, ok := tsIntOK(ev["index"])
			if !ok || index < 0 || index >= maxThinkingItems {
				return false
			}
			if index > maxIndex {
				maxIndex = index
			}
			if typ == "content_block_start" {
				blocks[index] = tsCopy(tsMap(ev["content_block"]))
			} else {
				block := blocks[index]
				delta := tsMap(ev["delta"])
				if block == nil || delta == nil {
					return false
				}
				switch tsString(delta["type"]) {
				case "thinking_delta":
					block["thinking"] = tsString(block["thinking"]) + tsString(delta["thinking"])
				case "signature_delta":
					block["signature"] = tsString(block["signature"]) + tsString(delta["signature"])
				case "text_delta":
					block["text"] = tsString(block["text"]) + tsString(delta["text"])
				case "input_json_delta":
					block["partial"] = tsString(block["partial"]) + tsString(delta["partial_json"])
				}
			}
		}
		if typ == "message_delta" {
			stop = tsString(tsMap(ev["delta"])["stop_reason"])
		}
		if !isJSON && typ != "message_stop" {
			return true
		}
		reason := tsString(ev["stop_reason"])
		if reason == "" {
			reason = stop
		}
		if reason != "" && reason != "end_turn" && reason != "tool_use" && reason != "stop_sequence" {
			return false
		}
		ordered := make([]any, 0, maxIndex+1)
		for i := 0; i <= maxIndex; i++ {
			block := blocks[i]
			if block == nil {
				return false
			}
			if partial := tsString(block["partial"]); partial != "" {
				var input any
				if json.Unmarshal([]byte(partial), &input) != nil {
					return false
				}
				block["input"] = input
				delete(block, "partial")
			}
			ordered = append(ordered, block)
		}
		if isJSON {
			ordered = tsSlice(ev["content"])
			if ordered == nil {
				ordered = []any{}
			}
		}
		StoreClaudeThinking(scope, ordered, storeBlocks)
		return false
	})
}

func collectClaudeBlocks(content []any, textOnly bool) ([]storedBlock, bool) {
	blocks := []storedBlock{}
	skipped := 0
	for index, part := range content {
		if !isClaudeThinkingBlock(part) {
			continue
		}
		p := tsMap(part)
		if textOnly {
			if tsString(p["type"]) == "thinking" && strings.TrimSpace(tsString(p["thinking"])) != "" {
				blocks = append(blocks, storedBlock{Index: index - skipped,
					Block: map[string]any{"type": "thinking", "thinking": p["thinking"]}})
			} else {
				skipped++
			}
			continue
		}
		block := replayableClaudeBlock(p)
		if block == nil {
			return nil, false
		}
		blocks = append(blocks, storedBlock{Index: index, Block: block})
	}
	if len(blocks) == 0 || blocks[len(blocks)-1].Index == len(content)-skipped-1 {
		return nil, false
	}
	if b, _ := json.Marshal(blocks); len(b) > maxFrameChars {
		return nil, false
	}
	return blocks, true
}

func replayableClaudeBlock(block map[string]any) map[string]any {
	key, ok := claudeSignatureFields[tsString(block["type"])]
	if !ok || !isSignature(block[key]) {
		return nil
	}
	if tsString(block["type"]) == "thinking" {
		return map[string]any{"type": "thinking", "thinking": tsString(block["thinking"]), key: block[key]}
	}
	return map[string]any{"type": block["type"], key: block[key]}
}

func claudeToolIDs(content []any) []string {
	ids := []string{}
	for _, raw := range content {
		p := tsMap(raw)
		if tsString(p["type"]) == "tool_use" {
			ids = append(ids, tsString(p["id"]))
		}
	}
	return ids
}

func claudeToolIndexes(content []any) []int {
	out := []int{}
	for i, raw := range content {
		if tsString(tsMap(raw)["type"]) == "tool_use" {
			out = append(out, i)
		}
	}
	return out
}

func claudeBindingKey(scope *ThinkingScope) any {
	if scope == nil || scope.Provider == "" || scope.ConnectionID == "" || scope.SessionKey == "" {
		return ""
	}
	model := normalizeClaudeModel(scope.Model)
	if model == "" {
		return ""
	}
	if scope.Owner != "" {
		return scope.Owner
	}
	return digest([]any{scope.Provider, model, scope.ConnectionID, scope.SessionKey})
}

func normalizeClaudeModel(model string) string {
	model = strings.ToLower(strings.TrimSpace(model))
	if i := strings.LastIndex(model, "/"); i >= 0 {
		model = model[i+1:]
	}
	model = claudeSuffixRE.ReplaceAllString(model, "")
	return claudeDateRE.ReplaceAllString(model, "")
}

var (
	claudeSuffixRE = regexp.MustCompile(`\s*(\([^()]*\)|\[[^\[\]]*\])\s*$`)
	claudeDateRE   = regexp.MustCompile(`-\d{8}$`)
)

func claudeTurnID(scope *ThinkingScope, ids []string) any {
	owner := claudeBindingKey(scope)
	if owner == "" || ids == nil {
		return nil
	}
	seen := map[string]bool{}
	for _, id := range ids {
		if id == "" || seen[id] {
			return nil
		}
		seen[id] = true
	}
	if scope != nil && scope.Owner != "" {
		if scope.Prefix == "" {
			return nil
		}
		return []any{owner, scope.Prefix, ids}
	}
	if len(ids) == 0 {
		return nil
	}
	return []any{owner, ids}
}

func advanceClaudePrefix(prefix, role string, content any) string {
	var parts []any
	if s, ok := content.(string); ok {
		parts = []any{map[string]any{"type": "text", "text": s}}
	} else {
		parts, _ = content.([]any)
	}
	if prefix == "" || parts == nil {
		return ""
	}
	visible := []any{}
	for _, raw := range parts {
		block, ok := raw.(map[string]any)
		if !ok {
			return ""
		}
		if isClaudeThinkingBlock(block) {
			continue
		}
		copy := tsCopy(block)
		delete(copy, "cache_control")
		switch tsString(copy["type"]) {
		case "tool_use":
			visible = append(visible, []any{copy["type"], copy["id"], copy["name"], copy["input"]})
		case "text":
			visible = append(visible, []any{copy["type"], copy["text"]})
		default:
			visible = append(visible, copy)
		}
	}
	return digest([]any{prefix, role, visible})
}

func readClaudeTurn(id any) *claudeTurnPayload {
	value := readThinking(claudeTurnKind, id)
	if value == nil {
		return nil
	}
	switch v := value.(type) {
	case *claudeTurnPayload:
		return v
	case map[string]any:
		out := &claudeTurnPayload{}
		if blocks, ok := v["blocks"].([]any); ok {
			for _, raw := range blocks {
				bm := tsMap(raw)
				index, _ := tsIntOK(bm["index"])
				out.Blocks = append(out.Blocks, storedBlock{Index: index, Block: tsMap(bm["block"])})
			}
		}
		if tools, ok := v["tools"].([]any); ok {
			for _, t := range tools {
				if n, ok := tsIntOK(t); ok {
					out.Tools = append(out.Tools, n)
				}
			}
		}
		return out
	}
	return nil
}

func signaturesEqual(a, b any) bool {
	aj, _ := json.Marshal(a)
	bj, _ := json.Marshal(b)
	return bytes.Equal(aj, bj)
}
