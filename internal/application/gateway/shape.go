package gateway

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/translator"
	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/upstream"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// Request shaping that depends on what the model can do (9router chatCore.js,
// translator/concerns/modality.js, translator/formats/{claude,maxTokens}.js).

const (
	defaultMaxTokens = 64000
	minToolTokens    = 32000 // below this, tool arguments get cut off
	// Agentastic spends the whole answer on thinking, so a request that leaves
	// it fewer than 16 tokens is refused rather than truncated.
	minAgentasticTokens = 16
)

// plainExecutors take the translated body as it is; the others shape it
// themselves, "(level)" suffix included.
var plainExecutors = map[string]bool{catalog.ExecutorHTTP: true, catalog.ExecutorAzure: true, catalog.ExecutorVertex: true,
	catalog.ExecutorGeminiCLI: true, catalog.ExecutorIFlow: true, catalog.ExecutorOpenCode: true, catalog.ExecutorMimoFree: true,
	catalog.ExecutorGoogleAIPlan: true}

// claudeWire executors take a Claude body and handle its thinking themselves.
var claudeWire = map[string]bool{catalog.ExecutorClaude: true, catalog.ExecutorBedrock: true, catalog.ExecutorMiniMaxCode: true}

// ownSuffix executors read the "(level)" suffix of the model name.
var ownSuffix = map[string]bool{catalog.ExecutorAntigravity: true, catalog.ExecutorCommandCode: true, catalog.ExecutorCodeBuddy: true,
	catalog.ExecutorMiniMaxCode: true, catalog.ExecutorKiro: true}

// nativePassthrough: the client is the provider's own CLI, so its request is
// sent as it is.
func nativePassthrough(tool string, p catalog.Provider, src, dst shared.Format) bool {
	if src != dst {
		return false
	}
	switch tool {
	case "claude":
		return dst == shared.FormatClaude && (p.ID == "claude" || p.ID == "anthropic" || p.Custom)
	case "codex", "gemini-cli", "antigravity":
		return p.ID == tool
	}
	return false
}

// modelCaps are the capabilities of p's model, with those the operator ticked
// for a custom model. nil when no capability source is configured.
func (s *ChatService) modelCaps(ctx context.Context, p catalog.Provider, model string) map[string]any {
	if s.d.Caps == nil {
		return nil
	}
	caps := s.d.Caps.Caps(p.ID, model)
	if s.d.Resolver == nil || s.d.Resolver.Prefs == nil {
		return caps
	}
	custom, err := s.d.Resolver.Prefs.CustomModels(ctx)
	if err != nil {
		return caps
	}
	for _, c := range custom {
		if c.ID != model || !p.Named(c.Provider) || len(c.Caps) == 0 {
			continue
		}
		caps = maps.Clone(caps)
		if caps == nil {
			caps = map[string]any{}
		}
		for k, v := range c.Caps {
			if v == true {
				caps[k] = true
			}
		}
	}
	return caps
}

var omittedNow = map[string]string{
	"vision":     "[image omitted: model has no vision support]",
	"audioInput": "[audio omitted: model has no audio support]",
	"pdf":        "[file omitted: model has no document support]",
}

var omittedBefore = map[string]string{
	"vision":     "[Previous image omitted from context.]",
	"audioInput": "[Previous audio omitted from context.]",
	"pdf":        "[Previous file omitted from context.]",
}

// blockNeeds is the capability a content block needs, "" for text and others.
func blockNeeds(f shared.Format, b map[string]any) string {
	t, _ := b["type"].(string)
	switch f {
	case shared.FormatOpenAI:
		switch t {
		case "image_url", "image":
			return "vision"
		case "input_audio", "audio_url":
			return "audioInput"
		case "file":
			return "pdf"
		}
	case shared.FormatClaude:
		switch t {
		case "image":
			return "vision"
		case "document":
			return "pdf"
		}
	case shared.FormatOpenAIResponses:
		switch t {
		case "input_image":
			return "vision"
		case "input_file":
			return "pdf"
		}
	case shared.FormatGemini:
		mime := ""
		for _, k := range []string{"inlineData", "fileData"} {
			if m, _ := asMap(b[k])["mimeType"].(string); m != "" {
				mime = m
			}
		}
		switch {
		case strings.HasPrefix(mime, "image/"):
			return "vision"
		case strings.HasPrefix(mime, "audio/"):
			return "audioInput"
		case mime == "application/pdf":
			return "pdf"
		}
	}
	return ""
}

