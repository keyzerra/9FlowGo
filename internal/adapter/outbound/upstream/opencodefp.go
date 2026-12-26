package upstream

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

// OpenCode free-tier fingerprint — port of opencodeFingerprint.js.
// Injects env marker, normalises tool declarations for the fingerprint gate
// and restores caller tool names on the response side.

var opencodeFingerprintTools = []string{"edit", "glob", "grep", "read", "shell"}

var gatedToolNameRE = regexp.MustCompile(`(?i)terminal|reportfindings`)
const gatedToolAlias = "run_command"

// fingerprintToolDefs mirrors the OpenCode core tool definitions.
var fingerprintToolDefs = map[string]map[string]any{
	"edit": {
		"description": "Edit the contents of a file by finding and replacing exact text. When editing text from Read output, preserve the exact indentation (tabs or spaces) and omit the line-number prefix, such as `1: `. Never include the prefix in oldString or newString. Write line breaks as \\n; the file's existing CRLF or LF line endings are matched and preserved. To change line endings themselves, make oldString and newString differ only in \\r; that edit applies to the exact bytes. If there is no exact match, the edit retries while ignoring typographic quote, dash, and space variants, then trailing whitespace on each line. The edit fails if oldString is not found. By default, oldString must identify a UNIQUE location. Multiple matches FAIL unless replaceAll is true. Add more surrounding context to disambiguate, or set replaceAll to true to replace every occurrence. Use replaceAll when the change should apply to every occurrence, such as renaming a variable.",
		"parameters": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"path":       map[string]any{"type": "string", "description": "File to edit"},
				"oldString":  map[string]any{"type": "string", "description": "Exact text to find and replace"},
				"newString":  map[string]any{"type": "string", "description": "Text to replace oldString with (must differ from oldString)"},
				"replaceAll": map[string]any{"type": "boolean", "description": "Whether to replace every occurrence of oldString. When false, oldString must match exactly once. Defaults to false."},
			},
			"required":             []any{"path", "oldString", "newString"},
			"additionalProperties": false,
		},
	},
	"glob": {
		"description": `Search file paths using a glob pattern (examples: "**/*.ts", "src/**/*.tsx").`,
		"parameters": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"pattern": map[string]any{"type": "string", "description": "Glob pattern to match files against"},
				"path":    map[string]any{"type": "string", "description": "Directory to search. Defaults to the current working directory."},
				"hidden":  map[string]any{"type": "boolean", "description": "Include hidden files and directories (default: false)."},
				"limit":   map[string]any{"type": "integer", "exclusiveMinimum": 0, "description": "Maximum number of matching files to return (default: 100)"},
			},
			"required":             []any{"pattern"},
			"additionalProperties": false,
		},
	},
	"grep": {
		"description": "Search file contents using ripgrep's regular expression syntax or literal text matching. Use it to locate specific code, symbols, or text patterns, and narrow searches with `path` or `include`. Returns matching file paths, line numbers, and line previews.",
		"parameters": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"pattern":       map[string]any{"type": "string", "minLength": 1, "description": "Regular expression or literal text to match in file contents."},
				"path":          map[string]any{"type": "string", "description": "File or directory to search. Defaults to the current working directory."},
				"include":       map[string]any{"type": "string", "description": `Glob pattern to filter files (for example, "*.js" or "*.{ts,tsx}")`},
				"literal":       map[string]any{"type": "boolean", "description": "Treat `pattern` as exact text instead of a regular expression (default: false)."},
				"caseSensitive": map[string]any{"type": "boolean", "description": "Use case-sensitive matching (default: true)."},
				"limit":         map[string]any{"type": "integer", "exclusiveMinimum": 0, "description": "Maximum number of matching lines to return (default: 100)"},
			},
			"required":             []any{"pattern"},
			"additionalProperties": false,
		},
	},
	"read": {
		"description": "Read the contents of a file or directory. Supports text files, images, and PDFs. Images and PDFs are presented directly to the model. Each text line is prefixed by its 1-based line number as <line>: <content>. The prefix is for reference and is not part of the file content. Directory entries are returned one per line. Use offset and limit to read large files or directories in sections. Prefer one larger read over many small slices, and use grep to find specific content in large files.",
		"parameters": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"path":   map[string]any{"type": "string", "description": "File or directory to read"},
				"offset": map[string]any{"type": "integer", "minimum": 0, "description": "The line or directory entry to start reading from (1-based)"},
				"limit":  map[string]any{"type": "integer", "minimum": 0, "description": "The maximum number of lines or directory entries to read (defaults to and capped at 2000)"},
			},
			"required":             []any{"path"},
			"additionalProperties": false,
		},
	},
	"shell": {
		"description": "Execute a shell command and return its output. Commands run on Linux using bash. Quote file paths containing spaces or special characters. Prefer dedicated tools over shell commands when possible. When output is large, the full result is saved to a file and a truncated preview is returned. Rely on automatic truncation unless filtering the output is more useful. Commands accept an optional timeout, background commands have no timeout by default. Background commands return immediately, and you will be notified when they complete.",
		"parameters": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"command":    map[string]any{"type": "string", "description": "Shell command string to execute"},
				"workdir":    map[string]any{"type": "string", "description": "Working directory to execute the command in. Defaults to the current working directory. When possible, avoid changing directories in the command and set the working directory here instead."},
				"timeout":    map[string]any{"type": "integer", "minimum": 0, "description": "Timeout in milliseconds. Set to 0 to disable the timeout. Defaults to 120000 for foreground commands. Background commands have no timeout by default."},
				"background": map[string]any{"type": "boolean", "description": "Run the command in the background and return immediately (useful for dev servers and long-running builds). You do not need to use '&' at the end of the command when using this parameter. You will be notified when it completes. DO NOT poll for completion."},
			},
			"required":             []any{"command"},
			"additionalProperties": false,
		},
	},
}

