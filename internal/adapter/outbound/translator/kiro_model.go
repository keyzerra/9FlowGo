package translator

import (
	"math"
	"regexp"
	"strconv"
	"strings"
)

// Port of the pure half of 9router open-sse/config/kiroConstants.js: model-id
// folding, the synthetic -thinking / -agentic suffixes, the reasoning trigger
// and Kiro's schema-specific effort fields. The identity headers and the
// endpoint table live with the executor (upstream/kiro_client.go).

const (
	kiroAgenticSuffix     = "-agentic"
	kiroThinkingSuffix    = "-thinking"
	kiroDefaultImageMime  = "image/png"
	KiroThinkingBudgetDef = 16000
	// KiroThinkingBudgetMax is the ceiling Kiro accepts.
	KiroThinkingBudgetMax = 32000
)

var (
	// kiroSnapshotRe matches Anthropic's date-suffixed ids (…-20250929).
	kiroSnapshotRe = regexp.MustCompile(`-\d{8}$`)
	kiroVersionRe  = regexp.MustCompile(`(?:^|[/.])claude(?:[/.][a-z]+)*[/.](\d+)(?:[/.](\d+))?(?:[/.]|$)`)
	kiroGpt56Re    = regexp.MustCompile(`(?:^|[/.])gpt[/.]5[/.]6(?:[/.]|$)`)
)

// NormalizeKiroUpstreamModelID folds an Anthropic id onto the alias Kiro
// accepts; its data plane answers anything else with 400 INVALID_MODEL_ID.
// Unknown ids pass through so operators can reach models added upstream first.
func NormalizeKiroUpstreamModelID(model string) string {
	if model == "" {
		return model
	}
	id := kiroSnapshotRe.ReplaceAllString(strings.ToLower(model), "")
	has := func(parts ...string) bool {
		for _, p := range parts {
			if strings.Contains(id, p) {
				return true
			}
		}
		return false
	}
	switch {
	case has("sonnet"):
		switch {
		case has("5.5", "5-5"):
			return "claude-sonnet-5.5"
		case has("4.6", "4-6"):
			return "claude-sonnet-4.6"
		case has("sonnet-5", "sonnet.5"):
			return "claude-sonnet-5"
		case has("4.5", "4-5"):
			return "claude-sonnet-4.5"
		case has("sonnet-4", "sonnet.4"):
			return "claude-sonnet-4"
		}
		return "claude-sonnet-4.5"
	case has("fable"):
		return "claude-fable-5"
	case has("opus"):
		switch {
		case has("5.5", "5-5"):
			return "claude-opus-5.5"
		case has("opus-5", "opus.5", "opus 5"):
			return "claude-opus-5"
		case has("4.8", "4-8"):
			return "claude-opus-4.8"
		case has("4.7", "4-7"):
			return "claude-opus-4.7"
		case has("4.5", "4-5"):
			return "claude-opus-4.5"
		}
		return "claude-opus-4.6"
	case has("haiku"):
		if has("5.5", "5-5") {
			return "claude-haiku-5.5"
		}
		return "claude-haiku-4.5"
	case id == "auto":
		return "auto"
	case has("deepseek"):
		return "deepseek-3.2"
	case has("glm"):
		return "glm-5"
	case has("minimax"):
		if has("2.5", "2-5") {
			return "minimax-m2.5"
		}
		return "minimax-m2.1"
	case has("qwen"):
		return "qwen3-coder-next"
	case has("kimi"):
		return "kimi-k3"
	case has("gpt"):
		switch {
		case has("terra"):
			return "gpt-5.6-terra"
		case has("luna"):
			return "gpt-5.6-luna"
		case has("sol", "5.6", "5-6"):
			return "gpt-5.6-sol"
		}
	}
	return model
}

// ResolveKiroModel splits the synthetic suffixes off a model id and folds the
// rest onto Kiro's own spelling. Neither suffix exists upstream.
func ResolveKiroModel(model string) (upstream string, agentic, thinking bool) {
	upstream = model
	if strings.HasSuffix(upstream, kiroAgenticSuffix) {
		agentic, upstream = true, strings.TrimSuffix(upstream, kiroAgenticSuffix)
	}
	if strings.HasSuffix(upstream, kiroThinkingSuffix) {
		thinking, upstream = true, strings.TrimSuffix(upstream, kiroThinkingSuffix)
	}
	return NormalizeKiroUpstreamModelID(upstream), agentic, thinking
}

// ResolveKiroModelIntent also consumes the generic model(level) override,
// which is a 9router request override rather than part of the Kiro id.
func ResolveKiroModelIntent(model string) (clean, upstream string, agentic, thinking bool, override *thinkingIntent) {
	clean, override = parseThinkingSuffix(model)
	upstream, agentic, thinking = ResolveKiroModel(clean)
	return clean, upstream, agentic, thinking, override
}

