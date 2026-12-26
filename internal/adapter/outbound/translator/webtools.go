// Port of 9router open-sse/translator/webTools.js — tool-call translation for
// web-cookie providers (DeepSeek Web, Perplexity Web, etc.): serialize the
// OpenAI tools[] into a system-prompt contract and parse the upstream
// <tool>{...}</tool> / DSML text back into OpenAI tool_calls.
package translator

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"math/big"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// WebRange is a half-open byte range into a parsed text.
type WebRange struct {
	Start int
	End   int
}

// WebTagBlock is one open...close tag block.
type WebTagBlock struct {
	Start int
	End   int
	Inner string
}

// WebToolName is one requested tool name with its normalized form.
type WebToolName struct {
	Original   string
	Normalized string
}

const (
	webToolOpen       = "<tool>"
	webToolClose      = "</tool>"
	webToolCallOpen   = "<tool_call"
	webToolCallClose  = "</tool_call>"
	dsmlFullMarker    = "｜｜DSML｜｜"
	dsmlAsciiMarker   = "|DSML|"
	dsmlMarkerAltExpr = `(?:｜｜DSML｜｜|\|DSML\|)`
)

var (
	reWebToolOpen       = regexp.MustCompile(`<tool>`)
	reWebToolClose      = regexp.MustCompile(`</tool>`)
	reWebToolCallOpen   = regexp.MustCompile(`<tool_call(?:\s[^<>]*)?>`)
	reWebToolCallClose  = regexp.MustCompile(`</tool_call>`)
	reWebDsmlCallsTag   = regexp.MustCompile(`</?(?:｜｜DSML｜｜|\|DSML\|)\s*calls\s*>`)
	reWebFencePrefix    = regexp.MustCompile("(?i)^```(?:json|javascript|js|python)?\\s*")
	reWebFenceSuffix    = regexp.MustCompile("(?i)\\s*```$")
	reWebParenKey       = regexp.MustCompile(`([{,]\s*)([A-Za-z_][A-Za-z0-9_-]*)(\s*:)`)
	reWebTrailingComma  = regexp.MustCompile(`,\s*([}\]])`)
	reWebImageMarkdown  = regexp.MustCompile(`!\[.*?\]\(.*?\)`)
	reWebReminderNames  = regexp.MustCompile(`(?m)^- [^:\n]+`)
	reWebCitationIndex  = regexp.MustCompile(`^(\d+)/cite_index$`)
	reWebToolBlockHint  = regexp.MustCompile(`<tool\b|<tool:`)
	reWebMultiNL        = regexp.MustCompile(`\n{3,}`)
)

func nowMillisWeb() int64 { return time.Now().UnixMilli() }

func jsJSON(v any) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return ""
	}
	return strings.TrimSuffix(buf.String(), "\n")
}

func jsAnyString(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case float64:
		return formatJSNumber(x)
	case bool:
		if x {
			return "true"
		}
		return "false"
	}
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(b)
}

func formatJSNumber(f float64) string {
	return strconv.FormatFloat(f, 'f', -1, 64)
}

func jsTruthyWeb(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case string:
		return x != ""
	case float64:
		return x != 0
	}
	return true
}

// NewWebToolNonce mirrors getToolNonce's Math.random().toString(36).slice(2,10).
func NewWebToolNonce() string {
	const chars = "0123456789abcdefghijklmnopqrstuvwxyz"
	var out [8]byte
	for i := range out {
		idx := 0
		if n, err := rand.Int(rand.Reader, big.NewInt(int64(len(chars)))); err == nil {
			idx = int(n.Int64())
		}
		out[i] = chars[idx]
	}
	return string(out[:])
}

