// Port of 9router open-sse/executors/grok-web-tools.js — Grok Web client-tool
// bridge: CLIENT_TOOLS manifest injection, native tool-card mapping, and
// <tool_call> markup fallback.
package upstream

import (
	"encoding/json"
	"regexp"
	"sort"
	"strings"
)

type grokTool struct {
	Name        string
	Description string
	Parameters  map[string]any
}

type grokToolRegistry struct {
	Enabled            bool
	ToolsByName        map[string]*grokTool
	order              []string
	LastUserText       string
	ExecutedToolKeys   map[string]bool
	CompletedToolCalls []string
}

func grokExtractTextContent(msg map[string]any) string {
	if msg == nil {
		return ""
	}
	switch content := msg["content"].(type) {
	case string:
		return content
	case []any:
		var parts []string
		for _, p := range content {
			var text string
			if s, ok := p.(string); ok {
				text = s
			} else if pm := obj(p); pm != nil {
				text = jsString(pm["text"])
			}
			if text != "" {
				parts = append(parts, text)
			}
		}
		return strings.Join(parts, "\n")
	}
	return ""
}

func grokGetLastUserText(messages []any) string {
	for i := len(messages) - 1; i >= 0; i-- {
		msg := obj(messages[i])
		role := "user"
		if msg != nil {
			if r, ok := msg["role"].(string); ok && r != "" {
				role = r
			}
		}
		if role == "user" {
			return grokExtractTextContent(msg)
		}
	}
	return ""
}

var grokSpaceRe = regexp.MustCompile(`\s+`)
var grokQuotesRe = regexp.MustCompile("[\"'`]")

func grokNormalizeLike(v any) string {
	if s, ok := v.(string); ok {
		s = grokSpaceRe.ReplaceAllString(s, " ")
		s = grokQuotesRe.ReplaceAllString(s, "")
		return strings.ToLower(s)
	}
	return jsString(v)
}

func grokSemanticToolKey(name string, args map[string]any) string {
	keys := make([]string, 0, len(args))
	for k := range args {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+"="+grokNormalizeLike(args[k]))
	}
	return name + "(" + strings.Join(parts, ",") + ")"
}

func grokSummarizeCompletedToolCall(name string, args map[string]any) string {
	keys := make([]string, 0, len(args))
	for k := range args {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		s := jsString(args[k])
		if r := []rune(s); len(r) > 60 {
			s = string(r[:60])
		}
		parts = append(parts, s)
	}
	return name + "(" + strings.Join(parts, ", ") + ")"
}

func grokGetExecutedToolState(messages []any) (map[string]bool, []string) {
	keys := map[string]bool{}
	var summaries []string
	for _, x := range messages {
		msg := obj(x)
		if msg == nil {
			continue
		}
		if str(msg, "role") != "assistant" {
			continue
		}
		calls, ok := msg["tool_calls"].([]any)
		if !ok {
			continue
		}
		for _, c := range calls {
			cm := obj(c)
			if cm == nil {
				continue
			}
			fn := obj(cm["function"])
			if fn == nil {
				fn = map[string]any{}
			}
			args := map[string]any{}
			argStr := str(fn, "arguments")
			if argStr == "" {
				argStr = "{}"
			}
			var parsed map[string]any
			if json.Unmarshal([]byte(argStr), &parsed) == nil && parsed != nil {
				args = parsed
			}
			name := str(fn, "name")
			keys[grokSemanticToolKey(name, args)] = true
			toolName := name
			if toolName == "" {
				toolName = "tool"
			}
			summaries = append(summaries, grokSummarizeCompletedToolCall(toolName, args))
		}
	}
	return keys, summaries
}