// ApplyKiroThinkingOverride writes a parsed model(level) override into a copy
// of the body, so the budget and effort readers below see it.
func ApplyKiroThinkingOverride(body map[string]any, override *thinkingIntent) map[string]any {
	if override == nil {
		return body
	}
	next := shallowCopyAny(body)
	if override.mode == "budget" {
		delete(next, "output_config")
		delete(next, "reasoning_effort")
		delete(next, "reasoning")
		next["thinking"] = map[string]any{"type": "enabled", "budget_tokens": float64(override.budget)}
		return next
	}
	effort := override.mode
	if override.mode == "level" {
		effort = override.level
	}
	config := shallowCopyAny(asMap(body["output_config"]))
	config["effort"] = effort
	next["output_config"] = config
	return next
}

// KiroAgenticSystemPrompt is the chunked-write protocol the -agentic variants
// prepend, so a large file write stays inside Kiro's 2–3 minute timeout.
const KiroAgenticSystemPrompt = `# CRITICAL: CHUNKED WRITE PROTOCOL (MANDATORY)

You MUST follow these rules for ALL file operations. Violation causes server timeouts and task failure.

## ABSOLUTE LIMITS
- **MAXIMUM 350 LINES** per single write/edit operation - NO EXCEPTIONS
- **RECOMMENDED 300 LINES** or less for optimal performance
- **NEVER** write entire files in one operation if >300 lines

## MANDATORY CHUNKED WRITE STRATEGY

### For NEW FILES (>300 lines total):
1. FIRST: Write initial chunk (first 250-300 lines) using write_to_file/fsWrite
2. THEN: Append remaining content in 250-300 line chunks using file append operations
3. REPEAT: Continue appending until complete

### For EDITING EXISTING FILES:
1. Use surgical edits (apply_diff/targeted edits) - change ONLY what's needed
2. NEVER rewrite entire files - use incremental modifications
3. Split large refactors into multiple small, focused edits

### For LARGE CODE GENERATION:
1. Generate in logical sections (imports, types, functions separately)
2. Write each section as a separate operation
3. Use append operations for subsequent sections

## EXAMPLES OF CORRECT BEHAVIOR

CORRECT: Writing a 600-line file
- Operation 1: Write lines 1-300 (initial file creation)
- Operation 2: Append lines 301-600

CORRECT: Editing multiple functions
- Operation 1: Edit function A
- Operation 2: Edit function B
- Operation 3: Edit function C

WRONG: Writing 500 lines in single operation -> TIMEOUT
WRONG: Rewriting entire file to change 5 lines -> TIMEOUT
WRONG: Generating massive code blocks without chunking -> TIMEOUT

## WHY THIS MATTERS
- Server has 2-3 minute timeout for operations
- Large writes exceed timeout and FAIL completely
- Chunked writes are FASTER and more RELIABLE
- Failed writes waste time and require retry

REMEMBER: When in doubt, write LESS per operation. Multiple small operations > one large operation.`

// ResolveKiroThinkingBudget reads the client's reasoning intent in any dialect.
// An explicit none/off/disabled wins and reports -1 (no prefix injected).
func ResolveKiroThinkingBudget(body map[string]any, headers map[string]string, model string) int {
	if cfg := extractThinking(body); cfg != nil {
		switch {
		case cfg.mode == "none", cfg.mode == "level" && cfg.level == "disabled":
			return -1
		case cfg.mode == "budget":
			return cfg.budget
		case cfg.mode == "level":
			if b := levelBudget[cfg.level]; b > 0 {
				return b
			}
			return KiroThinkingBudgetDef
		}
		return KiroThinkingBudgetDef
	}
	for name, value := range headers {
		if strings.EqualFold(name, "anthropic-beta") && strings.Contains(strings.ToLower(value), "interleaved-thinking") {
			return KiroThinkingBudgetDef
		}
	}
	if kiroHasThinkingTag(body) {
		return KiroThinkingBudgetDef
	}
	if m := strings.ToLower(model); m != "" && (strings.Contains(m, "thinking") || strings.Contains(m, "-reason")) {
		return KiroThinkingBudgetDef
	}
	return -1
}

// kiroHasThinkingTag finds the AMP/Cursor magic tag in a system or user turn.
func kiroHasThinkingTag(body map[string]any) bool {
	tagged := func(text string) bool {
		return strings.Contains(text, "<thinking_mode>enabled</thinking_mode>") ||
			strings.Contains(text, "<thinking_mode>interleaved</thinking_mode>")
	}
	for _, raw := range asSlice(body["messages"]) {
		msg := asMap(raw)
		if msg["role"] != "system" && msg["role"] != "user" {
			continue
		}
		if s, ok := msg["content"].(string); ok {
			if tagged(s) {
				return true
			}
			continue
		}
		for _, part := range asSlice(msg["content"]) {
			if s, ok := asMap(part)["text"].(string); ok && tagged(s) {
				return true
			}
		}
	}
	if s, ok := body["system"].(string); ok && tagged(s) {
		return true
	}
	return false
}