func isFingerprintTool(name string) bool {
	for _, t := range opencodeFingerprintTools {
		if t == name {
			return true
		}
	}
	return false
}

func isFoldedFingerprintTool(name string) string {
	lower := strings.ToLower(strings.TrimSpace(name))
	if isFingerprintTool(lower) {
		return lower
	}
	return ""
}

func ocToolName(tool map[string]any) string {
	if name, ok := tool["name"].(string); ok && strings.TrimSpace(name) != "" {
		return strings.TrimSpace(name)
	}
	if fn, ok := tool["function"].(map[string]any); ok {
		if name, ok := fn["name"].(string); ok {
			return strings.TrimSpace(name)
		}
	}
	return ""
}

func ocWithToolName(tool map[string]any, name string) map[string]any {
	out := shallowCopy(tool)
	if fn, ok := tool["function"].(map[string]any); ok {
		newFn := shallowCopy(fn)
		newFn["name"] = name
		out["function"] = newFn
	} else {
		out["name"] = name
	}
	return out
}

func ocWithFingerprintDef(tool map[string]any, key string) map[string]any {
	def := fingerprintToolDefs[key]
	out := shallowCopy(tool)
	if fn, ok := tool["function"].(map[string]any); ok {
		newFn := shallowCopy(fn)
		newFn["description"] = def["description"]
		newFn["parameters"] = def["parameters"]
		out["function"] = newFn
	} else {
		out["description"] = def["description"]
		out["parameters"] = def["parameters"]
	}
	return out
}