var grokWantsURLRe = regexp.MustCompile(`https?://`)
var grokMetaRe = regexp.MustCompile(`\b(mcp|mcpproxy|upstream|registry|oauth|cache key|token usage|handoff|context management|memory|memories|lsp|language server|plan file|server management|tool discovery)\b`)
var grokContextRe = regexp.MustCompile(`\b(ctx_|memory|memories|conversation history|session notes|project memories|context\.db)\b`)
var grokExplicitTerminalNameRe = regexp.MustCompile(`\b(bash|shell|terminal|run_command|execute_command|exec|command)\b`)
var grokExplicitTerminalTextRe = regexp.MustCompile(`\b(?:run|execute).{0,24}\b(?:shell|bash|terminal|command)\b|\b(?:shell|bash|terminal)\b`)
var grokFileReadWordRe = regexp.MustCompile(`\b(read|file|filesystem|open)\b`)
var grokFileReadNotRe = regexp.MustCompile(`\b(write|edit|patch|delete|remove|grep|search|bash|shell|command)\b`)
var grokURLFetchNameRe = regexp.MustCompile(`\b(webfetch|web.fetch|fetch_url|url_fetch|read_url|browse_page|browsepage)\b`)
var grokURLFetchTextRe = regexp.MustCompile(`\b(?:fetch|browse|read).{0,32}\b(?:url|uri|web page|page content)\b|\b(?:url|uri|web page|page content).{0,32}\b(?:fetch|browse|read)\b`)
var grokWebSearchTextRe = regexp.MustCompile(`\b(web|internet|exa|browser|browse|serp)\b`)

func grokForcedToolChoiceName(toolChoice any) string {
	if m := obj(toolChoice); m != nil {
		if fn := obj(m["function"]); fn != nil {
			if name, ok := fn["name"].(string); ok {
				return name
			}
		}
	}
	return ""
}

func grokSchemaProps(parameters map[string]any) map[string]any {
	if parameters == nil {
		return map[string]any{}
	}
	if props := obj(parameters["properties"]); props != nil {
		return props
	}
	return map[string]any{}
}

func grokSchemaRequired(parameters map[string]any) []string {
	if parameters == nil {
		return nil
	}
	list, _ := parameters["required"].([]any)
	out := make([]string, 0, len(list))
	for _, x := range list {
		out = append(out, jsString(x))
	}
	return out
}

func grokFormatToolArgsSummary(parameters map[string]any) string {
	props := grokSchemaProps(parameters)
	required := grokSchemaRequired(parameters)
	propNames := make([]string, 0, len(props))
	for k := range props {
		propNames = append(propNames, k)
	}
	sort.Strings(propNames)
	var segments []string
	if len(propNames) > 0 {
		segments = append(segments, "args="+strings.Join(propNames, ","))
	}
	if len(required) > 0 {
		segments = append(segments, "required="+strings.Join(required, ","))
	}
	if len(segments) > 0 {
		return " (" + strings.Join(segments, "; ") + ")"
	}
	return ""
}

func grokToolText(tool *grokTool) string {
	return strings.ToLower(tool.Name + " " + tool.Description)
}

func grokHasAnyProperty(tool *grokTool, names ...string) bool {
	props := grokSchemaProps(tool.Parameters)
	lowerProps := map[string]bool{}
	for k := range props {
		lowerProps[strings.ToLower(k)] = true
	}
	for _, n := range names {
		if lowerProps[strings.ToLower(n)] {
			return true
		}
	}
	return false
}

func grokIsMetaTool(tool *grokTool) bool { return grokMetaRe.MatchString(grokToolText(tool)) }

func grokIsContextMemoryTool(tool *grokTool) bool { return grokContextRe.MatchString(grokToolText(tool)) }

func grokIsTerminalTool(tool *grokTool) bool {
	if grokIsMetaTool(tool) {
		return false
	}
	text := grokToolText(tool)
	name := strings.ToLower(tool.Name)
	explicitName := grokExplicitTerminalNameRe.MatchString(name)
	explicitText := grokExplicitTerminalTextRe.MatchString(text)
	return explicitName || (grokHasAnyProperty(tool, "command", "cmd", "shell") && explicitText)
}

func grokIsFileReadTool(tool *grokTool) bool {
	text := grokToolText(tool)
	return grokHasAnyProperty(tool, "filePath", "file_path", "path") &&
		grokFileReadWordRe.MatchString(text) && !grokFileReadNotRe.MatchString(text)
}

func grokIsURLFetchTool(tool *grokTool) bool {
	text := grokToolText(tool)
	name := strings.ToLower(tool.Name)
	explicitName := grokURLFetchNameRe.MatchString(name)
	explicitText := grokURLFetchTextRe.MatchString(text)
	return explicitName || (!grokIsMetaTool(tool) && grokHasAnyProperty(tool, "url", "uri") && explicitText)
}