// dropUnsupportedMedia replaces the media the model cannot read by a short
// note. It returns body itself when there is nothing to do and never changes
// the caller's messages.
func dropUnsupportedMedia(f shared.Format, body, caps map[string]any) map[string]any {
	if caps == nil {
		return body
	}
	listKey, partsKey := "messages", "content"
	switch f {
	case shared.FormatOpenAI, shared.FormatClaude:
	case shared.FormatOpenAIResponses:
		listKey = "input"
	case shared.FormatGemini:
		listKey, partsKey = "contents", "parts"
	default:
		return body
	}
	list, _ := body[listKey].([]any)
	var out []any
	for i, it := range list {
		msg := asMap(it)
		parts, _ := msg[partsKey].([]any)
		var kept []any
		var removed []string
		for _, raw := range parts {
			if need := blockNeeds(f, asMap(raw)); need != "" && caps[need] != true {
				if !slices.Contains(removed, need) {
					removed = append(removed, need)
				}
				continue
			}
			kept = append(kept, raw)
		}
		if len(removed) == 0 {
			continue
		}
		notes := omittedBefore
		if i == len(list)-1 {
			notes = omittedNow
		}
		for _, need := range removed {
			switch f {
			case shared.FormatGemini:
				kept = append(kept, map[string]any{"text": notes[need]})
			case shared.FormatOpenAIResponses:
				kept = append(kept, map[string]any{"type": "input_text", "text": notes[need]})
			default:
				kept = append(kept, map[string]any{"type": "text", "text": notes[need]})
			}
		}
		if out == nil {
			out = slices.Clone(list)
		}
		msg = maps.Clone(msg)
		msg[partsKey] = kept
		out[i] = msg
	}
	if out == nil {
		return body
	}
	body = maps.Clone(body)
	body[listKey] = out
	return body
}

func number(v any) int64 {
	switch n := v.(type) {
	case float64:
		return int64(n)
	case int:
		return int64(n)
	case int64:
		return n
	case json.Number:
		i, _ := n.Int64()
		return i
	}
	return 0
}

// clientMaxTokens is the output limit the client asked for, 0 for none.
func clientMaxTokens(f shared.Format, client map[string]any) int64 {
	switch f {
	case shared.FormatOpenAIResponses:
		return number(client["max_output_tokens"])
	case shared.FormatGemini:
		return number(asMap(client["generationConfig"])["maxOutputTokens"])
	}
	if n := number(client["max_tokens"]); n > 0 {
		return n
	}
	return number(client["max_completion_tokens"])
}

// setMaxTokens fits the output limit to the model when a request crosses from
// or to the Claude format. The limit is mandatory towards Claude, where missing
// means the default, tools need room for their arguments, and a thinking budget must
// leave some for the answer.
func setMaxTokens(src, dst shared.Format, client, body, caps map[string]any) {
	ceiling := number(caps["maxOutput"])
	if ceiling <= 0 {
		ceiling = defaultMaxTokens
	}
	key := ""
	if dst == shared.FormatGemini && src == shared.FormatClaude {
		// Same rules as the OpenAI step the original goes through.
		if gc := asMap(body["generationConfig"]); gc["maxOutputTokens"] != nil {
			step := map[string]any{"max_tokens": gc["maxOutputTokens"], "tools": body["tools"]}
			setMaxTokens(src, shared.FormatOpenAI, client, step, caps)
			// Thinking may already have asked for more.
			gc["maxOutputTokens"] = min(max(number(step["max_tokens"]), number(gc["maxOutputTokens"])), ceiling)
		}
		return
	}
	switch {
	case dst == shared.FormatClaude:
		key = "max_tokens"
	case src != shared.FormatClaude:
		return
	case dst == shared.FormatOpenAI:
		key = "max_tokens"
	case dst == shared.FormatOpenAIResponses:
		key = "max_output_tokens"
	default:
		return
	}
	limit := number(body[key])
	if src != dst {
		if limit = clientMaxTokens(src, client); limit <= 0 {
			if dst != shared.FormatClaude {
				return // optional there: the provider decides
			}
			limit = defaultMaxTokens
		}
		if tools, _ := body["tools"].([]any); len(tools) > 0 {
			limit = max(limit, minToolTokens)
		}
		if budget := number(asMap(client["thinking"])["budget_tokens"]); budget > 0 && limit <= budget {
			limit = budget + 1024
		}
	}
	if limit <= 0 {
		return
	}
	limit = min(limit, ceiling)
	if th := asMap(body["thinking"]); dst == shared.FormatClaude && th["type"] == "enabled" {
		if budget := number(th["budget_tokens"]); budget >= limit {
			limit = min(budget+1024, ceiling)
			if budget >= limit {
				th = maps.Clone(th)
				th["budget_tokens"] = max(1024, limit-1024)
				body["thinking"] = th
			}
		}
	}
	body[key] = limit
}

