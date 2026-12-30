package tokensaver

import (
	_ "embed"
	"encoding/json"
	"strings"

	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// prompts.json holds the system prompts per level. Ponytail is verbatim from
// the original (open-sse/rtk/ponytailPrompt.js). Caveman follows version 3 of its
// skills, which the original does not have yet: github.com/JuliusBrussee/caveman
// at 95227c7 (caveman, ultracave, megacave), without what only a chat command
// needs. No prompt may hold a blank line: hasPrompt splits there.
//
//go:embed prompts.json
var promptsJSON []byte

var prompts struct {
	Caveman  map[string]string `json:"caveman"`
	Ponytail map[string]string `json:"ponytail"`
	// AnswerFirst is ours; the idea is from github.com/ayghri/i-have-adhd.
	AnswerFirst string `json:"answerFirst"`
}

func init() {
	if err := json.Unmarshal(promptsJSON, &prompts); err != nil {
		panic("tokensaver: bad prompts.json: " + err.Error())
	}
}

// CavemanPrompt / PonytailPrompt return the prompt for a level ("" if unknown).
func CavemanPrompt(level string) string  { return prompts.Caveman[level] }
func PonytailPrompt(level string) string { return prompts.Ponytail[level] }

// AnswerFirstPrompt asks for the answer in the first sentence.
func AnswerFirstPrompt() string { return prompts.AnswerFirst }

const sep = "\n\n"

// hasPrompt: the prompt is present as its own sep-delimited segment.
func hasPrompt(haystack, prompt string) bool {
	if haystack == prompt {
		return true
	}
	for _, seg := range strings.Split(haystack, sep) {
		if seg == prompt {
			return true
		}
	}
	return false
}

func appendDedup(cur, prompt string) string {
	if cur == "" {
		return prompt
	}
	if hasPrompt(cur, prompt) {
		return cur
	}
	return cur + sep + prompt
}

func partsHave(parts []any, prompt string, segment bool) bool {
	for _, p := range parts {
		if m, ok := p.(map[string]any); ok {
			if t, ok := m["text"].(string); ok && (t == prompt || segment && hasPrompt(t, prompt)) {
				return true
			}
		}
	}
	return false
}

// InjectSystemPrompt appends prompt to the system instruction of a body in
// format, idempotently (a retry never adds it twice).
func InjectSystemPrompt(body map[string]any, format shared.Format, prompt string) {
	if body == nil || prompt == "" {
		return
	}
	// Kiro wire shape (conversationState) — handle before format dispatch.
	if isKiroBody(body) {
		injectKiro(body, prompt)
		return
	}

	switch format {
	case shared.FormatClaude:
		injectClaude(body, prompt)
	case shared.FormatGemini:
		injectGemini(body, prompt)
	default:
		if s, ok := body["instructions"].(string); ok {
			if !hasPrompt(s, prompt) {
				body["instructions"] = appendDedup(s, prompt)
			}
			return
		}
		if msgs, ok := body["messages"].([]any); ok {
			injectChat(body, msgs, prompt)
			return
		}
		if items, ok := body["input"].([]any); ok {
			injectResponses(body, items, prompt)
		}
	}
}

// InjectPrompts returns a copy of a client body with the prompts added to its
// system instruction, in order.
func InjectPrompts(body map[string]any, format shared.Format, prompts []string) map[string]any {
	var out map[string]any
	if json.Unmarshal(marshal(body), &out) != nil {
		return body
	}
	target := out
	if format == shared.FormatAntigravity {
		format = shared.FormatGemini
		if req, ok := out["request"].(map[string]any); ok {
			target = req
		}
	}
	if _, text := target["input"].(string); text && target["messages"] == nil && target["instructions"] == nil {
		target["instructions"] = "" // a Responses request without any place for them yet
	}
	for _, p := range prompts {
		InjectSystemPrompt(target, format, p)
	}
	return out
}

func isSystemRole(m map[string]any) bool { return m["role"] == "system" || m["role"] == "developer" }

func injectChat(body map[string]any, msgs []any, prompt string) {
	idx := -1
	for i, it := range msgs {
		m, ok := it.(map[string]any)
		if !ok || !isSystemRole(m) {
			continue
		}
		switch c := m["content"].(type) {
		case string:
			if hasPrompt(c, prompt) {
				return
			}
		case []any:
			if partsHave(c, prompt, true) {
				return
			}
		}
		if idx < 0 {
			idx = i
		}
	}
	if idx < 0 {
		body["messages"] = append([]any{map[string]any{"role": "system", "content": prompt}}, msgs...)
		return
	}
	m := msgs[idx].(map[string]any)
	switch c := m["content"].(type) {
	case string:
		m["content"] = appendDedup(c, prompt)
	case []any:
		m["content"] = append(c, map[string]any{"type": "text", "text": prompt})
	default:
		m["content"] = prompt
	}
}

func injectResponses(body map[string]any, items []any, prompt string) {
	idx := -1
	for i, it := range items {
		m, ok := it.(map[string]any)
		if !ok || m["type"] != "message" || !isSystemRole(m) {
			continue
		}
		switch c := m["content"].(type) {
		case string:
			if hasPrompt(c, prompt) {
				return
			}
		case []any:
			if partsHave(c, prompt, true) {
				return
			}
		}
		if idx < 0 {
			idx = i
		}
	}
	if idx < 0 {
		msg := map[string]any{"type": "message", "role": "system",
			"content": []any{map[string]any{"type": "input_text", "text": prompt}}}
		body["input"] = append([]any{msg}, items...)
		return
	}
	m := items[idx].(map[string]any)
	switch c := m["content"].(type) {
	case string:
		m["content"] = appendDedup(c, prompt)
	case []any:
		m["content"] = append(c, map[string]any{"type": "input_text", "text": prompt})
	default:
		m["content"] = []any{map[string]any{"type": "input_text", "text": prompt}}
	}
}

const claudeCodeIdentity = "You are Claude Code, Anthropic's official CLI for Claude."

func injectClaude(body map[string]any, prompt string) {
	switch sys := body["system"].(type) {
	case string:
		if !hasPrompt(sys, prompt) {
			body["system"] = appendDedup(sys, prompt)
		}
	case []any:
		if partsHave(sys, prompt, false) {
			return
		}
		// Insert before the last cache_control block so the prompt is part of
		// the cached prefix.
		at := len(sys)
		for i := len(sys) - 1; i >= 0; i-- {
			if m, ok := sys[i].(map[string]any); ok && m["cache_control"] != nil {
				at = i
				break
			}
		}
		// The Claude Code identity must stay the first block: OAuth-backed
		// endpoints refuse the request otherwise.
		if at < len(sys) {
			if text, _ := sys[at].(map[string]any)["text"].(string); strings.HasPrefix(text, claudeCodeIdentity) {
				at++
			}
		}
		block := map[string]any{"type": "text", "text": prompt}
		out := make([]any, 0, len(sys)+1)
		out = append(out, sys[:at]...)
		out = append(out, block)
		body["system"] = append(out, sys[at:]...)
	default:
		body["system"] = prompt
	}
}

func injectGemini(body map[string]any, prompt string) {
	key := "systemInstruction"
	if _, ok := body["system_instruction"]; ok {
		key = "system_instruction"
	}
	if sys, ok := body[key].(map[string]any); ok {
		if parts, ok := sys["parts"].([]any); ok {
			if partsHave(parts, prompt, false) {
				return
			}
			sys["parts"] = append(parts, map[string]any{"text": prompt})
			return
		}
	}
	body[key] = map[string]any{"parts": []any{map[string]any{"text": prompt}}}
}

// isKiroBody detects the Kiro conversationState wire shape.
func isKiroBody(body map[string]any) bool {
	cs, ok := body["conversationState"].(map[string]any)
	if !ok {
		return false
	}
	if hist, ok := cs["history"].([]any); ok {
		for _, it := range hist {
			if m, ok := it.(map[string]any); ok {
				if m["userInputMessage"] != nil || m["assistantResponseMessage"] != nil {
					return true
				}
			}
		}
	}
	if cm, ok := cs["currentMessage"].(map[string]any); ok {
		return cm["userInputMessage"] != nil
	}
	return false
}

// injectKiro appends prompt to the first user turn's content.
func injectKiro(body map[string]any, prompt string) {
	cs, _ := body["conversationState"].(map[string]any)
	if cs == nil {
		return
	}
	var target map[string]any
	if hist, ok := cs["history"].([]any); ok {
		for _, it := range hist {
			if m, ok := it.(map[string]any); ok {
				if um, ok := m["userInputMessage"].(map[string]any); ok {
					target = um
					break
				}
			}
		}
	}
	if target == nil {
		if cm, ok := cs["currentMessage"].(map[string]any); ok {
			if um, ok := cm["userInputMessage"].(map[string]any); ok {
				target = um
			}
		}
	}
	if target == nil {
		return
	}
	content, _ := target["content"].(string)
	next := appendDedup(content, prompt)
	if next != content {
		target["content"] = next
	}
}