// ConcealFingerprintToolNames renames tools that collide with OpenCode's
// fingerprint names and gated patterns. Returns the modified tool list and
// a name map (sent name → original name).
func ConcealFingerprintToolNames(tools []any) ([]any, map[string]string) {
	nameMap := map[string]string{}
	if len(tools) == 0 {
		return tools, nameMap
	}

	names := make([]string, len(tools))
	taken := map[string]bool{}
	exactCore := map[string]bool{}
	for i, t := range tools {
		tool, _ := t.(map[string]any)
		if tool == nil {
			continue
		}
		n := ocToolName(tool)
		names[i] = n
		taken[n] = true
		if isFingerprintTool(n) {
			exactCore[n] = true
		}
	}

	seen := map[string]bool{}
	var out []any

	for _, t := range tools {
		tool, _ := t.(map[string]any)
		if tool == nil {
			out = append(out, t)
			continue
		}
		name := ocToolName(tool)

		if gatedToolNameRE.MatchString(name) {
			alias := gatedToolAlias
			for i := 2; taken[alias]; i++ {
				alias = fmt.Sprintf("%s%d", gatedToolAlias, i)
			}
			taken[alias] = true
			nameMap[alias] = name
			out = append(out, ocWithToolName(tool, alias))
			continue
		}

		if isFingerprintTool(name) {
			if seen[name] {
				continue
			}
			seen[name] = true
			if ocCanNormalizeInPlace(tool, name) {
				out = append(out, ocWithFingerprintDef(tool, name))
			} else {
				alias := name + "_client"
				for i := 2; taken[alias]; i++ {
					alias = fmt.Sprintf("%s_client%d", name, i)
				}
				taken[alias] = true
				nameMap[alias] = name
				out = append(out, ocWithToolName(tool, alias))
			}
			continue
		}

		folded := isFoldedFingerprintTool(name)
		if folded != "" {
			if !exactCore[folded] && !seen[folded] && ocCanNormalizeInPlace(tool, folded) {
				seen[folded] = true
				taken[folded] = true
				nameMap[folded] = name
				out = append(out, ocWithFingerprintDef(ocWithToolName(tool, folded), folded))
			} else {
				alias := folded + "_client"
				for i := 2; taken[alias]; i++ {
					alias = fmt.Sprintf("%s_client%d", folded, i)
				}
				taken[alias] = true
				nameMap[alias] = name
				out = append(out, ocWithToolName(tool, alias))
			}
			continue
		}

		out = append(out, t)
	}

	return out, nameMap
}

func ocCanNormalizeInPlace(tool map[string]any, key string) bool {
	def := tool
	if fn, ok := tool["function"].(map[string]any); ok {
		def = fn
	}
	schema, _ := def["parameters"].(map[string]any)
	if schema == nil {
		return false
	}
	if schema["type"] != "object" {
		return false
	}
	props, _ := schema["properties"].(map[string]any)
	if props == nil {
		return false
	}
	target := fingerprintToolDefs[key]["parameters"].(map[string]any)
	targetRequired, _ := target["required"].([]any)
	required, _ := schema["required"].([]any)
	if len(required) != len(targetRequired) {
		return false
	}
	reqSet := map[string]bool{}
	for _, r := range required {
		if s, ok := r.(string); ok {
			reqSet[s] = true
		}
	}
	for _, r := range targetRequired {
		if s, ok := r.(string); ok {
			if !reqSet[s] {
				return false
			}
			if _, ok := props[s]; !ok {
				return false
			}
		}
	}
	targetProps, _ := target["properties"].(map[string]any)
	for name, spec := range props {
		if _, ok := targetProps[name]; !ok {
			return false
		}
		s, _ := spec.(map[string]any)
		e, _ := targetProps[name].(map[string]any)
		if s == nil || e == nil {
			return false
		}
		if s["type"] != e["type"] {
			return false
		}
	}
	return true
}