// jsonSchemaAsPrompt: OpenAI-compatible servers often know json_object only.
func jsonSchemaAsPrompt(body map[string]any) {
	rf := asMap(body["response_format"])
	schema := asMap(rf["json_schema"])["schema"]
	if rf["type"] != "json_schema" || schema == nil {
		return
	}
	b, _ := json.MarshalIndent(schema, "", "  ")
	prompt := "You must respond with valid JSON that strictly follows this JSON schema:\n```json\n" + string(b) +
		"\n```\nRespond ONLY with the JSON object, no other text."
	msgs, _ := body["messages"].([]any)
	msgs = slices.Clone(msgs)
	done := false
	for i, it := range msgs {
		m := asMap(it)
		if m["role"] != "system" {
			continue
		}
		m = maps.Clone(m)
		switch c := m["content"].(type) {
		case string:
			m["content"] = c + "\n\n" + prompt
		case []any:
			m["content"] = append(slices.Clip(c), map[string]any{"type": "text", "text": "\n\n" + prompt})
		}
		msgs[i], done = m, true
		break
	}
	if !done {
		msgs = append([]any{map[string]any{"role": "system", "content": prompt}}, msgs...)
	}
	body["messages"] = msgs
	body["response_format"] = map[string]any{"type": "json_object"}
}

// serverTools are the Anthropic server tools a third-party Claude endpoint runs.
var serverTools = map[string][]string{"deepseek": {"web_search_20250305", "web_search_20260209"}}

// needToolType are endpoints that reject a tool without "type".
var needToolType = map[string]bool{"minimax": true, "minimax-cn": true}

// prepareClaude finishes a request for a Claude-format endpoint: cache
// breakpoints on the last tool, system block and assistant turn, and nothing
// that only Anthropic understands for the other vendors. body must not share
// data with the client's request.
func prepareClaude(p catalog.Provider, body map[string]any) {
	anthropic := p.ID == "claude" || p.Custom
	hour := func() map[string]any { return map[string]any{"type": "ephemeral", "ttl": "1h"} }
	if !anthropic {
		delete(body, "context_management")
	}
	if sys, _ := body["system"].([]any); len(sys) > 0 {
		for _, b := range sys {
			delete(asMap(b), "cache_control")
		}
		if last := asMap(sys[len(sys)-1]); last != nil {
			last["cache_control"] = hour()
		}
	}
	msgs, _ := body["messages"].([]any)
	marked := false
	for i := len(msgs) - 1; i >= 0; i-- {
		m := asMap(msgs[i])
		blocks, _ := m["content"].([]any)
		for _, b := range blocks {
			delete(asMap(b), "cache_control")
		}
		if marked || m["role"] != "assistant" || len(blocks) == 0 {
			continue
		}
		marked = markLastBlock(blocks)
	}
	if tools, ok := body["tools"].([]any); ok {
		tools = claudeTools(p, tools)
		for i, last := len(tools)-1, false; i >= 0; i-- {
			t := asMap(tools[i])
			delete(t, "cache_control")
			if !last && t != nil && t["defer_loading"] != true {
				t["cache_control"], last = hour(), true
			}
		}
		if body["tools"] = tools; len(tools) == 0 {
			delete(body, "tools")
			delete(body, "tool_choice")
		}
	}
	if !anthropic {
		hoistToolImages(msgs)
	}
	if len(msgs) == 0 {
		return
	}
	// The results of a tool loop are read again by its next step.
	if last := asMap(msgs[len(msgs)-1]); last["role"] == "user" {
		blocks, _ := last["content"].([]any)
		if slices.ContainsFunc(blocks, func(b any) bool { return asMap(b)["type"] == "tool_result" }) {
			markLastBlock(blocks)
		}
	}
}

func markLastBlock(blocks []any) bool {
	for i := len(blocks) - 1; i >= 0; i-- {
		b := asMap(blocks[i])
		if b == nil || b["type"] == "thinking" || b["type"] == "redacted_thinking" {
			continue // these take no cache_control
		}
		b["cache_control"] = map[string]any{"type": "ephemeral"}
		return true
	}
	return false
}

