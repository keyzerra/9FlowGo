package translator

import (
	"encoding/json"
	"strings"

	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// Port of 9router open-sse/translator/request/openai-to-kiro.js and
// claude-to-kiro.js: the client's conversation becomes Kiro turns.
//
// The credential- and header-dependent half of those files (profile ARN,
// thinking budget, system prefix, session replay, canonicalization) runs in
// the Kiro executor, which is where this code base keeps account state.

// KiroMeta travels with the translated body under the "_kiro" key; the
// executor consumes and removes it.
const KiroMeta = "_kiro"

// kiroTurns collects the turns while walking the client's messages.
type kiroTurns struct {
	history  []any
	current  map[string]any
	modelID  string
	user     []string
	asst     []string
	results  []any
	images   []any
	role     string
	joinAsst string // "\n" for OpenAI, "" for Claude (its += concatenation)
}

func (t *kiroTurns) flush() {
	switch t.role {
	case "user":
		content := strings.TrimSpace(strings.Join(t.user, "\n\n"))
		if content == "" {
			content = KiroEmptyUserContent(len(t.results) > 0)
		}
		user := map[string]any{"content": content, "modelId": t.modelID}
		if len(t.images) > 0 {
			user["images"] = t.images
		}
		if len(t.results) > 0 {
			user["userInputMessageContext"] = map[string]any{"toolResults": t.results}
		}
		msg := map[string]any{"userInputMessage": user}
		t.history = append(t.history, msg)
		t.current = msg
		t.user, t.results, t.images = nil, nil, nil
	case "assistant":
		content := strings.TrimSpace(strings.Join(t.asst, t.joinAsst))
		if content == "" {
			content = "..."
		}
		t.history = append(t.history, map[string]any{"assistantResponseMessage": map[string]any{"content": content}})
		t.asst = nil
	}
}

// finish pops the last user turn as the current message, fills in model ids and
// merges user turns that ended up adjacent.
func (t *kiroTurns) finish() (history []any, current map[string]any) {
	if t.role != "" {
		t.flush()
	}
	t.current = nil
	for i := len(t.history) - 1; i >= 0; i-- {
		if asMap(asMap(t.history[i])["userInputMessage"]) != nil {
			t.current = asMap(t.history[i])
			t.history = append(t.history[:i], t.history[i+1:]...)
			break
		}
	}
	for _, raw := range t.history {
		user := asMap(asMap(raw)["userInputMessage"])
		if user == nil {
			continue
		}
		if ctx := asMap(user["userInputMessageContext"]); ctx != nil && len(ctx) == 0 {
			delete(user, "userInputMessageContext")
		}
		if asString(user["modelId"]) == "" {
			user["modelId"] = t.modelID
		}
	}

	merged := []any{}
	for _, raw := range t.history {
		user := asMap(asMap(raw)["userInputMessage"])
		var prev map[string]any
		if len(merged) > 0 {
			prev = asMap(asMap(merged[len(merged)-1])["userInputMessage"])
		}
		if user == nil || prev == nil {
			merged = append(merged, raw)
			continue
		}
		prev["content"] = asString(prev["content"]) + "\n\n" + asString(user["content"])
		curCtx := asMap(user["userInputMessageContext"])
		if curCtx == nil {
			continue
		}
		prevCtx := asMap(prev["userInputMessageContext"])
		if prevCtx == nil {
			prev["userInputMessageContext"] = curCtx
			continue
		}
		for _, key := range []string{"toolResults", "tools"} {
			if add := asSlice(curCtx[key]); len(add) > 0 {
				prevCtx[key] = append(asSlice(prevCtx[key]), add...)
			}
		}
	}
	if t.current == nil {
		t.current = map[string]any{"userInputMessage": map[string]any{"content": "", "modelId": t.modelID}}
	}
	return merged, t.current
}

// kiroImage converts a media type and base64 payload to a Kiro image.
func kiroImage(mediaType, data string) map[string]any {
	format := mediaType
	if _, sub, ok := strings.Cut(mediaType, "/"); ok && sub != "" {
		format = sub
	}
	return map[string]any{"format": format, "source": map[string]any{"bytes": data}}
}

// openAIToKiroTurns is convertMessages of openai-to-kiro.js.
func openAIToKiroTurns(messages []any, modelID string) ([]any, map[string]any) {
	t := &kiroTurns{modelID: modelID, joinAsst: "\n"}
	for _, raw := range messages {
		msg := asMap(raw)
		role := asString(msg["role"])
		wasSystem := role == "system"
		if role == "system" || role == "tool" {
			role = "user"
		}
		if role != t.role && t.role != "" {
			t.flush()
		}
		t.role = role

		switch role {
		case "user":
			content := ""
			if s, ok := msg["content"].(string); ok {
				content = s
			} else if parts := asSlice(msg["content"]); parts != nil {
				var texts []string
				for _, p := range parts {
					block := asMap(p)
					text, hasText := block["text"].(string)
					switch {
					case block["type"] == "text" || hasText:
						texts = append(texts, text)
					case block["type"] == "image_url":
						url := asString(firstSet(block["image_url"], asMap(block["image_url"])["url"]))
						if m, ok := block["image_url"].(map[string]any); ok {
							url = asString(m["url"])
						}
						if mediaType, data, ok := parseDataURI(url); ok {
							t.images = append(t.images, kiroImage(mediaType, data))
						} else if strings.HasPrefix(url, "http://") || strings.HasPrefix(url, "https://") {
							// Kiro takes base64 only.
							texts = append(texts, "[Image: "+url+"]")
						}
					case block["type"] == "image":
						source := asMap(block["source"])
						if data := asString(source["data"]); source["type"] == "base64" && data != "" {
							mediaType := asString(source["media_type"])
							if mediaType == "" {
								mediaType = kiroDefaultImageMime
							}
							t.images = append(t.images, kiroImage(mediaType, data))
						}
					}
				}
				content = strings.Join(texts, "\n")
				for _, p := range parts {
					block := asMap(p)
					if block["type"] != "tool_result" {
						continue
					}
					text := ""
					if s, ok := block["content"].(string); ok {
						text = s
					} else if list := asSlice(block["content"]); list != nil {
						var parts []string
						for _, c := range list {
							parts = append(parts, asString(asMap(c)["text"]))
						}
						text = strings.Join(parts, "\n")
					}
					t.results = append(t.results, map[string]any{
						"toolUseId": block["tool_use_id"], "status": kiroStatus(block["is_error"] == true),
						"content": []any{map[string]any{"text": text}}})
				}
			}
			if asString(msg["role"]) == "tool" {
				text, _ := msg["content"].(string)
				t.results = append(t.results, map[string]any{
					"toolUseId": msg["tool_call_id"],
					"status":    kiroStatus(msg["is_error"] == true || msg["status"] == "error"),
					"content":   []any{map[string]any{"text": text}}})
			} else if content != "" {
				// <instructions> tags: Claude models read these as binding.
				if wasSystem {
					content = "<instructions>\n" + content + "\n</instructions>"
				}
				t.user = append(t.user, content)
			}

		case "assistant":
			text := ""
			var toolUses []any
			if parts := asSlice(msg["content"]); parts != nil {
				var texts []string
				for _, p := range parts {
					block := asMap(p)
					if block["type"] == "text" {
						texts = append(texts, asString(block["text"]))
					} else if block["type"] == "tool_use" {
						toolUses = append(toolUses, block)
					}
				}
				text = strings.TrimSpace(strings.Join(texts, "\n"))
			} else if s, ok := msg["content"].(string); ok {
				text = strings.TrimSpace(s)
			}
			if calls := asSlice(msg["tool_calls"]); len(calls) > 0 {
				toolUses = calls
			}
			if text != "" {
				t.asst = append(t.asst, text)
			}
			if len(toolUses) > 0 {
				t.flush()
				if last := asMap(asMap(t.history[len(t.history)-1])["assistantResponseMessage"]); last != nil {
					last["toolUses"] = kiroToolUses(toolUses)
				}
				t.role = ""
			}
		}
	}
	return t.finish()
}

func kiroStatus(isError bool) string {
	if isError {
		return "error"
	}
	return "success"
}

// kiroToolUses converts OpenAI tool_calls or Claude tool_use blocks.
func kiroToolUses(calls []any) []any {
	out := make([]any, 0, len(calls))
	for _, raw := range calls {
		call := asMap(raw)
		id := asString(call["id"])
		if id == "" {
			id = kiroUUID()
		}
		if fn := asMap(call["function"]); fn != nil {
			var input any = map[string]any{}
			if s, ok := fn["arguments"].(string); ok {
				var parsed any
				if json.Unmarshal([]byte(s), &parsed) == nil {
					input = parsed
				}
			} else if fn["arguments"] != nil {
				input = fn["arguments"]
			}
			out = append(out, map[string]any{"toolUseId": id, "name": fn["name"], "input": input})
			continue
		}
		input := call["input"]
		if input == nil {
			input = map[string]any{}
		}
		out = append(out, map[string]any{"toolUseId": id, "name": call["name"], "input": input})
	}
	return out
}

// claudeToKiroTurns is convertClaudeMessagesToKiro of claude-to-kiro.js.
func claudeToKiroTurns(messages []any, modelID string) ([]any, map[string]any) {
	t := &kiroTurns{modelID: modelID}
	for _, raw := range messages {
		msg := asMap(raw)
		role := asString(msg["role"])
		if role != t.role && t.role != "" {
			t.flush()
		}
		t.role = role

		switch role {
		case "user":
			if s, ok := msg["content"].(string); ok {
				t.user = append(t.user, s)
				continue
			}
			for _, p := range asSlice(msg["content"]) {
				block := asMap(p)
				source := asMap(block["source"])
				switch block["type"] {
				case "text":
					t.user = append(t.user, asString(block["text"]))
				case "image":
					if source["type"] == "base64" {
						mediaType := asString(source["media_type"])
						if mediaType == "" {
							mediaType = kiroDefaultImageMime
						}
						t.images = append(t.images, kiroImage(mediaType, asString(source["data"])))
					}
				case "tool_result":
					t.results = append(t.results, map[string]any{
						"toolUseId": block["tool_use_id"], "status": kiroStatus(block["is_error"] == true),
						"content": []any{map[string]any{"text": t.claudeResultText(block["content"])}}})
				}
			}

		case "assistant":
			text := ""
			var toolUses []any
			if s, ok := msg["content"].(string); ok {
				text = s
			} else {
				for _, p := range asSlice(msg["content"]) {
					block := asMap(p)
					switch block["type"] {
					case "text":
						text += asString(block["text"])
					case "tool_use":
						input := block["input"]
						if input == nil {
							input = map[string]any{}
						}
						toolUses = append(toolUses, map[string]any{"toolUseId": block["id"], "name": block["name"], "input": input})
					}
				}
			}
			if text != "" {
				t.asst = append(t.asst, text)
			}
			if len(toolUses) > 0 {
				t.flush()
				if last := asMap(asMap(t.history[len(t.history)-1])["assistantResponseMessage"]); last != nil {
					last["toolUses"] = toolUses
				}
				t.role = ""
			}
		}
	}
	return t.finish()
}

// claudeResultText flattens a Claude tool result; images it returned ride
// along as user images, since Kiro tool results are text only.
func (t *kiroTurns) claudeResultText(content any) string {
	if s, ok := content.(string); ok {
		return s
	}
	list := asSlice(content)
	if list == nil {
		if content == nil {
			return ""
		}
		return kiroText(content)
	}
	hasImage := false
	var texts []string
	for _, raw := range list {
		block := asMap(raw)
		source := asMap(block["source"])
		if block["type"] == "image" && source["type"] == "base64" {
			hasImage = true
			mediaType := asString(source["media_type"])
			if mediaType == "" {
				mediaType = kiroDefaultImageMime
			}
			t.images = append(t.images, kiroImage(mediaType, asString(source["data"])))
		}
		if block["type"] == "text" {
			texts = append(texts, asString(block["text"]))
		}
	}
	if len(texts) > 0 {
		return strings.Join(texts, "\n")
	}
	if hasImage {
		return "(image attached)"
	}
	return kiroText(content)
}

// KiroSystemText flattens Claude's system field (extractClaudeSystemText).
func KiroSystemText(system any) string {
	if s, ok := system.(string); ok {
		return s
	}
	var parts []string
	for _, raw := range asSlice(system) {
		if s, ok := raw.(string); ok {
			if s != "" {
				parts = append(parts, s)
			}
			continue
		}
		if s := asString(asMap(raw)["text"]); s != "" {
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, "\n")
}

// toKiro builds the intermediate body: the Kiro conversation plus the metadata
// the executor needs to finish the payload (it holds the account state).
func toKiro(from shared.Format, model string, body map[string]any, stream bool) (map[string]any, error) {
	upstream, _, _ := ResolveKiroModel(model)
	tools := asSlice(body["tools"])
	var (
		history   []any
		current   map[string]any
		system    string
		maxTokens any = 32000.0
	)
	if from == shared.FormatClaude {
		history, current = claudeToKiroTurns(asSlice(body["messages"]), upstream)
		system = KiroSystemText(body["system"])
		if n, ok := body["max_tokens"].(float64); ok && n != 0 {
			maxTokens = n
		}
	} else {
		pivot := body
		if from != shared.FormatOpenAI {
			pivot = reqToOpenAI[from](model, body, stream)
			tools = asSlice(pivot["tools"])
		}
		history, current = openAIToKiroTurns(asSlice(pivot["messages"]), upstream)
		body = pivot
	}
	specs, nameMap := NormalizeKiroToolSpecs(tools)

	out := map[string]any{"conversationState": map[string]any{
		"chatTriggerType": "MANUAL",
		"currentMessage":  current,
		"history":         history,
	}}
	inference := map[string]any{}
	if maxTokens != 0.0 {
		inference["maxTokens"] = maxTokens
	}
	if v, ok := body["temperature"]; ok && v != nil {
		inference["temperature"] = v
	}
	if v, ok := body["top_p"]; ok && v != nil {
		inference["topP"] = v
	}
	if len(inference) > 0 {
		out["inferenceConfig"] = inference
	}
	meta := map[string]any{"model": model, "upstream": upstream, "nameMap": nameMap}
	if len(specs) > 0 {
		meta["toolSpecs"] = specs
	}
	if system != "" {
		meta["system"] = system
	}
	out[KiroMeta] = meta
	return out, nil
}