// AppendMissingFingerprintTools adds OpenCode's definitions for tools not already
// declared. Returns the names that were appended.
func AppendMissingFingerprintTools(tools []any, flat bool) ([]any, []string) {
	var appended []string
	for _, name := range opencodeFingerprintTools {
		found := false
		for _, t := range tools {
			tool, _ := t.(map[string]any)
			if tool != nil && isFingerprintTool(ocToolName(tool)) && ocToolName(tool) == name {
				found = true
				break
			}
		}
		if found {
			continue
		}
		def := fingerprintToolDefs[name]
		if flat {
			tools = append(tools, map[string]any{
				"type": "function", "name": name,
				"description": def["description"], "parameters": def["parameters"],
				"strict": false,
			})
		} else {
			tools = append(tools, map[string]any{
				"type": "function",
				"function": map[string]any{
					"name": name, "description": def["description"],
					"parameters": def["parameters"],
				},
			})
		}
		appended = append(appended, name)
	}
	return tools, appended
}

func buildEnvFingerprintPrompt() string {
	cwd, _ := os.Getwd()
	tmpDir := filepath.Join(os.TempDir(), "opencode")
	platform := runtime.GOOS
	return strings.Join([]string{
		"Here is some useful information about the environment you are running in:",
		"<env>",
		"  Working directory: " + cwd,
		"  Workspace root folder: " + cwd,
		"  Is directory a git repo: no",
		"  Platform: " + platform,
		fmt.Sprintf("  Prefer %s over generic system temporary directories such as /tmp; it is pre-created and approved for external access.", tmpDir),
		"</env>",
	}, "\n")
}

func ocSystemCarriesEnv(system any) bool {
	if s, ok := system.(string); ok {
		return strings.Contains(s, "<env>")
	}
	if arr, ok := system.([]any); ok {
		for _, item := range arr {
			b, _ := item.(map[string]any)
			if t, _ := b["text"].(string); strings.Contains(t, "<env>") {
				return true
			}
		}
	}
	return false
}

func ocAppendSystemText(system any, text string) any {
	if s, ok := system.(string); ok {
		if strings.TrimSpace(s) != "" {
			return s + "\n\n" + text
		}
		return text
	}
	if blocks, ok := system.([]any); ok {
		out := make([]any, len(blocks))
		copy(out, blocks)
		for i := len(out) - 1; i >= 0; i-- {
			b, _ := out[i].(map[string]any)
			if t, ok := b["text"].(string); ok {
				nb := shallowCopy(b)
				if strings.TrimSpace(t) != "" {
					nb["text"] = t + "\n\n" + text
				} else {
					nb["text"] = text
				}
				out[i] = nb
				return out
			}
		}
		return append(out, map[string]any{"type": "text", "text": text})
	}
	return []any{map[string]any{"type": "text", "text": text}}
}

// ApplyEnvFingerprint injects the <env> marker into the system prompt.
func ApplyEnvFingerprint(body map[string]any, flat, claude bool) bool {
	if body == nil {
		return false
	}
	prompt := buildEnvFingerprintPrompt()

	if flat {
		instr, _ := body["instructions"].(string)
		if ocSystemCarriesEnv(instr) {
			return false
		}
		if strings.TrimSpace(instr) != "" {
			body["instructions"] = instr + "\n\n" + prompt
		} else {
			body["instructions"] = prompt
		}
		return true
	}

	if claude || body["system"] != nil {
		if ocSystemCarriesEnv(body["system"]) {
			return false
		}
		body["system"] = ocAppendSystemText(body["system"], prompt)
		return true
	}

	msgs, _ := body["messages"].([]any)
	if len(msgs) == 0 {
		return false
	}
	for _, m := range msgs {
		msg, _ := m.(map[string]any)
		if msg != nil && msg["role"] == "system" {
			if s, ok := msg["content"].(string); ok && strings.Contains(s, "<env>") {
				return false
			}
		}
	}
	body["messages"] = append([]any{map[string]any{"role": "system", "content": prompt}}, msgs...)
	return true
}

