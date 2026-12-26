package tokensaver

import (
	"strings"

	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// SafetyRuleSignatures are substring markers of Claude Code's built-in
// security-policy paragraphs. Any SEP-delimited paragraph containing one of
// these is removed by StripSystemPromptSegments.
var SafetyRuleSignatures = []string{
	"Refuse requests for destructive techniques",
	"Dual-use security tools",
}

// StripSystemPromptSegments removes SEP-delimited paragraphs matching any of
// signatures from every system-prompt location in body. Fail-open: an error
// leaves body untouched and returns false.
// Port of open-sse/translator/concerns/systemPrompt.js stripSystemPromptSegments.
func StripSystemPromptSegments(body map[string]any, format shared.Format, signatures []string) bool {
	defer func() { recover() }()
	if body == nil || len(signatures) == 0 {
		return false
	}

	changed := false
	strip := func(text string) string {
		if text == "" {
			return text
		}
		parts := strings.Split(text, sep)
		kept := make([]string, 0, len(parts))
		for _, p := range parts {
			hit := false
			for _, sig := range signatures {
				if sig != "" && strings.Contains(p, sig) {
					hit = true
					break
				}
			}
			if hit {
				changed = true
				continue
			}
			kept = append(kept, p)
		}
		if len(kept) == 0 {
			return ""
		}
		next := strings.Join(kept, sep)
		if next != text {
			changed = true
		}
		return next
	}

	if isKiroBody(body) {
		stripKiro(body, strip)
		return changed
	}

	switch format {
	case shared.FormatClaude:
		stripClaudeSystem(body, strip)
		return changed
	case shared.FormatGemini:
		stripGeminiSystem(body, strip)
		return changed
	}

	if s, ok := body["instructions"].(string); ok {
		next := strip(s)
		if next != s {
			if next != "" {
				body["instructions"] = next
			} else {
				delete(body, "instructions")
			}
		}
	}
	if msgs, ok := body["messages"].([]any); ok {
		body["messages"] = stripChatSystemMessages(msgs, strip)
		return changed
	}
	if input, ok := body["input"].([]any); ok {
		body["input"] = stripResponsesInput(input, strip)
	}
	return changed
}

func stripChatSystemMessages(messages []any, strip func(string) string) []any {
	out := make([]any, 0, len(messages))
	for _, m := range messages {
		msg, _ := m.(map[string]any)
		if msg == nil {
			out = append(out, m)
			continue
		}
		role, _ := msg["role"].(string)
		if role != "system" && role != "developer" {
			out = append(out, m)
			continue
		}
		if s, ok := msg["content"].(string); ok {
			next := strip(s)
			if next == s {
				out = append(out, m)
				continue
			}
			if next == "" {
				continue
			}
			nm := shallowCopyMap(msg)
			nm["content"] = next
			out = append(out, nm)
			continue
		}
		if arr, ok := msg["content"].([]any); ok {
			kept := make([]any, 0, len(arr))
			for _, p := range arr {
				b, _ := p.(map[string]any)
				if b == nil {
					kept = append(kept, p)
					continue
				}
				if t, ok := b["text"].(string); ok {
					nt := strip(t)
					if nt == "" {
						continue
					}
					nb := shallowCopyMap(b)
					nb["text"] = nt
					kept = append(kept, nb)
					continue
				}
				kept = append(kept, p)
			}
			if len(kept) == 0 {
				continue
			}
			nm := shallowCopyMap(msg)
			nm["content"] = kept
			out = append(out, nm)
			continue
		}
		out = append(out, m)
	}
	return out
}

func stripResponsesInput(input []any, strip func(string) string) []any {
	out := make([]any, 0, len(input))
	for _, it := range input {
		item, _ := it.(map[string]any)
		if item == nil {
			out = append(out, it)
			continue
		}
		if item["type"] != "message" {
			out = append(out, it)
			continue
		}
		role, _ := item["role"].(string)
		if role != "system" && role != "developer" {
			out = append(out, it)
			continue
		}
		if s, ok := item["content"].(string); ok {
			next := strip(s)
			if next == s {
				out = append(out, it)
				continue
			}
			if next == "" {
				continue
			}
			ni := shallowCopyMap(item)
			ni["content"] = next
			out = append(out, ni)
			continue
		}
		if arr, ok := item["content"].([]any); ok {
			kept := make([]any, 0, len(arr))
			for _, p := range arr {
				b, _ := p.(map[string]any)
				if b == nil {
					kept = append(kept, p)
					continue
				}
				if t, ok := b["text"].(string); ok {
					nt := strip(t)
					if nt == "" {
						continue
					}
					nb := shallowCopyMap(b)
					nb["text"] = nt
					kept = append(kept, nb)
					continue
				}
				kept = append(kept, p)
			}
			if len(kept) == 0 {
				continue
			}
			ni := shallowCopyMap(item)
			ni["content"] = kept
			out = append(out, ni)
			continue
		}
		out = append(out, it)
	}
	return out
}

func stripClaudeSystem(body map[string]any, strip func(string) string) {
	sys, exists := body["system"]
	if !exists {
		return
	}
	if s, ok := sys.(string); ok {
		next := strip(s)
		if next == s {
			return
		}
		if next == "" {
			delete(body, "system")
		} else {
			body["system"] = next
		}
		return
	}
	if arr, ok := sys.([]any); ok {
		kept := make([]any, 0, len(arr))
		for _, b := range arr {
			block, _ := b.(map[string]any)
			if block == nil {
				kept = append(kept, b)
				continue
			}
			if t, ok := block["text"].(string); ok {
				nt := strip(t)
				if nt == "" && block["cache_control"] == nil {
					continue
				}
				nb := shallowCopyMap(block)
				nb["text"] = nt
				kept = append(kept, nb)
				continue
			}
			kept = append(kept, b)
		}
		if len(kept) == 0 {
			delete(body, "system")
		} else {
			body["system"] = kept
		}
	}
}

func stripGeminiSystem(body map[string]any, strip func(string) string) {
	target := body
	if req, ok := body["request"].(map[string]any); ok {
		target = req
	}
	key := "system_instruction"
	if _, ok := target[key]; !ok {
		if _, ok := target["systemInstruction"]; ok {
			key = "systemInstruction"
		}
	}
	sys, _ := target[key].(map[string]any)
	if sys == nil {
		return
	}
	parts, _ := sys["parts"].([]any)
	if parts == nil {
		return
	}
	kept := make([]any, 0, len(parts))
	for _, p := range parts {
		b, _ := p.(map[string]any)
		if b == nil {
			kept = append(kept, p)
			continue
		}
		if t, ok := b["text"].(string); ok {
			nt := strip(t)
			if nt == "" {
				continue
			}
			nb := shallowCopyMap(b)
			nb["text"] = nt
			kept = append(kept, nb)
			continue
		}
		kept = append(kept, p)
	}
	if len(kept) == 0 {
		delete(target, key)
	} else {
		ns := shallowCopyMap(sys)
		ns["parts"] = kept
		target[key] = ns
	}
}

func stripKiro(body map[string]any, strip func(string) string) {
	cs, _ := body["conversationState"].(map[string]any)
	if cs == nil {
		return
	}
	var target map[string]any
	if hist, ok := cs["history"].([]any); ok {
		for _, item := range hist {
			it, _ := item.(map[string]any)
			if uim, ok := it["userInputMessage"].(map[string]any); ok {
				target = uim
				break
			}
		}
	}
	if target == nil {
		if cm, ok := cs["currentMessage"].(map[string]any); ok {
			if uim, ok := cm["userInputMessage"].(map[string]any); ok {
				target = uim
			}
		}
	}
	if target == nil {
		return
	}
	if s, ok := target["content"].(string); ok {
		target["content"] = strip(s)
	}
}

func shallowCopyMap(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}