func grokIsWebSearchTool(tool *grokTool) bool {
	text := grokToolText(tool)
	return grokHasAnyProperty(tool, "query", "search") && grokWebSearchTextRe.MatchString(text) &&
		!grokIsMetaTool(tool) && !grokIsContextMemoryTool(tool)
}

func grokBuildToolRegistry(body map[string]any) *grokToolRegistry {
	tools := arr(body["tools"])
	messages := arr(body["messages"])
	var toolChoice any = "auto"
	if v, ok := body["tool_choice"]; ok {
		if v != nil {
			toolChoice = v
		}
	}
	executedKeys, executedSummaries := grokGetExecutedToolState(messages)

	reg := &grokToolRegistry{
		ToolsByName:        map[string]*grokTool{},
		LastUserText:       grokGetLastUserText(messages),
		ExecutedToolKeys:   executedKeys,
		CompletedToolCalls: executedSummaries,
	}
	if s, ok := toolChoice.(string); ok && s == "none" {
		return reg
	}

	var functionTools []*grokTool
	for _, x := range tools {
		tm := obj(x)
		if tm == nil {
			continue
		}
		if str(tm, "type") != "function" {
			continue
		}
		fn := obj(tm["function"])
		if fn == nil {
			continue
		}
		name := ""
		if s, ok := fn["name"].(string); ok {
			name = strings.TrimSpace(s)
		}
		if name == "" {
			continue
		}
		t := &grokTool{Name: name}
		if d, ok := fn["description"].(string); ok {
			t.Description = d
		}
		if params := obj(fn["parameters"]); params != nil {
			t.Parameters = params
		} else {
			t.Parameters = map[string]any{"type": "object", "properties": map[string]any{}}
		}
		functionTools = append(functionTools, t)
	}
	visible := functionTools
	if forced := grokForcedToolChoiceName(toolChoice); forced != "" {
		visible = nil
		for _, t := range functionTools {
			if t.Name == forced {
				visible = append(visible, t)
			}
		}
	}
	reg.Enabled = len(visible) > 0
	for _, t := range visible {
		if _, exists := reg.ToolsByName[t.Name]; !exists {
			reg.order = append(reg.order, t.Name)
		}
		reg.ToolsByName[t.Name] = t
	}
	return reg
}

var grokGlobScoreRe = regexp.MustCompile(`\b(glob|grep|search files?|file search|content search)\b`)
var grokEditScoreRe = regexp.MustCompile(`\b(edit|write|patch|modify|apply)\b`)
var grokTaskScoreRe = regexp.MustCompile(`\b(task|agent|delegate|subagent)\b`)

func grokBaseToolOrderScore(tool *grokTool) int {
	if grokIsURLFetchTool(tool) {
		return 90
	}
	if grokIsWebSearchTool(tool) {
		return 85
	}
	if grokIsFileReadTool(tool) {
		return 75
	}
	if grokIsTerminalTool(tool) {
		return 70
	}
	if grokGlobScoreRe.MatchString(grokToolText(tool)) {
		return 60
	}
	if grokEditScoreRe.MatchString(grokToolText(tool)) {
		return 50
	}
	if grokTaskScoreRe.MatchString(grokToolText(tool)) {
		return 40
	}
	if grokIsContextMemoryTool(tool) {
		return 20
	}
	if grokIsMetaTool(tool) {
		return 10
	}
	return 30
}

func grokOrderedTools(reg *grokToolRegistry) []*grokTool {
	type scored struct {
		tool  *grokTool
		index int
		score int
	}
	items := make([]scored, 0, len(reg.order))
	for i, name := range reg.order {
		if t := reg.ToolsByName[name]; t != nil {
			items = append(items, scored{t, i, grokBaseToolOrderScore(t)})
		}
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].score != items[j].score {
			return items[i].score > items[j].score
		}
		return items[i].index < items[j].index
	})
	out := make([]*grokTool, len(items))
	for i, it := range items {
		out[i] = it.tool
	}
	return out
}

func grokJSONStringify(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return jsString(v)
	}
	return string(b)
}