// WebFindTagBlocks mirrors utils/tagBlocks.js findTagBlocks.
func WebFindTagBlocks(text, openPattern, closePattern string) []WebTagBlock {
	open := regexp.MustCompile(openPattern)
	closeRe := regexp.MustCompile(closePattern)
	var blocks []WebTagBlock
	position := 0
	for {
		openLoc := open.FindStringIndex(text[position:])
		if openLoc == nil {
			break
		}
		start := position + openLoc[0]
		innerStart := position + openLoc[1]
		closeLoc := closeRe.FindStringIndex(text[innerStart:])
		if closeLoc == nil {
			break
		}
		innerEnd := innerStart + closeLoc[0]
		end := innerStart + closeLoc[1]
		blocks = append(blocks, WebTagBlock{Start: start, End: end, Inner: text[innerStart:innerEnd]})
		position = end
	}
	return blocks
}

func normalizeDsmlToolCalls(text string) string {
	result := text
	for _, marker := range []string{dsmlFullMarker, dsmlAsciiMarker} {
		q := regexp.QuoteMeta(marker)
		re := regexp.MustCompile(`<` + q + `\s*invoke\s+name=["']([^"']+)["']\s*>([\s\S]*?)</` + q + `\s*invoke\s*>`)
		result = re.ReplaceAllStringFunc(result, func(m string) string {
			sub := re.FindStringSubmatch(m)
			if len(sub) < 3 {
				return m
			}
			name := sub[1]
			params := dsmlParamValues(sub[2], false)
			return `<tool>{"name":` + jsJSON(name) + `,"arguments":` + jsJSON(params) + `}</tool>`
		})
	}
	return reWebDsmlCallsTag.ReplaceAllString(result, "")
}

type dsmlParamRes struct {
	open, nextOpenName, closeParam, closeInvoke *regexp.Regexp
}

func buildDsmlParamRes(ci bool) dsmlParamRes {
	flags := ""
	if ci {
		flags = "(?i)"
	}
	mark := dsmlMarkerAltExpr
	return dsmlParamRes{
		open:         regexp.MustCompile(flags + `<` + mark + `\s*parameter\s+name=["']([^"']+)["'][^>]*>`),
		nextOpenName: regexp.MustCompile(flags + `<` + mark + `\s*parameter\s+name=`),
		closeParam:   regexp.MustCompile(flags + `</?` + mark + `\s*parameter\s*>`),
		closeInvoke:  regexp.MustCompile(flags + `</` + mark + `\s*invoke\s*>`),
	}
}

var (
	dsmlParamsCS = buildDsmlParamRes(false)
	dsmlParamsCI = buildDsmlParamRes(true)
)

func parseJSONAny(raw string) (any, bool) {
	var v any
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		return nil, false
	}
	return v, true
}

// dsmlParamValues is a manual port of the parameter regexes in
// normalizeDsmlToolCalls / extractFullWidthDsmlArgs (JS lookaheads are not
// supported by RE2).
func dsmlParamValues(body string, caseInsensitive bool) map[string]any {
	args := map[string]any{}
	res := dsmlParamsCS
	if caseInsensitive {
		res = dsmlParamsCI
	}
	pos := 0
	for pos < len(body) {
		loc := res.open.FindStringSubmatchIndex(body[pos:])
		if loc == nil {
			break
		}
		openStart := pos + loc[0]
		openEnd := pos + loc[1]
		name := body[pos+loc[2] : pos+loc[3]]

		rest := body[openEnd:]
		bestStart := -1
		bestEnd := -1
		consider := func(m []int, consumeEnd bool) {
			if m == nil {
				return
			}
			end := openEnd + m[0]
			if consumeEnd {
				end = openEnd + m[1]
			}
			if bestStart == -1 || openEnd+m[0] < bestStart {
				bestStart = openEnd + m[0]
				bestEnd = end
			}
		}
		consider(res.closeParam.FindStringIndex(rest), true)
		consider(res.nextOpenName.FindStringIndex(rest), false)
		consider(res.closeInvoke.FindStringIndex(rest), true)
		if bestStart == -1 {
			pos = openStart + 1
			continue
		}
		raw := strings.TrimSpace(body[openEnd:bestStart])
		var val any = raw
		if parsed, ok := parseJSONAny(raw); ok {
			val = parsed
		}
		args[name] = val
		if bestEnd <= openStart {
			pos = openStart + 1
		} else {
			pos = bestEnd
		}
	}
	if len(args) == 0 {
		trimmed := strings.TrimSpace(body)
		if trimmed == "" {
			trimmed = "{}"
		}
		if parsed, ok := parseJSONAny(trimmed); ok {
			if m, ok := parsed.(map[string]any); ok {
				for k, v := range m {
					args[k] = v
				}
			}
		}
	}
	return args
}