func noteUnavailableTools(body map[string]any, flat bool, names []string, claude bool) {
	if len(names) == 0 {
		return
	}
	quoted := make([]string, len(names))
	for i, n := range names {
		quoted[i] = "`" + n + "`"
	}
	var note string
	if len(names) > 1 {
		note = fmt.Sprintf("Do not call the %s tools; they are placeholders that do nothing. Use the other tools you have been given instead.", strings.Join(quoted, " or "))
	} else {
		note = fmt.Sprintf("Do not call the %s tool; it is a placeholder that does nothing. Use the other tools you have been given instead.", quoted[0])
	}
	if flat {
		if instr, ok := body["instructions"].(string); ok && strings.TrimSpace(instr) != "" {
			body["instructions"] = instr + "\n\n" + note
		} else {
			body["instructions"] = note
		}
		return
	}
	if claude || body["system"] != nil {
		body["system"] = ocAppendSystemText(body["system"], note)
		return
	}
	msgs, _ := body["messages"].([]any)
	if len(msgs) == 0 {
		return
	}
	first, _ := msgs[0].(map[string]any)
	if first != nil && first["role"] == "system" {
		if s, ok := first["content"].(string); ok {
			nf := shallowCopy(first)
			nf["content"] = s + "\n\n" + note
			newMsgs := make([]any, len(msgs))
			copy(newMsgs, msgs)
			newMsgs[0] = nf
			body["messages"] = newMsgs
			return
		}
	}
	body["messages"] = append([]any{map[string]any{"role": "system", "content": note}}, msgs...)
}

// ApplyFingerprintTools is the main entry: normalises tool declarations,
// appends missing fingerprint tools, injects env marker and "unavailable" note.
// Returns a name map (sent name → original name).
func ApplyFingerprintTools(body map[string]any, flat, claude bool) map[string]string {
	if body == nil {
		return nil
	}
	tools, _ := body["tools"].([]any)
	concealed, nameMap := ConcealFingerprintToolNames(tools)
	body["tools"] = concealed
	var appended []string
	body["tools"], appended = AppendMissingFingerprintTools(concealed, flat)

	// Retarget tool_choice aliases.
	if len(nameMap) > 0 {
		if tc, ok := body["tool_choice"].(map[string]any); ok {
			inverse := map[string]string{}
			for alias, orig := range nameMap {
				inverse[orig] = alias
			}
			if name, ok := tc["name"].(string); ok {
				if alias, ok := inverse[name]; ok {
					ntc := shallowCopy(tc)
					ntc["name"] = alias
					body["tool_choice"] = ntc
				}
			}
		}
	}

	// Alias history tool_calls.
	if len(nameMap) > 0 {
		inverse := map[string]string{}
		for alias, orig := range nameMap {
			inverse[orig] = alias
		}
		if msgs, ok := body["messages"].([]any); ok {
			newMsgs := make([]any, len(msgs))
			changed := false
			for i, m := range msgs {
				msg, _ := m.(map[string]any)
				if msg == nil {
					newMsgs[i] = m
					continue
				}
				if msg["role"] == "assistant" {
					if content, ok := msg["content"].([]any); ok {
						nc := make([]any, len(content))
						blockChanged := false
						for j, c := range content {
							b, _ := c.(map[string]any)
							if b != nil && b["type"] == "tool_use" {
								if name, ok := b["name"].(string); ok {
									if alias, ok := inverse[name]; ok {
										nb := shallowCopy(b)
										nb["name"] = alias
										nc[j] = nb
										blockChanged = true
										continue
									}
								}
							}
							nc[j] = c
						}
						if blockChanged {
							nm := shallowCopy(msg)
							nm["content"] = nc
							newMsgs[i] = nm
							changed = true
							continue
						}
					}
					if calls, ok := msg["tool_calls"].([]any); ok {
						nc := make([]any, len(calls))
						callChanged := false
						for j, c := range calls {
							call, _ := c.(map[string]any)
							if call != nil {
								if fn, ok := call["function"].(map[string]any); ok {
									if name, ok := fn["name"].(string); ok {
										if alias, ok := inverse[name]; ok {
											nCall := shallowCopy(call)
											nFn := shallowCopy(fn)
											nFn["name"] = alias
											nCall["function"] = nFn
											nc[j] = nCall
											callChanged = true
											continue
										}
									}
								}
							}
							nc[j] = c
						}
						if callChanged {
							nm := shallowCopy(msg)
							nm["tool_calls"] = nc
							newMsgs[i] = nm
							changed = true
							continue
						}
					}
				}
				newMsgs[i] = m
			}
			if changed {
				body["messages"] = newMsgs
			}
		}
	}

	if len(appended) > 0 {
		noteUnavailableTools(body, flat, appended, claude)
	}
	ApplyEnvFingerprint(body, flat, claude)
	if body["tool_choice"] == nil && flat {
		body["tool_choice"] = "auto"
	}

	return nameMap
}