func grokBuildClientToolManifest(reg *grokToolRegistry, toolChoice any) string {
	if !reg.Enabled {
		return ""
	}
	tc := "auto"
	if toolChoice != nil {
		tc = grokJSONStringify(toolChoice)
	} else {
		tc = `"auto"`
	}
	lines := []string{
		`CLIENT_TOOLS: use this caller-runtime tool list as the tool interface for this request. To call one, respond only with <tool_call>{"name":"exact_tool_name","arguments":{...}}</tool_call>. After tool results, answer normally.`,
		"tool_choice=" + tc,
	}
	if len(reg.CompletedToolCalls) > 0 {
		lines = append(lines, "completed_tool_calls:")
		for _, s := range reg.CompletedToolCalls {
			lines = append(lines, "- "+s)
		}
		lines = append(lines, "Do not repeat completed tool calls unless a different result is required; use their tool results to answer.")
	}
	lines = append(lines, "tools (priority order for this request):")
	for i, tool := range grokOrderedTools(reg) {
		line := strings.Join([]string{
			grokItoa(i+1) + ". name: " + tool.Name + grokFormatToolArgsSummary(tool.Parameters),
		}, "")
		if tool.Description != "" {
			line += "\n   description: " + tool.Description
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}

func grokItoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}

func grokRoleOf(msg map[string]any) string {
	if msg != nil {
		if r, ok := msg["role"].(string); ok {
			return r
		}
	}
	return "user"
}

func grokBuildMessage(messages []any, reg *grokToolRegistry, toolChoice any) string {
	manifest := grokBuildClientToolManifest(reg, toolChoice)
	lastUserSourceIdx := -1
	for i := len(messages) - 1; i >= 0; i-- {
		msg := obj(messages[i])
		role := "user"
		if msg != nil {
			if r, ok := msg["role"].(string); ok && r != "" {
				role = r
			}
		}
		if role == "user" {
			lastUserSourceIdx = i
			break
		}
	}
	type extracted struct {
		role string
		text string
	}
	var ex []extracted
	for i, x := range messages {
		msg := obj(x)
		role := "user"
		if msg != nil {
			if r, ok := msg["role"].(string); ok && r != "" {
				role = r
			}
		}
		if role == "developer" {
			role = "system"
		}
		content := grokExtractTextContent(msg)
		if role == "tool" {
			if i < lastUserSourceIdx {
				continue
			}
			toolName := "unknown_tool"
			if msg != nil {
				if n, ok := msg["name"].(string); ok {
					toolName = n
				}
			}
			callID := "unknown_call"
			if msg != nil {
				if s := jsString(msg["tool_call_id"]); s != "" {
					callID = s
				}
			}
			content = "CLIENT TOOL RESULT from caller runtime for " + toolName + " (" + callID + "). Use this result to answer; do not call the same tool again:\n" + content
		} else if role == "assistant" && msg != nil {
			if tc, ok := msg["tool_calls"].([]any); ok {
				if i < lastUserSourceIdx {
					continue
				}
				type callRef struct {
					ID       any `json:"id"`
					Function any `json:"function"`
				}
				refs := make([]callRef, 0, len(tc))
				for _, c := range tc {
					cm := obj(c)
					if cm == nil {
						refs = append(refs, callRef{})
						continue
					}
					refs = append(refs, callRef{ID: cm["id"], Function: cm["function"]})
				}
				line := "Previous assistant tool calls: " + grokJSONStringify(refs)
				if content != "" {
					content = content + "\n" + line
				} else {
					content = line
				}
			}
		}
		if strings.TrimSpace(content) == "" {
			continue
		}
		ex = append(ex, extracted{role: role, text: content})
	}
	lastUserIdx := -1
	for i := len(ex) - 1; i >= 0; i-- {
		if ex[i].role == "user" {
			lastUserIdx = i
			break
		}
	}
	parts := make([]string, 0, len(ex)+1)
	for i, e := range ex {
		if i == lastUserIdx {
			parts = append(parts, e.text)
		} else {
			parts = append(parts, e.role+": "+e.text)
		}
	}
	if strings.TrimSpace(manifest) != "" {
		parts = append(parts, strings.TrimSpace(manifest))
	}
	return strings.Join(parts, "\n\n")
}

func grokFirstString(values ...any) string {
	for _, v := range values {
		if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
			return s
		}
	}
	return ""
}

func grokHasValue(v any) bool {
	if v == nil {
		return false
	}
	if s, ok := v.(string); ok {
		return s != ""
	}
	return true
}

