package translator

import "strings"

// ClaudeAdaptive describes how a model takes adaptive thinking.
type ClaudeAdaptive struct {
	CanDisable bool // accepts thinking.type "disabled"
	XHigh      bool // advertises effort "xhigh"
}

// ApplyClaudeAdaptive writes the client's thinking intent into a Claude body
// as output_config.effort (applyThinking, format "claude-adaptive"). model may
// carry a "(level)" suffix, which wins; client is the request as the client
// sent it, or nil to read the intent from body.
func ApplyClaudeAdaptive(model string, client, body map[string]any, caps ClaudeAdaptive) {
	source := body
	if client != nil {
		source = client
		if msgs := asSlice(client["messages"]); len(msgs) > 0 {
			if role := asMap(msgs[len(msgs)-1])["role"]; role != "user" && role != "tool" {
				delete(body, "thinking") // normalizeThinkingConfig
				source = map[string]any{}
				for k, v := range client {
					if k != "thinking" {
						source[k] = v
					}
				}
			}
		}
	}
	intent := extractThinking(source)
	display, _ := asMap(body["thinking"])["display"].(string)
	if display == "" && intent != nil && intent.mode != "none" {
		if r := asMap(source["reasoning"]); r != nil {
			if s := asString(r["summary"]); s != "" && s != "none" {
				display = "summarized"
			}
		} else if _, ok := source["reasoning_effort"].(string); ok {
			display = "summarized"
		}
	}
	if _, override := parseThinkingSuffix(model); override != nil {
		intent = override
	}
	if intent == nil {
		if intent = extractThinking(body); intent == nil {
			return
		}
	}
	for _, k := range []string{"thinking", "reasoning_effort", "reasoning", "thinkingConfig", "enable_thinking", "thinking_budget", "output_config"} {
		delete(body, k)
	}
	level := intent.level
	switch intent.mode {
	case "none":
		if caps.CanDisable {
			body["thinking"] = map[string]any{"type": "disabled"}
			return
		}
		level = "minimal"
	case "budget":
		if level = budgetLevel(intent.budget); level == "" {
			level = "medium"
		}
	case "auto":
		level = "high"
	}
	switch level = strings.ToLower(level); {
	case level == "minimal":
		level = "low"
	case level == "xhigh" && !caps.XHigh:
		level = "high"
	}
	if caps.CanDisable {
		t := map[string]any{"type": "adaptive"}
		if display != "" {
			t["display"] = display
		}
		body["thinking"] = t
	}
	body["output_config"] = map[string]any{"effort": level}
}