// anchorClaudeCache puts the cache breakpoints of a Claude Code request where
// they hold after the token savers changed it (9router anchorClaudeCache):
// last system block and tool for an hour, last assistant turn and the final
// tool results for five minutes, at most four in all. body is not changed.
func anchorClaudeCache(body map[string]any) map[string]any {
	body, _ = cloneJSON(body).(map[string]any)
	hour := func() map[string]any { return map[string]any{"type": "ephemeral", "ttl": "1h"} }
	msgs, _ := body["messages"].([]any)
	content := func(m any) []any { c, _ := asMap(m)["content"].([]any); return c }
	for _, m := range msgs {
		if c, ok := asMap(m)["content"].(map[string]any); ok {
			delete(c, "cache_control")
			asMap(m)["content"] = []any{c}
		}
	}
	var marked []map[string]any // the client's markers outside the head
	heads := 0
	head := func(list []any, at int) {
		for i, v := range list {
			if b := asMap(v); b != nil && i == at {
				b["cache_control"] = hour()
				heads++
			} else {
				delete(b, "cache_control")
			}
		}
	}
	sys, _ := body["system"].([]any)
	head(sys, len(sys)-1)
	tools, _ := body["tools"].([]any)
	lastTool := len(tools) - 1
	for lastTool >= 0 && asMap(tools[lastTool])["defer_loading"] == true {
		lastTool--
	}
	head(tools, lastTool)
	for _, m := range msgs {
		for _, b := range content(m) {
			if asMap(b)["cache_control"] != nil {
				marked = append(marked, asMap(b))
			}
		}
	}
	if heads+len(marked) >= 4 {
		// The client spent the budget itself: keep its last markers.
		for _, b := range marked[:heads+len(marked)-4] {
			delete(b, "cache_control")
		}
		return body
	}
	for _, b := range marked {
		delete(b, "cache_control")
	}
	anchored := false
	for i := len(msgs) - 1; i >= 0 && !anchored; i-- {
		anchored = asMap(msgs[i])["role"] == "assistant" && markLastBlock(content(msgs[i]))
	}
	for i := len(msgs) - 1; i >= 0 && !anchored; i-- {
		anchored = markLastBlock(content(msgs[i])) // first turn: no assistant yet
	}
	if len(msgs) > 0 && asMap(msgs[len(msgs)-1])["role"] == "user" {
		last := content(msgs[len(msgs)-1])
		has := func(key string, want any) bool {
			return slices.ContainsFunc(last, func(b any) bool {
				v := asMap(b)[key]
				return v != nil && (want == nil || v == want)
			})
		}
		if has("type", "tool_result") && !has("cache_control", nil) {
			markLastBlock(last)
		}
	}
	return body
}

func cloneJSON(v any) any {
	switch v := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for k, e := range v {
			out[k] = cloneJSON(e)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, e := range v {
			out[i] = cloneJSON(e)
		}
		return out
	}
	return v
}

// truthy is JavaScript's test, for a JSON value.
func truthy(v any) bool { return v != nil && v != "" && v != false && v != 0.0 }

// claudeTools drops the server tools the provider does not run.
func claudeTools(p catalog.Provider, tools []any) []any {
	if p.ID == "claude" {
		return tools
	}
	allowed, listed := serverTools[p.ID]
	out := make([]any, 0, len(tools))
	for _, raw := range tools {
		t := asMap(raw)
		typ, _ := t["type"].(string)
		plain := typ == "" || typ == "function" || typ == "custom"
		if t == nil || (!plain && !slices.Contains(allowed, typ)) {
			continue
		}
		if fn := asMap(t["function"]); fn != nil {
			t = map[string]any{"name": fn["name"], "description": fn["description"], "input_schema": fn["parameters"]}
		}
		if plain && !listed {
			delete(t, "type")
		}
		if needToolType[p.ID] {
			t["type"] = "custom"
		}
		out = append(out, t)
	}
	return out
}

// hoistToolImages moves screenshots out of tool results into the same user
// turn: endpoints other than Anthropic drop them inside a result.
func hoistToolImages(msgs []any) {
	for _, it := range msgs {
		m := asMap(it)
		blocks, _ := m["content"].([]any)
		if m["role"] != "user" {
			continue
		}
		var moved []any
		for _, raw := range blocks {
			b := asMap(raw)
			inner, _ := b["content"].([]any)
			if b["type"] != "tool_result" {
				continue
			}
			var images, rest []any
			for _, c := range inner {
				if asMap(c)["type"] == "image" {
					images = append(images, c)
				} else {
					rest = append(rest, c)
				}
			}
			if len(images) == 0 {
				continue
			}
			if len(rest) == 0 {
				rest = []any{map[string]any{"type": "text", "text": "(image attached below)"}}
			}
			b["content"] = rest
			id, _ := b["tool_use_id"].(string)
			moved = append(moved, map[string]any{"type": "text", "text": "[Image from tool result " + id + "]"})
			moved = append(moved, images...)
		}
		if len(moved) > 0 {
			m["content"] = append(slices.Clip(blocks), moved...)
		}
	}
}