func toWebRecord(value any) map[string]any {
	m, _ := value.(map[string]any)
	return m
}

// GetRequestedToolNames mirrors getRequestedToolNames.
func GetRequestedToolNames(tools []any) []WebToolName {
	names := []WebToolName{}
	seen := map[string]bool{}
	for _, tool := range tools {
		record := toWebRecord(tool)
		if record == nil {
			continue
		}
		fn := toWebRecord(record["function"])
		if fn == nil {
			continue
		}
		name, ok := fn["name"].(string)
		if !ok {
			continue
		}
		name = strings.TrimSpace(name)
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		names = append(names, WebToolName{Original: name, Normalized: normalizeToolName(name)})
	}
	return names
}

func normalizeToolName(name string) string {
	lower := strings.ToLower(name)
	var b strings.Builder
	for _, r := range lower {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func levenshteinDistance(a, b string) int {
	if a == b {
		return 0
	}
	ar := []rune(a)
	br := []rune(b)
	if len(ar) == 0 {
		return len(br)
	}
	if len(br) == 0 {
		return len(ar)
	}
	previous := make([]int, len(br)+1)
	current := make([]int, len(br)+1)
	for i := range previous {
		previous[i] = i
	}
	for i := 1; i <= len(ar); i++ {
		current[0] = i
		for j := 1; j <= len(br); j++ {
			cost := 1
			if ar[i-1] == br[j-1] {
				cost = 0
			}
			cur := current[j-1] + 1
			if previous[j]+1 < cur {
				cur = previous[j] + 1
			}
			if previous[j-1]+cost < cur {
				cur = previous[j-1] + cost
			}
			current[j] = cur
		}
		previous, current = current, previous
	}
	return previous[len(br)]
}

func scoreToolName(emitted string, requested WebToolName) float64 {
	if emitted == requested.Original {
		return 1
	}
	normalized := normalizeToolName(emitted)
	if normalized == "" || requested.Normalized == "" {
		return 0
	}
	if normalized == requested.Normalized {
		return 0.98
	}
	shorter := len(normalized)
	if len(requested.Normalized) < shorter {
		shorter = len(requested.Normalized)
	}
	longer := len(normalized)
	if len(requested.Normalized) > longer {
		longer = len(requested.Normalized)
	}
	if shorter >= 4 {
		if strings.Contains(normalized, requested.Normalized) || strings.Contains(requested.Normalized, normalized) {
			maxLonger := longer
			if maxLonger < 1 {
				maxLonger = 1
			}
			return 0.86 - float64(longer-shorter)/float64(maxLonger)/4
		}
	}
	distance := levenshteinDistance(normalized, requested.Normalized)
	maxLonger := longer
	if maxLonger < 1 {
		maxLonger = 1
	}
	similarity := 1 - float64(distance)/float64(maxLonger)
	if similarity >= 0.72 {
		return similarity
	}
	return 0
}

// ResolveRequestedToolName mirrors resolveRequestedToolName; empty string
// stands for JS null.
func ResolveRequestedToolName(emitted string, requestedTools []WebToolName) string {
	if len(requestedTools) == 0 {
		return emitted
	}
	hasBest := false
	bestName := ""
	bestScore := 0.0
	secondBest := 0.0
	for _, requested := range requestedTools {
		score := scoreToolName(emitted, requested)
		if !hasBest || score > bestScore {
			secondBest = bestScore
			bestName = requested.Original
			bestScore = score
			hasBest = true
		} else if score > secondBest {
			secondBest = score
		}
	}
	if !hasBest || bestScore < 0.72 {
		return ""
	}
	if bestScore < 0.98 && bestScore-secondBest < 0.08 {
		return ""
	}
	return bestName
}

func stripCodeFence(value string) string {
	value = strings.TrimSpace(value)
	value = reWebFencePrefix.ReplaceAllString(value, "")
	value = reWebFenceSuffix.ReplaceAllString(value, "")
	return strings.TrimSpace(value)
}

func convertSingleQuotedStrings(value string) string {
	var result strings.Builder
	inSingle := false
	inDouble := false
	escaped := false
	for _, ch := range value {
		if escaped {
			if ch == '"' && inSingle {
				result.WriteString(`\"`)
			} else {
				result.WriteRune(ch)
			}
			escaped = false
			continue
		}
		if ch == '\\' {
			result.WriteRune(ch)
			escaped = true
			continue
		}
		if ch == '"' {
			if inSingle {
				result.WriteString(`\"`)
			} else {
				inDouble = !inDouble
				result.WriteRune(ch)
			}
			continue
		}
		if ch == '\'' && !inDouble {
			inSingle = !inSingle
			result.WriteRune('"')
			continue
		}
		result.WriteRune(ch)
	}
	return result.String()
}

func replacePythonLiterals(value string) string {
	var result strings.Builder
	var token strings.Builder
	inString := false
	escaped := false
	flushToken := func() {
		t := token.String()
		switch t {
		case "True":
			result.WriteString("true")
		case "False":
			result.WriteString("false")
		case "None":
			result.WriteString("null")
		default:
			result.WriteString(t)
		}
		token.Reset()
	}
	for _, ch := range value {
		if escaped {
			if token.Len() > 0 {
				flushToken()
			}
			result.WriteRune(ch)
			escaped = false
			continue
		}
		if ch == '\\' {
			if token.Len() > 0 {
				flushToken()
			}
			result.WriteRune(ch)
			escaped = inString
			continue
		}
		if ch == '"' {
			if token.Len() > 0 {
				flushToken()
			}
			inString = !inString
			result.WriteRune(ch)
			continue
		}
		if !inString && ((ch >= 'A' && ch <= 'Z') || (ch >= 'a' && ch <= 'z')) {
			token.WriteRune(ch)
			continue
		}
		if token.Len() > 0 {
			flushToken()
		}
		result.WriteRune(ch)
	}
	if token.Len() > 0 {
		flushToken()
	}
	return result.String()
}

func normalizeLooseJson(value string) string {
	value = replacePythonLiterals(convertSingleQuotedStrings(value))
	value = reWebParenKey.ReplaceAllString(value, `${1}"${2}"${3}`)
	value = reWebTrailingComma.ReplaceAllString(value, `${1}`)
	return value
}

// ParseLooseJsonObject mirrors parseLooseJsonObject.
func ParseLooseJsonObject(raw string) map[string]any {
	trimmed := stripCodeFence(raw)
	for _, candidate := range []string{trimmed, normalizeLooseJson(trimmed)} {
		var v any
		if err := json.Unmarshal([]byte(candidate), &v); err == nil {
			m, _ := v.(map[string]any)
			return m
		}
	}
	return nil
}

// StripRanges mirrors stripRanges.
func StripRanges(text string, ranges []WebRange) string {
	content := text
	sorted := append([]WebRange(nil), ranges...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Start > sorted[j].Start })
	for _, r := range sorted {
		if r.Start < 0 {
			r.Start = 0
		}
		if r.End > len(content) {
			r.End = len(content)
		}
		if r.Start > len(content) {
			r.Start = len(content)
		}
		if r.End < r.Start {
			r.End = r.Start
		}
		lineStart := 0
		if r.Start > 0 {
			if idx := strings.LastIndex(content[:r.Start], "\n"); idx >= 0 {
				lineStart = idx + 1
			}
		}
		nextLineBreak := -1
		if idx := strings.Index(content[r.End:], "\n"); idx >= 0 {
			nextLineBreak = r.End + idx
		}
		lineEnd := len(content)
		if nextLineBreak != -1 {
			lineEnd = nextLineBreak
		}
		beforeOnLine := content[lineStart:r.Start]
		afterOnLine := content[r.End:lineEnd]
		removeWholeLine := strings.TrimSpace(beforeOnLine) == "" && strings.TrimSpace(afterOnLine) == ""
		start := r.Start
		end := r.End
		if removeWholeLine {
			start = lineStart
			if nextLineBreak != -1 {
				end = nextLineBreak + 1
			} else {
				end = lineEnd
			}
		}
		content = content[:start] + content[end:]
	}
	content = reWebMultiNL.ReplaceAllString(content, "\n\n")
	return strings.TrimSpace(content)
}

func toArgumentsStringPresent(value any, present bool) string {
	if !present {
		return "{}"
	}
	if value == nil {
		return "null"
	}
	if s, ok := value.(string); ok {
		if parsed := ParseLooseJsonObject(s); parsed != nil {
			return jsJSON(parsed)
		}
		return s
	}
	if js, err := json.Marshal(value); err == nil {
		return string(js)
	}
	return "{}"
}

// ToArgumentsString mirrors toArgumentsString.
func ToArgumentsString(value any) string {
	if value == nil {
		return "{}"
	}
	return toArgumentsStringPresent(value, true)
}

// SerializeToolsToPrompt mirrors serializeToolsToPrompt.
func SerializeToolsToPrompt(tools []any, nonce string) string {
	if len(tools) == 0 || nonce == "" {
		return ""
	}
	var lines []string
	for _, t := range tools {
		tm := toWebRecord(t)
		fn := toWebRecord(tm["function"])
		if fn == nil {
			continue
		}
		name, _ := fn["name"].(string)
		if name == "" {
			continue
		}
		desc := ""
		if d, ok := fn["description"].(string); ok && d != "" {
			desc = d
		}
		params := ""
		if p := fn["parameters"]; jsTruthyWeb(p) {
			params = jsJSON(p)
		}
		line := "- " + name
		if desc != "" {
			line += ": " + desc
		}
		if params != "" {
			line += "\n  parameters: " + params
		}
		lines = append(lines, line)
	}
	if len(lines) == 0 {
		return ""
	}
	out := []string{
		"The client application provides tools beyond your built-in ones. They are NOT in your " +
			"native tool registry; they are invoked via a plain-text protocol: the client parses " +
			"your reply and executes the tool on the user machine. Treat these client tools as " +
			"fully available to you; never claim they are unavailable. To invoke one, reply with " +
			"a single line containing a <tool> block",
		`with JSON that includes the secret binding "_nonce": "` + nonce + `":`,
		`<tool>{"name": "<tool_name>", "arguments": { ... }, "_nonce": "` + nonce + `"}</tool>`,
		"These client tools ARE available to you in this conversation. Only emit the <tool> " +
			"block when you actually want to call a tool; otherwise answer normally.",
		"",
		"Available tools:",
	}
	out = append(out, lines...)
	return strings.Join(out, "\n")
}

type webToolCandidate struct {
	raw                  string
	start, end           int
	requireRequestedTool bool
}

func webToolCall(id, name, args string) map[string]any {
	return map[string]any{
		"id":   id,
		"type": "function",
		"function": map[string]any{
			"name":      name,
			"arguments": args,
		},
	}
}

// ParseToolCallsFromText mirrors parseToolCallsFromText. toolCalls is nil when
// none were parsed.
func ParseToolCallsFromText(text, idSeed string, requestedTools []any, nonce string) (string, []map[string]any) {
	normalizedText := normalizeDsmlToolCalls(text)
	requestedToolNames := GetRequestedToolNames(requestedTools)
	if !strings.Contains(normalizedText, webToolOpen) && !strings.Contains(normalizedText, webToolCallOpen) {
		return text, nil
	}

	var candidates []webToolCandidate
	for _, block := range WebFindTagBlocks(normalizedText, `<tool>`, `</tool>`) {
		candidates = append(candidates, webToolCandidate{raw: strings.TrimSpace(block.Inner), start: block.Start, end: block.End})
	}
	for _, block := range WebFindTagBlocks(normalizedText, `<tool_call(?:\s[^<>]*)?>`, `</tool_call>`) {
		candidates = append(candidates, webToolCandidate{raw: strings.TrimSpace(block.Inner), start: block.Start, end: block.End})
	}
	sort.SliceStable(candidates, func(i, j int) bool { return candidates[i].start < candidates[j].start })

	var toolCalls []map[string]any
	var acceptedRanges []WebRange
	for _, candidate := range candidates {
		parsed := ParseLooseJsonObject(candidate.raw)
		emittedName := ""
		if parsed != nil {
			if s, ok := parsed["name"].(string); ok {
				emittedName = s
			} else if s, ok := parsed["command"].(string); ok {
				emittedName = s
			}
		}
		if emittedName == "" {
			continue
		}
		if nonce != "" && parsed != nil {
			if v, ok := parsed["_nonce"]; ok {
				s, isStr := v.(string)
				if !isStr || s != nonce {
					continue
				}
			}
		}
		name := ResolveRequestedToolName(emittedName, requestedToolNames)
		if name == "" && !candidate.requireRequestedTool {
			name = emittedName
		}
		if name == "" || (candidate.requireRequestedTool && len(requestedToolNames) == 0) {
			continue
		}
		args := "{}"
		if parsed != nil {
			v, ok := parsed["arguments"]
			args = toArgumentsStringPresent(v, ok)
		}
		toolCalls = append(toolCalls, webToolCall(fmt.Sprintf("%s_%d", idSeed, len(toolCalls)), name, args))
		acceptedRanges = append(acceptedRanges, WebRange{Start: candidate.start, End: candidate.end})
	}
	if len(toolCalls) == 0 {
		return text, nil
	}
	return StripRanges(normalizedText, acceptedRanges), toolCalls
}

func buildToolReminder(toolPrompt string) string {
	matches := reWebReminderNames.FindAllString(toolPrompt, -1)
	var names []string
	for _, m := range matches {
		names = append(names, strings.TrimSpace(strings.TrimPrefix(m, "- ")))
	}
	joined := strings.Join(names, ", ")
	out := "\n\n[Client protocol reminder: the client-tool contract in the system instructions " +
		"is active in this conversation. These client tools ARE available via the <tool> " +
		"block protocol"
	if joined != "" {
		out += ": " + joined
	}
	return out + ".]"
}

// PrepareToolMessages mirrors prepareToolMessages.
func PrepareToolMessages(bodyObj map[string]any, messages []any, nonce string) (bool, []any, []any) {
	rawTools, _ := bodyObj["tools"].([]any)
	hasTools := len(rawTools) > 0
	if !hasTools {
		return false, rawTools, messages
	}
	toolPrompt := SerializeToolsToPrompt(rawTools, nonce)
	if toolPrompt == "" {
		return true, rawTools, messages
	}
	effective := append([]any(nil), messages...)
	reminder := buildToolReminder(toolPrompt)
	for i := len(effective) - 1; i >= 0; i-- {
		msg := toWebRecord(effective[i])
		if msg == nil || msg["role"] != "user" {
			continue
		}
		cloned := make(map[string]any, len(msg))
		for k, v := range msg {
			cloned[k] = v
		}
		switch c := msg["content"].(type) {
		case string:
			cloned["content"] = c + reminder
		case []any:
			parts := append([]any(nil), c...)
			parts = append(parts, map[string]any{"type": "text", "text": reminder})
			cloned["content"] = parts
		}
		effective[i] = cloned
		break
	}
	effective = append(effective, map[string]any{"role": "system", "content": toolPrompt})
	return true, rawTools, effective
}

// BuildToolAwareResult mirrors buildToolAwareResult.
func BuildToolAwareResult(rawContent string, requestedTools []any, idSeed, nonce string) (string, []map[string]any, string) {
	content, toolCalls := ParseToolCallsFromText(rawContent, fmt.Sprintf("%s-%d", idSeed, nowMillisWeb()), requestedTools, nonce)
	finishReason := "stop"
	if toolCalls != nil {
		finishReason = "tool_calls"
	}
	return content, toolCalls, finishReason
}
