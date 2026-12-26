package gateway

import (
	"maps"
	"regexp"
	"strings"
)

// ===================== client detection =====================

// ClientHeaders are the request headers used to recognize a CLI client.
type ClientHeaders struct {
	UserAgent, XApp, OpenAIIntent, Initiator, Originator string
}

// DetectClientTool recognizes the CLI making a request (9router
// utils/clientDetector.js). It only reads what the client sent; nothing is
// ever sent upstream under that identity. Returns "" when unknown.
func DetectClientTool(h ClientHeaders, body map[string]any) string {
	ua := strings.ToLower(h.UserAgent)
	switch {
	case body != nil && body["userAgent"] == "antigravity":
		return "antigravity"
	case strings.Contains(ua, "githubcopilotchat") || strings.EqualFold(h.OpenAIIntent, "conversation-panel") || strings.EqualFold(h.Initiator, "user"):
		return "github-copilot"
	case strings.Contains(ua, "claude-cli") || strings.Contains(ua, "claude-code") || strings.EqualFold(h.XApp, "cli"):
		return "claude"
	case strings.Contains(ua, "gemini-cli"):
		return "gemini-cli"
	case strings.Contains(ua, "codex-tui") || strings.Contains(ua, "codex-cli") || strings.Contains(ua, "codex_cli_rs") ||
		strings.Contains(ua, "codex desktop") || strings.HasPrefix(strings.ToLower(h.Originator), "codex_"):
		return "codex"
	case strings.Contains(ua, "deepseek-tui"):
		return "deepseek-tui"
	}
	return ""
}

// ===================== reasoning_content placeholder =====================

// Thinking-mode upstreams (DeepSeek, Kimi, MiniMax) require reasoning_content
// on assistant messages that OpenAI-format clients never send; a one-space
// placeholder satisfies their validation (9router reasoningContentInjector.js).
const reasoningPlaceholder = " "

// reasoningProviders inject on every assistant message (registry
// transport.reasoningInject).
var reasoningProviders = map[string]bool{"deepseek": true, "minimax": true, "minimax-cn": true, "opencode-go": true}

var kimiModel = regexp.MustCompile(`(?i)^kimi-`)
var deepseekModel = regexp.MustCompile(`(?i)deepseek`)

// deepseekV4ProAliases maps virtual DeepSeek V4 Pro ids to thinking settings.
var deepseekV4ProAliases = map[string]struct {
	thinking string
	effort   string
}{
	"deepseek-v4-pro-max":  {"enabled", "max"},
	"deepseek-v4-pro-none": {"disabled", ""},
}

// injectReasoningContent applies the DeepSeek V4 Pro alias and adds the
// reasoning_content placeholder where the provider or model requires it.
// body is an OpenAI chat body; it is modified in place (callers pass a copy).
func injectReasoningContent(provider, model string, body map[string]any) {
	if a, ok := deepseekV4ProAliases[model]; ok && provider == "deepseek" {
		body["model"] = "deepseek-v4-pro"
		eb := maps.Clone(asMap(body["extra_body"]))
		if eb == nil {
			eb = map[string]any{}
		}
		th := maps.Clone(asMap(eb["thinking"]))
		if th == nil {
			th = map[string]any{}
		}
		th["type"] = a.thinking
		eb["thinking"] = th
		body["extra_body"] = eb
		if a.effort != "" {
			body["reasoning_effort"] = a.effort
		} else {
			delete(body, "reasoning_effort")
		}
	}
	scope := ""
	switch {
	case reasoningProviders[provider]:
		scope = "all"
	case kimiModel.MatchString(model):
		scope = "toolCalls"
	case deepseekModel.MatchString(model):
		scope = "all"
	}
	if scope == "" {
		return
	}
	msgs, ok := body["messages"].([]any)
	if !ok {
		return
	}
	out := make([]any, len(msgs))
	for i, m := range msgs {
		out[i] = m
		mm, ok := m.(map[string]any)
		if !ok || mm["role"] != "assistant" || nonEmpty(mm["reasoning_content"]) {
			continue
		}
		if scope == "toolCalls" {
			if tc, _ := mm["tool_calls"].([]any); len(tc) == 0 {
				continue
			}
		}
		c := maps.Clone(mm)
		c["reasoning_content"] = reasoningPlaceholder
		out[i] = c
	}
	body["messages"] = out
}

// ===================== tool dedup =====================

type toolRule struct {
	triggers []string // exact names or "re:" prefixed patterns
	strip    []string
}

