package tokensaver

import (
	_ "embed"
	"encoding/json"
	"strings"

	"github.com/keyzerra/9FlowGo/internal/domain/settings"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// prompts.json holds the caveman and ponytail system prompts per level,
// extracted verbatim from the original (open-sse/rtk/*Prompts.js).
//
//go:embed prompts.json
var promptsJSON []byte

var prompts struct {
	Caveman  map[string]string `json:"caveman"`
	Ponytail map[string]string `json:"ponytail"`
}

func init() {
	if err := json.Unmarshal(promptsJSON, &prompts); err != nil {
		panic("tokensaver: bad prompts.json: " + err.Error())
	}
}

// CavemanPrompt / PonytailPrompt return the prompt for a level ("" if unknown).
func CavemanPrompt(level string) string  { return prompts.Caveman[level] }
func PonytailPrompt(level string) string { return prompts.Ponytail[level] }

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

// InjectCustomPrompt adds the custom system prompt and prepends the example
// pairs (skipped for stateful Responses calls that continue a conversation).
// It reports whether anything applies, and whether pairs were added.
func InjectCustomPrompt(body map[string]any, format shared.Format, system string, pairs []settings.PromptPair) (applied, paired bool) {
	if jsTrim(system) == "" {
		system = ""
	}
	kiro := false
	if len(pairs) > 0 && isEmpty(body["previous_response_id"]) && isEmpty(body["conversation"]) {
		if state, _ := body["conversationState"].(map[string]any); state != nil {
			paired = injectKiroPairs(state, pairs, system)
			kiro = paired
		} else {
			paired = injectPairs(body, format, pairs)
		}
	}
	if system == "" {
		return paired, paired
	}
	if !kiro { // Kiro's first example turn already carries the prompt
		InjectSystemPrompt(body, format, system)
	}
	return true, paired
}

// isEmpty: JavaScript's falsy values that JSON can hold.
func isEmpty(v any) bool { return v == nil || v == "" || v == false || v == 0.0 }

// injectKiroPairs puts the pairs before Kiro's history; the instruction goes
// in the first user turn, since Kiro has no field for it.
func injectKiroPairs(state map[string]any, pairs []settings.PromptPair, system string) bool {
	current, _ := state["currentMessage"].(map[string]any)
	user, _ := current["userInputMessage"].(map[string]any)
	if user == nil {
		return false
	}
	history, _ := state["history"].([]any)
	var prefix []any
	for i, p := range pairs {
		text := p.User
		if i == 0 && system != "" {
			text = system + sep + text
		}
		turn := map[string]any{"content": text}
		if id, ok := user["modelId"]; ok {
			turn["modelId"] = id
		}
		prefix = append(prefix, map[string]any{"userInputMessage": turn},
			map[string]any{"assistantResponseMessage": map[string]any{"content": p.Assistant}})
	}
	same := len(history) >= len(prefix)
	for i := 0; same && i < len(prefix); i++ {
		for key, want := range prefix[i].(map[string]any) {
			got, _ := history[i].(map[string]any)
			msg, _ := got[key].(map[string]any)
			same = msg != nil && msg["content"] == want.(map[string]any)["content"]
		}
	}
	if !same {
		state["history"] = append(prefix, history...)
	}
	return true
}

func textOf(m map[string]any) (string, bool) {
	c, ok := m["content"]
	if !ok {
		c = m["parts"]
	}
	switch v := c.(type) {
	case string:
		return v, true
	case []any:
		if len(v) == 1 {
			if p, ok := v[0].(map[string]any); ok {
				t, ok := p["text"].(string)
				return t, ok
			}
		}
	}
	return "", false
}

func injectPairs(body map[string]any, format shared.Format, pairs []settings.PromptPair) bool {
	key := ""
	var mk func(role, text string) map[string]any
	assistant := "assistant"
	switch {
	case format == shared.FormatGemini:
		key, assistant = "contents", "model"
		mk = func(role, text string) map[string]any {
			return map[string]any{"role": role, "parts": []any{map[string]any{"text": text}}}
		}
	case format == shared.FormatOpenAIResponses || body["messages"] == nil && body["input"] != nil:
		key = "input"
		mk = func(role, text string) map[string]any {
			t := "output_text"
			if role == "user" {
				t = "input_text"
			}
			return map[string]any{"type": "message", "role": role, "content": []any{map[string]any{"type": t, "text": text}}}
		}
	default:
		key = "messages"
		mk = func(role, text string) map[string]any { return map[string]any{"role": role, "content": text} }
	}
	var items []any
	switch v := body[key].(type) {
	case []any:
		items = v
	case string:
		if key != "input" {
			return false
		}
		items = []any{mk("user", v)}
	default:
		return false
	}
	start := 0
	for start < len(items) {
		m, ok := items[start].(map[string]any)
		if !ok || !isSystemRole(m) {
			break
		}
		start++
	}
	if start >= len(items) {
		return false
	}
	first, _ := items[start].(map[string]any)
	if first == nil || first["role"] == "tool" || first["type"] == "function_call_output" ||
		first["type"] == "custom_tool_call_output" || firstPartHas(first, "functionResponse") || firstBlockType(first) == "tool_result" {
		return false
	}
	var prefix []any
	for _, p := range pairs {
		prefix = append(prefix, mk("user", p.User), mk(assistant, p.Assistant))
	}
	// Already present (a retry of the same request): do nothing.
	same := len(items)-start >= len(prefix)
	for i := 0; same && i < len(prefix); i++ {
		got, _ := items[start+i].(map[string]any)
		want := prefix[i].(map[string]any)
		gt, ok1 := textOf(got)
		wt, _ := textOf(want)
		same = got != nil && got["role"] == want["role"] && ok1 && gt == wt
	}
	if same {
		return false
	}
	out := make([]any, 0, len(items)+len(prefix))
	out = append(out, items[:start]...)
	out = append(out, prefix...)
	body[key] = append(out, items[start:]...)
	return true
}

func firstPartHas(m map[string]any, key string) bool {
	if parts, ok := m["parts"].([]any); ok && len(parts) > 0 {
		if p, ok := parts[0].(map[string]any); ok {
			return p[key] != nil
		}
	}
	return false
}

func firstBlockType(m map[string]any) string {
	if c, ok := m["content"].([]any); ok && len(c) > 0 {
		if b, ok := c[0].(map[string]any); ok {
			return str(b["type"])
		}
	}
	return ""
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