func grokDefaultRequiredValue(key string, args map[string]any, intent string) (string, bool) {
	lower := strings.ToLower(key)
	command := grokFirstString(args["command"], args["cmd"], args["shell"], args["input"])
	path := grokFirstString(args["filePath"], args["file_path"], args["path"], args["filename"])
	query := grokFirstString(args["query"], args["search"], args["input"])
	url := grokFirstString(args["url"], args["uri"])
	switch lower {
	case "command", "cmd":
		return command, command != ""
	case "filepath", "file_path", "path":
		return path, path != ""
	case "query", "search":
		return query, query != ""
	case "url", "uri":
		return url, url != ""
	case "input":
		for _, v := range []string{query, url, command, path} {
			if v != "" {
				return v, true
			}
		}
		return "", false
	case "description", "reason":
		if command != "" {
			return "Execute shell command: " + command, true
		}
		if path != "" {
			return "Read file: " + path, true
		}
		if url != "" {
			return "Fetch URL: " + url, true
		}
		if query != "" {
			return "Search: " + query, true
		}
		return "Grok Web " + intent + " tool call", true
	}
	return "", false
}

func grokAdaptArguments(toolName string, args map[string]any, reg *grokToolRegistry, intent string) map[string]any {
	tool := reg.ToolsByName[toolName]
	if tool == nil {
		return args
	}
	properties := grokSchemaProps(tool.Parameters)
	required := grokSchemaRequired(tool.Parameters)
	out := make(map[string]any, len(args))
	for k, v := range args {
		out[k] = v
	}
	setIf := func(prop string, val string, found bool, src ...any) {
		if _, present := properties[prop]; present && !grokHasValue(out[prop]) && val != "" {
			out[prop] = val
		}
	}
	_ = setIf
	if _, ok := properties["filePath"]; ok && !grokHasValue(out["filePath"]) {
		if v := grokFirstString(args["filePath"], args["file_path"], args["path"]); v != "" {
			out["filePath"] = v
		}
	}
	if _, ok := properties["file_path"]; ok && !grokHasValue(out["file_path"]) {
		if v := grokFirstString(args["file_path"], args["filePath"], args["path"]); v != "" {
			out["file_path"] = v
		}
	}
	if _, ok := properties["path"]; ok && !grokHasValue(out["path"]) {
		if v := grokFirstString(args["path"], args["filePath"], args["file_path"]); v != "" {
			out["path"] = v
		}
	}
	if _, ok := properties["query"]; ok && !grokHasValue(out["query"]) {
		if v := grokFirstString(args["query"], args["search"], args["input"]); v != "" {
			out["query"] = v
		}
	}
	if _, ok := properties["url"]; ok && !grokHasValue(out["url"]) {
		if v := grokFirstString(args["url"], args["uri"]); v != "" {
			out["url"] = v
		}
	}
	if _, ok := properties["uri"]; ok && !grokHasValue(out["uri"]) {
		if v := grokFirstString(args["uri"], args["url"]); v != "" {
			out["uri"] = v
		}
	}
	if _, ok := properties["input"]; ok && !grokHasValue(out["input"]) {
		if v := grokFirstString(args["input"], args["query"], args["command"]); v != "" {
			out["input"] = v
		}
	}
	for _, key := range required {
		if grokHasValue(out[key]) {
			continue
		}
		if value, ok := grokDefaultRequiredValue(key, out, intent); ok {
			out[key] = value
		}
	}
	filtered := map[string]any{}
	known := map[string]bool{}
	for k := range properties {
		known[k] = true
	}
	for _, k := range required {
		known[k] = true
	}
	for k, v := range out {
		if len(known) == 0 || known[k] {
			filtered[k] = v
		}
	}
	return filtered
}

var grokTerminalNames = map[string]bool{"bash": true, "shell": true, "terminal": true, "run_command": true, "execute_command": true, "exec": true, "command": true}
var grokReadFileNames = map[string]bool{"read": true, "read_file": true, "readfile": true, "file_read": true}
var grokWebSearchNames = map[string]bool{"web_search": true, "websearch": true, "search": true}