// When a client offers an MCP tool that supersedes a built-in one, the
// built-in is dropped (Claude clients only), to save tokens.
var toolRules = []toolRule{
	{triggers: []string{"mcp__exa__web_search_exa", "mcp__exa__web_fetch_exa"}, strip: []string{"WebSearch", "WebFetch", "mcp__workspace__web_fetch"}},
	{triggers: []string{"mcp__tavily__tavily_search", "mcp__tavily__tavily_extract"}, strip: []string{"WebSearch", "WebFetch", "mcp__workspace__web_fetch"}},
	{triggers: []string{"re:^mcp__browsermcp__"}, strip: []string{"re:^mcp__Claude_in_Chrome__"}},
}

func toolNameMatches(name, pat string) bool {
	if p, ok := strings.CutPrefix(pat, "re:"); ok {
		return strings.HasPrefix(name, strings.TrimPrefix(p, "^"))
	}
	return name == pat
}

func toolName(t any) string {
	m, _ := t.(map[string]any)
	if n, _ := m["name"].(string); n != "" {
		return n
	}
	n, _ := asMap(m["function"])["name"].(string)
	return n
}

var levelSuffix = regexp.MustCompile(`\([^()]+\)\s*$`)

// isDeepSeekModel: deepseek-* after any provider prefix and "(level)" suffix.
func isDeepSeekModel(model string) bool {
	clean := strings.TrimSpace(levelSuffix.ReplaceAllString(model, ""))
	if i := strings.LastIndex(clean, "/"); i >= 0 {
		clean = clean[i+1:]
	}
	return strings.HasPrefix(strings.ToLower(clean), "deepseek-")
}

// dedupeTools removes duplicate same-name tools for DeepSeek models (their
// upstream rejects them with 400) and built-ins superseded by an MCP tool for
// Claude clients. History tool_reference blocks naming a stripped tool are
// replaced so strict upstreams accept the request (9router toolDeduper.js).
// It returns the names removed; body is modified in place.
func dedupeTools(body map[string]any, clientTool, model string) []string {
	tools, ok := body["tools"].([]any)
	if !ok || len(tools) == 0 {
		return nil
	}
	strip := map[string]bool{}
	if clientTool == "claude" {
		for _, r := range toolRules {
			hit := false
			for _, t := range tools {
				for _, p := range r.triggers {
					if toolNameMatches(toolName(t), p) {
						hit = true
					}
				}
			}
			if !hit {
				continue
			}
			for _, t := range tools {
				for _, p := range r.strip {
					if n := toolName(t); toolNameMatches(n, p) {
						strip[n] = true
					}
				}
			}
		}
	}
	drop := map[int]bool{}
	if isDeepSeekModel(model) {
		seen := map[string]bool{}
		for i, t := range tools {
			n := toolName(t)
			if n == "" {
				continue
			}
			if seen[n] {
				drop[i] = true
			}
			seen[n] = true
		}
	}
	if len(strip) == 0 && len(drop) == 0 {
		return nil
	}
	var removed []string
	out := make([]any, 0, len(tools))
	for i, t := range tools {
		n := toolName(t)
		if drop[i] || strip[n] {
			removed = append(removed, n)
			continue
		}
		out = append(out, t)
	}
	body["tools"] = out
	if len(strip) > 0 {
		body["messages"] = cleanToolReferences(body["messages"], strip)
	}
	return removed
}

// cleanToolReferences replaces tool_reference blocks (inside tool_result
// content) that name a stripped tool; an emptied result gets a text note.
func cleanToolReferences(v any, stripped map[string]bool) any {
	msgs, ok := v.([]any)
	if !ok {
		return v
	}
	out := make([]any, len(msgs))
	for i, m := range msgs {
		out[i] = m
		mm, ok := m.(map[string]any)
		if !ok {
			continue
		}
		content, ok := mm["content"].([]any)
		if !ok {
			continue
		}
		changed := false
		nc := make([]any, len(content))
		for j, b := range content {
			nc[j] = b
			bm, ok := b.(map[string]any)
			if !ok || bm["type"] != "tool_result" {
				continue
			}
			parts, ok := bm["content"].([]any)
			if !ok {
				continue
			}
			var kept []any
			var notes []string
			for _, p := range parts {
				pm, _ := p.(map[string]any)
				if pm["type"] == "tool_reference" {
					if n, _ := pm["tool_name"].(string); stripped[n] {
						notes = append(notes, "[Tool "+n+" is unavailable]")
						continue
					}
				}
				kept = append(kept, p)
			}
			if len(notes) == 0 {
				continue
			}
			if len(kept) == 0 {
				kept = []any{map[string]any{"type": "text", "text": strings.Join(notes, "\n")}}
			}
			c := maps.Clone(bm)
			c["content"] = kept
			nc[j] = c
			changed = true
		}
		if changed {
			c := maps.Clone(mm)
			c["content"] = nc
			out[i] = c
		}
	}
	return out
}