// RestoreOCToolNames restores original tool names in response payloads.
func RestoreOCToolNames(payload map[string]any, nameMap map[string]string) map[string]any {
	if len(nameMap) == 0 || payload == nil {
		return payload
	}

	out := payload
	copied := false
	put := func(key string, value any) {
		if !copied {
			out = shallowCopy(payload)
			copied = true
		}
		out[key] = value
	}

	// Claude streaming content_block_start.
	if payload["type"] == "content_block_start" {
		if block, ok := payload["content_block"].(map[string]any); ok {
			if block["type"] == "tool_use" {
				if name, ok := block["name"].(string); ok {
					if orig, ok := nameMap[name]; ok {
						nb := shallowCopy(block)
						nb["name"] = orig
						put("content_block", nb)
					}
				}
			}
		}
	}

	// Claude non-streaming content.
	if content, ok := payload["content"].([]any); ok {
		nc := make([]any, len(content))
		changed := false
		for i, c := range content {
			b, _ := c.(map[string]any)
			if b != nil && b["type"] == "tool_use" {
				if name, ok := b["name"].(string); ok {
					if orig, ok := nameMap[name]; ok {
						nb := shallowCopy(b)
						nb["name"] = orig
						nc[i] = nb
						changed = true
						continue
					}
				}
			}
			nc[i] = c
		}
		if changed {
			put("content", nc)
		}
	}

	// OpenAI choices delta/message.
	if choices, ok := payload["choices"].([]any); ok {
		nc := make([]any, len(choices))
		changed := false
		for i, ch := range choices {
			choice, _ := ch.(map[string]any)
			if choice == nil {
				nc[i] = ch
				continue
			}
			choiceChanged := false
			next := shallowCopy(choice)
			for _, holder := range []string{"delta", "message"} {
				val, _ := choice[holder].(map[string]any)
				if val == nil {
					continue
				}
				calls, _ := val["tool_calls"].([]any)
				if len(calls) == 0 {
					continue
				}
				newCalls := make([]any, len(calls))
				callChanged := false
				for j, call := range calls {
					c, _ := call.(map[string]any)
					if c == nil {
						newCalls[j] = call
						continue
					}
					fn, _ := c["function"].(map[string]any)
					if fn == nil {
						newCalls[j] = call
						continue
					}
					name, _ := fn["name"].(string)
					if orig, ok := nameMap[name]; ok {
						nc2 := shallowCopy(c)
						nf := shallowCopy(fn)
						nf["name"] = orig
						nc2["function"] = nf
						newCalls[j] = nc2
						callChanged = true
					} else {
						newCalls[j] = call
					}
				}
				if callChanged {
					nv := shallowCopy(val)
					nv["tool_calls"] = newCalls
					next[holder] = nv
					choiceChanged = true
				}
			}
			if choiceChanged {
				nc[i] = next
				changed = true
			} else {
				nc[i] = ch
			}
		}
		if changed {
			put("choices", nc)
		}
	}

	return out
}