// dropRefusedParams removes what the provider or model answers with an error.
// Messages are copied first: the client's are shared with later attempts.
func dropRefusedParams(p catalog.Provider, model string, body, caps map[string]any) {
	if !plainExecutors[p.Executor] && p.Executor != catalog.ExecutorClaude {
		return
	}
	if msgs, ok := body["messages"].([]any); ok {
		msgs = slices.Clone(msgs)
		for i, m := range msgs {
			if mm := asMap(m); mm != nil {
				msgs[i] = maps.Clone(mm)
			}
		}
		body["messages"] = msgs
	}
	if p.ID == "nvidia" && body["tools"] != nil { // its schemas are rewritten in depth
		if raw, err := json.Marshal(body["tools"]); err == nil {
			var tools []any
			if json.Unmarshal(raw, &tools) == nil {
				body["tools"] = tools
			}
		}
	}
	upstream.StripUnsupportedParams(p.ID, model, body)
	low := strings.ToLower(model)
	if hi := number(caps["maxOutput"]); hi > 0 && p.ID == "volcengine-ark" && (strings.Contains(low, "glm-5") || strings.Contains(low, "kimi")) {
		for _, k := range []string{"max_tokens", "max_completion_tokens"} {
			if number(body[k]) > hi {
				body[k] = hi
			}
		}
	}
}

// shapeForModel adapts a translated body to the model it goes to. client is
// the request before translation, level the suffix of the model name. It returns the body to use from then on.
func (s *ChatService) shapeForModel(p catalog.Provider, src, dst shared.Format, model, level string, client, body, caps map[string]any) (shaped map[string]any) {
	defer func() { dropRefusedParams(p, model, shaped, caps) }()
	if caps == nil {
		return body
	}
	if plainExecutors[p.Executor] || p.Executor == catalog.ExecutorClaude || p.Executor == catalog.ExecutorBedrock {
		id := p.ID
		if p.Custom && dst != shared.FormatClaude {
			id = "openai-compatible-" + p.ID
		}
		t := translator.ThinkingTarget{Format: dst, Model: model, Caps: caps, Override: level, BudgetPassthrough: p.Custom && dst != shared.FormatClaude}
		if s.d.Levels != nil {
			t.Levels = s.d.Levels(id, model, caps)
		}
		if s.d.ThinkingFormat != nil {
			t.Declared = s.d.ThinkingFormat(p.ID, dst)
		}
		translator.NormalizeThinking(t, client, body)
	}
	if dst == shared.FormatClaude && (plainExecutors[p.Executor] || claudeWire[p.Executor]) {
		// A deep copy: the client's messages are shared with later attempts.
		if raw, err := json.Marshal(body); err == nil {
			var own map[string]any
			if json.Unmarshal(raw, &own) == nil {
				body = own
			}
		}
		if off, _ := caps["thinkingOffType"].(string); off != "" && asMap(body["thinking"])["type"] == "disabled" {
			body["thinking"] = map[string]any{"type": off}
		}
		if caps["forcedToolChoice"] == false {
			if tc := asMap(body["tool_choice"]); tc["type"] == "any" || tc["type"] == "tool" {
				auto := map[string]any{"type": "auto"}
				if v, ok := tc["disable_parallel_tool_use"]; ok {
					auto["disable_parallel_tool_use"] = v
				}
				body["tool_choice"] = auto
			}
		}
		if needToolType[p.ID] && caps["thinkingEffortSupported"] != true { // MiniMax refuses it
			delete(body, "output_config")
		}
		prepareClaude(p, body)
	}
	setMaxTokens(src, dst, client, body, caps)
	if p.ID == "agentastic" {
		liftTinyOutputLimit(body)
	}
	if p.Custom && dst == shared.FormatOpenAI {
		jsonSchemaAsPrompt(body)
	}
	return body
}

// liftTinyOutputLimit raises an output limit the provider would refuse to a
// floor it accepts, in whichever field carries it.
func liftTinyOutputLimit(body map[string]any) {
	for _, k := range []string{"max_tokens", "max_output_tokens", "max_completion_tokens"} {
		if n, present := body[k]; present {
			if v := number(n); v > 0 && v < minAgentasticTokens {
				body[k] = float64(minAgentasticTokens)
			}
		}
	}
}