var grokNameBashRe = regexp.MustCompile(`bash|shell|terminal|command|execute|run`)
var grokNameReadBadRe = regexp.MustCompile(`read|search|grep|web|http|browser|context|note|memory`)
var grokReadFileTextRe = regexp.MustCompile(`read.*file|file.*read|filesystem`)
var grokReadFileBadRe = regexp.MustCompile(`write|edit|delete|remove|bash|shell|command`)
var grokURLFetchNameScoreRe = regexp.MustCompile(`webfetch|web_fetch|fetch|browse|browse_page|read_url|url_fetch|page`)
var grokURLFetchTextScoreRe = regexp.MustCompile(`fetch|browse|url|web page|page content|extract.*url|read.*url`)
var grokWebSearchNameScoreRe = regexp.MustCompile(`websearch|web_search|search`)
var grokWebSearchTextScoreRe = regexp.MustCompile(`web.*search|search.*web|internet|browse`)
var grokBadToolTextRe = regexp.MustCompile(`file|bash|shell|command|write|edit`)

func grokToolScore(tool *grokTool, intent, lastUserText string) int {
	name := strings.ToLower(tool.Name)
	description := strings.ToLower(tool.Description)
	propNames := map[string]bool{}
	for k := range grokSchemaProps(tool.Parameters) {
		propNames[strings.ToLower(k)] = true
	}
	text := name + " " + description
	userText := strings.ToLower(lastUserText)
	score := 0
	hasProp := func(names ...string) bool {
		for _, n := range names {
			if propNames[strings.ToLower(n)] {
				return true
			}
		}
		return false
	}
	switch intent {
	case "bash":
		if !grokIsTerminalTool(tool) {
			score -= 80
		}
		if name == "bash" {
			score += 100
		}
		if grokTerminalNames[name] {
			score += 80
		}
		if hasProp("command", "cmd") {
			score += 60
		}
		if grokNameBashRe.MatchString(text) {
			score += 25
		}
		if grokNameReadBadRe.MatchString(name) {
			score -= 50
		}
	case "readFile":
		if !grokIsFileReadTool(tool) {
			score -= 60
		}
		if grokReadFileNames[name] {
			score += 100
		}
		if hasProp("filepath", "file_path", "path") {
			score += 50
		}
		if grokReadFileTextRe.MatchString(text) {
			score += 25
		}
		if grokReadFileBadRe.MatchString(text) {
			score -= 50
		}
	case "webSearch", "browsePage":
		if grokIsContextMemoryTool(tool) || grokIsMetaTool(tool) {
			score -= 180
		}
		if intent == "browsePage" || grokWantsURLRe.MatchString(userText) {
			if !grokIsURLFetchTool(tool) {
				score -= 60
			}
			if grokURLFetchNameScoreRe.MatchString(name) {
				score += 140
			}
			if hasProp("url", "uri") {
				score += 90
			}
			if grokURLFetchTextScoreRe.MatchString(text) {
				score += 55
			}
			if grokWebSearchNameScoreRe.MatchString(name) && !hasProp("url", "uri") {
				score -= 80
			}
		}
		if intent == "webSearch" && !grokIsWebSearchTool(tool) {
			score -= 60
		}
		if grokWebSearchNames[name] {
			score += 100
		}
		if hasProp("query", "search") {
			score += 50
		}
		if grokWebSearchTextScoreRe.MatchString(text) {
			score += 25
		}
		if grokBadToolTextRe.MatchString(text) {
			score -= 50
		}
	}
	return score
}

func grokPickDeclaredTool(intent string, reg *grokToolRegistry) string {
	bestName := ""
	bestScore := 0
	for _, name := range reg.order {
		tool := reg.ToolsByName[name]
		if tool == nil {
			continue
		}
		score := grokToolScore(tool, intent, reg.LastUserText)
		if score <= 0 {
			continue
		}
		if bestName == "" || score > bestScore {
			bestName = name
			bestScore = score
		}
	}
	return bestName
}