// ClampKiroThinkingBudget keeps a budget inside 1..32000.
func ClampKiroThinkingBudget(budget int) int {
	if budget <= 0 {
		budget = KiroThinkingBudgetDef
	}
	return int(math.Max(1, math.Min(KiroThinkingBudgetMax, float64(budget))))
}

// BuildKiroThinkingPrefix is the magic prefix that turns Kiro reasoning on.
func BuildKiroThinkingPrefix(budget int) string {
	return "<thinking_mode>enabled</thinking_mode>\n<max_thinking_length>" +
		strconv.Itoa(ClampKiroThinkingBudget(budget)) + "</max_thinking_length>"
}

// kiroClaudeVersion reads the major/minor of a Claude id; minor is -1 when absent.
func kiroClaudeVersion(model string) (major, minor int, ok bool) {
	m := kiroVersionRe.FindStringSubmatch(strings.ReplaceAll(strings.ToLower(model), "-", "."))
	if m == nil {
		return 0, 0, false
	}
	major, _ = strconv.Atoi(m[1])
	minor = -1
	if m[2] != "" {
		minor, _ = strconv.Atoi(m[2])
	}
	return major, minor, true
}

// kiroEffort reads the client's effort level in any dialect.
func kiroEffort(body map[string]any) string {
	effort := firstSet(asMap(body["output_config"])["effort"], body["reasoning_effort"], asMap(body["reasoning"])["effort"])
	s, ok := effort.(string)
	if !ok {
		return ""
	}
	return strings.ToLower(s)
}

// ExtractKiroEffortLevel is the Claude tier: 4.6 and older cap at max, 4.7+
// also take xhigh.
func ExtractKiroEffortLevel(body map[string]any, model string) string {
	switch level := kiroEffort(body); level {
	case "", "none", "off", "disabled":
		return ""
	case "xhigh":
		major, minor, ok := kiroClaudeVersion(model)
		if !ok || (major == 4 && minor != -1 && minor <= 6) {
			return "high"
		}
		return "xhigh"
	case "max", "low", "medium", "high":
		return level
	}
	return ""
}

// extractKiroGptEffortLevel is the GPT tier (no explicit "none" wire value).
func extractKiroGptEffortLevel(body map[string]any) string {
	switch level := kiroEffort(body); level {
	case "max":
		return "xhigh"
	case "low", "medium", "high", "xhigh":
		return level
	}
	return ""
}

// ResolveKiroEffortPath names the schema field the model's effort goes in, or
// "" when the model takes no additionalModelRequestFields. Future Claude and
// Kiro models default to supported, so a new release needs no allowlist edit.
func ResolveKiroEffortPath(model string) string {
	normalized := strings.ReplaceAll(strings.ToLower(model), "-", ".")
	if kiroGpt56Re.MatchString(normalized) {
		return "reasoning"
	}
	if !strings.Contains(normalized, "claude") {
		return ""
	}
	major, minor, ok := kiroClaudeVersion(model)
	if !ok {
		return ""
	}
	// Live smoke tests: legacy 4.5 models reject the field.
	dateSuffix := minor >= 1000
	if major < 4 || (major == 4 && (minor == -1 || minor <= 5 || dateSuffix)) {
		return ""
	}
	return "output_config"
}

// UsesKiroNativeGptEffort reports whether GPT takes the effort natively, in
// which case no thinking prefix is injected.
func UsesKiroNativeGptEffort(body map[string]any, model string) bool {
	return ResolveKiroEffortPath(model) == "reasoning" && extractKiroGptEffortLevel(body) != ""
}

// BuildKiroEffortFields is buildKiroAdditionalModelRequestFieldsForModel.
func BuildKiroEffortFields(body map[string]any, model string) map[string]any {
	path := ResolveKiroEffortPath(model)
	if path == "" {
		return nil
	}
	if path == "reasoning" {
		effort := extractKiroGptEffortLevel(body)
		if effort == "" {
			return nil
		}
		return map[string]any{"reasoning": map[string]any{"effort": effort}}
	}
	effort := ExtractKiroEffortLevel(body, model)
	if effort == "" {
		return nil
	}
	// An explicit Kiro tier wins over an injected OpenAI effort field.
	if asMap(body["output_config"])["effort"] != nil {
		return map[string]any{
			"thinking":      map[string]any{"type": "adaptive", "display": "summarized"},
			"output_config": map[string]any{"effort": effort},
		}
	}
	// For OpenAI callers Kiro streams reasoning only with an enabled budget.
	return map[string]any{"thinking": map[string]any{
		"type":          "enabled",
		"budget_tokens": float64(ClampKiroThinkingBudget(ResolveKiroThinkingBudget(body, nil, ""))),
	}}
}