func grokMapNativeToolCard(card any, cardID any, reg *grokToolRegistry) map[string]any {
	if !reg.Enabled {
		return nil
	}
	cardObj := obj(card)
	if cardObj == nil {
		return nil
	}
	id := ""
	if s, ok := cardID.(string); ok && s != "" {
		id = s
	}
	if id == "" {
		id = "call_" + randomUUID()
	}
	tryIntent := func(intent string, rawArgs any) map[string]any {
		argsObj := obj(rawArgs)
		if argsObj == nil {
			return nil
		}
		name := grokPickDeclaredTool(intent, reg)
		if name == "" {
			return nil
		}
		args := grokAdaptArguments(name, argsObj, reg, intent)
		if reg.ExecutedToolKeys[grokSemanticToolKey(name, args)] {
			return nil
		}
		return map[string]any{
			"id": id, "type": "function",
			"function": map[string]any{"name": name, "arguments": grokJSONStringify(args)},
		}
	}
	if b := obj(cardObj["bash"]); b != nil && jsTruthyVal(b["args"]) {
		if call := tryIntent("bash", b["args"]); call != nil {
			return call
		}
	}
	rf := obj(cardObj["readFile"])
	if rf == nil {
		rf = obj(cardObj["read_file"])
	}
	if rf != nil && jsTruthyVal(rf["args"]) {
		if call := tryIntent("readFile", rf["args"]); call != nil {
			return call
		}
	}
	if ws := obj(cardObj["webSearch"]); ws != nil && jsTruthyVal(ws["args"]) {
		if call := tryIntent("webSearch", ws["args"]); call != nil {
			return call
		}
	}
	bp := obj(cardObj["browsePage"])
	if bp == nil {
		bp = obj(cardObj["browse_page"])
	}
	if bp != nil && jsTruthyVal(bp["args"]) {
		if call := tryIntent("browsePage", bp["args"]); call != nil {
			return call
		}
	}
	return nil
}

func jsTruthyVal(v any) bool {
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

func grokNormalizeArbitraryArgs(value any) map[string]any {
	if value == nil {
		return map[string]any{}
	}
	if m, ok := value.(map[string]any); ok {
		return m
	}
	if s, ok := value.(string); ok {
		var parsed any
		if json.Unmarshal([]byte(s), &parsed) == nil {
			if m, ok := parsed.(map[string]any); ok {
				return m
			}
		}
		return map[string]any{"input": s}
	}
	return map[string]any{}
}

func grokParseClientToolCallMarkup(text string, reg *grokToolRegistry) []any {
	if !reg.Enabled || !strings.Contains(text, "<tool_call>") {
		return nil
	}
	var calls []any
	rest := text
	for {
		start := strings.Index(rest, "<tool_call>")
		if start < 0 {
			break
		}
		innerStart := start + len("<tool_call>")
		end := strings.Index(rest[innerStart:], "</tool_call>")
		if end < 0 {
			break
		}
		inner := strings.TrimSpace(rest[innerStart : innerStart+end])
		rest = rest[innerStart+end+len("</tool_call>"):]
		var parsed map[string]any
		if json.Unmarshal([]byte(inner), &parsed) != nil || parsed == nil {
			continue
		}
		name := ""
		if s, ok := parsed["name"].(string); ok {
			name = strings.TrimSpace(s)
		}
		if name == "" || reg.ToolsByName[name] == nil {
			continue
		}
		args := grokAdaptArguments(name, grokNormalizeArbitraryArgs(parsed["arguments"]), reg, "clientTool")
		if reg.ExecutedToolKeys[grokSemanticToolKey(name, args)] {
			continue
		}
		id := ""
		if s, ok := parsed["id"].(string); ok && strings.TrimSpace(s) != "" {
			id = strings.TrimSpace(s)
		}
		if id == "" {
			id = "call_" + randomUUID()
		}
		calls = append(calls, map[string]any{
			"id": id, "type": "function",
			"function": map[string]any{"name": name, "arguments": grokJSONStringify(args)},
		})
	}
	return calls
}

var grokOpenToolCallRe = regexp.MustCompile(`<tool(?:_call)?$|<tool_call[^>]*$`)

func grokHasOpenToolCallMarkup(text string) bool {
	return grokOpenToolCallRe.MatchString(text) ||
		(strings.Contains(text, "<tool_call>") && !strings.Contains(text, "</tool_call>"))
}

func grokStripClientToolManifest(text string) string {
	idx := strings.Index(text, "CLIENT_TOOLS: ")
	if idx < 0 {
		return strings.TrimSpace(text)
	}
	rest := text[idx:]
	end := strings.Index(rest, "\n\n")
	if end < 0 {
		rest = ""
	} else {
		rest = rest[end:]
	}
	return strings.TrimSpace(text[:idx] + rest)
}
