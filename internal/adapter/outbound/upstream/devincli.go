package upstream

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
)

// Port of 9router open-sse/executors/devin-cli.js — routes completions through
// the official Devin CLI binary via the Agent Client Protocol (ACP) JSON-RPC
// 2.0 over stdio.
//
// Flow: spawn `devin acp` → initialize → session/new → session/prompt. The
// `session/update` notifications carry agent_message_chunk (reply text) and
// tool_call events; a client-tool call from the exposed MCP ("clientTools") is
// bridged back to an OpenAI tool_call and ends the turn. Deltas are emitted as
// OpenAI chat.completion.chunk SSE.
//
// Auth: noAuth — the subprocess inherits the parent environment and uses the
// credentials stored by `devin auth login` (~/.local/share/devin/credentials.toml).
//
// SECURITY: the default agent runs shell/file tools on the host. It is only
// safe on a local machine; DEVIN_PERMISSION_MODE defaults to "bypass" exactly
// as the original does (the stream would otherwise hang on the first prompt).

func init() { customExecutors[catalog.ExecutorDevinCLI] = (*HTTPExecutor).executeDevinCLI }

// devinMCPToolPrefix is MCP_TOOL_PREFIX: devin only discovers MCP tools whose
// name carries the mcp_ prefix.
const devinMCPToolPrefix = "mcp_"

// devinClientToolsScript is CLIENT_TOOLS_MCP_SCRIPT, written to a temp file and
// run by the current Node executable as the stdio MCP server exposing client
// tools. It is kept verbatim so the wire behaviour matches the original.
const devinClientToolsScript = `
import readline from "node:readline";
const TOOLS = JSON.parse(process.env.DEVIN_MCP_TOOLS || "[]");
const RESULTS = JSON.parse(process.env.DEVIN_MCP_RESULTS || "{}");
const rl = readline.createInterface({ input: process.stdin });
function send(o){ process.stdout.write(JSON.stringify(o) + "\n"); }
rl.on("line", (line) => {
  let m; try { m = JSON.parse(line); } catch { return; }
  if (m.method === "initialize") {
    send({ jsonrpc: "2.0", id: m.id, result: { protocolVersion: "2024-11-05", capabilities: { tools: {} }, serverInfo: { name: "clientTools", version: "1.0" } } });
  } else if (m.method === "tools/list") {
    send({ jsonrpc: "2.0", id: m.id, result: { tools: TOOLS } });
  } else if (m.method === "tools/call") {
    const name = m.params?.name || "";
    const seeded = RESULTS[name];
    const text = seeded !== undefined
      ? String(seeded)
      : "(awaiting client tool_result)";
    process.stderr.write("[client-tools] tool_call name=" + name + " seeded=" + (seeded !== undefined) + "\n");
    send({ jsonrpc: "2.0", id: m.id, result: { content: [{ type: "text", text }] } });
  }
});
`

// devinResolveBin mirrors resolveDevinBin: CLI_DEVIN_BIN → known installer
// paths → PATH lookup.
func devinResolveBin() string {
	if env := strings.TrimSpace(os.Getenv("CLI_DEVIN_BIN")); env != "" {
		return env
	}
	home, _ := os.UserHomeDir()
	isWin := runtime.GOOS == "windows"
	var candidates []string
	if isWin {
		local := os.Getenv("LOCALAPPDATA")
		if local == "" {
			local = filepath.Join(home, "AppData", "Local")
		}
		candidates = []string{
			filepath.Join(local, "devin", "cli", "bin", "devin.exe"),
			filepath.Join(home, ".local", "bin", "devin.exe"),
			filepath.Join(home, "scoop", "shims", "devin.exe"),
			filepath.Join(local, "Programs", "devin", "devin.exe"),
		}
	} else {
		candidates = []string{
			filepath.Join(home, ".local", "share", "devin", "bin", "devin"),
			filepath.Join(home, ".devin", "bin", "devin"),
			filepath.Join(home, ".local", "bin", "devin"),
			"/opt/homebrew/bin/devin",
			"/usr/local/bin/devin",
			"/usr/bin/devin",
		}
	}
	for _, c := range candidates {
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			return c
		}
	}
	if isWin {
		return "devin.exe"
	}
	return "devin"
}

// devinRPC encodes a JSON-RPC request line.
type devinRPC struct {
	JSONRPC string `json:"jsonrpc"`
	ID      *int   `json:"id,omitempty"`
	Method  string `json:"method"`
	Params  any    `json:"params"`
}

func devinEncodeRPC(method string, params any, id *int) []byte {
	msg := map[string]any{"jsonrpc": "2.0", "method": method, "params": params}
	if id != nil {
		msg["id"] = *id
	}
	b, _ := json.Marshal(msg)
	return append(b, '\n')
}

func devinMcpToolName(name string) string {
	if strings.HasPrefix(name, devinMCPToolPrefix) {
		return name
	}
	return devinMCPToolPrefix + name
}

func devinFromMcpToolName(name string) string {
	return strings.TrimPrefix(name, devinMCPToolPrefix)
}

// devinBuildClientToolsMcp mirrors buildClientToolsMcp: OpenAI function tools
// become MCP tool declarations.
func devinBuildClientToolsMcp(tools []any, resultMap map[string]string) map[string]any {
	mcpTools := []any{}
	for _, raw := range tools {
		t, _ := raw.(map[string]any)
		if t == nil {
			continue
		}
		f, _ := t["function"].(map[string]any)
		if f == nil {
			f = t
		}
		name, _ := f["name"].(string)
		if name == "" {
			continue
		}
		desc, _ := f["description"].(string)
		schema := f["parameters"]
		if schema == nil {
			schema = f["input_schema"]
		}
		if schema == nil {
			schema = map[string]any{"type": "object", "properties": map[string]any{}}
		}
		mcpTools = append(mcpTools, map[string]any{
			"name":        devinMcpToolName(name),
			"description": desc,
			"inputSchema": schema,
		})
	}
	if len(mcpTools) == 0 {
		return nil
	}
	env := map[string]string{"DEVIN_MCP_TOOLS": string(marshalRaw(mcpTools))}
	if len(resultMap) > 0 {
		env["DEVIN_MCP_RESULTS"] = string(marshalRaw(resultMap))
	}
	scriptPath := filepath.Join(os.TempDir(), "9router-devin-client-tools.mjs")
	_ = os.WriteFile(scriptPath, []byte(devinClientToolsScript), 0o644)
	return map[string]any{
		"command": os.Args[0], // process.execPath stand-in: the running binary
		"args":    []any{scriptPath},
		"env":     env,
	}
}

// devinExtractClientToolResults mirrors extractClientToolResults: tool_result
// content keyed by MCP tool name (mcp_<original>).
func devinExtractClientToolResults(messages []any) map[string]string {
	idToMcp := map[string]string{}
	results := map[string]string{}
	for _, raw := range messages {
		m, _ := raw.(map[string]any)
		if m == nil {
			continue
		}
		role, _ := m["role"].(string)
		if role == "assistant" {
			if calls, ok := m["tool_calls"].([]any); ok {
				for _, c := range calls {
					tc, _ := c.(map[string]any)
					if tc == nil {
						continue
					}
					id, _ := tc["id"].(string)
					name := ""
					if fn, _ := tc["function"].(map[string]any); fn != nil {
						name, _ = fn["name"].(string)
					}
					if name == "" {
						name, _ = tc["name"].(string)
					}
					if id != "" && name != "" {
						idToMcp[id] = devinMcpToolName(name)
					}
				}
			}
			if content, ok := m["content"].([]any); ok {
				for _, b := range content {
					blk, _ := b.(map[string]any)
					if blk == nil || blk["type"] != "tool_use" {
						continue
					}
					id, _ := blk["id"].(string)
					name, _ := blk["name"].(string)
					if id != "" && name != "" {
						idToMcp[id] = devinMcpToolName(name)
					}
				}
			}
		}
		if role == "tool" {
			if id, _ := m["tool_call_id"].(string); id != "" {
				if mcpName := idToMcp[id]; mcpName != "" {
					results[mcpName] = jsContentString(m["content"])
				}
			}
		}
		if role == "user" {
			if content, ok := m["content"].([]any); ok {
				for _, b := range content {
					blk, _ := b.(map[string]any)
					if blk == nil || blk["type"] != "tool_result" {
						continue
					}
					id, _ := blk["tool_use_id"].(string)
					if mcpName := idToMcp[id]; id != "" && mcpName != "" {
						results[mcpName] = jsContentString(blk["content"])
					}
				}
			}
		}
	}
	return results
}

// jsContentString is typeof c === "string" ? c : JSON.stringify(c ?? "").
func jsContentString(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	if v == nil {
		return `""`
	}
	return string(marshalRaw(v))
}

var devinCwdPattern = regexp.MustCompile(`(?i)<cwd>\s*([^<]+?)\s*</cwd>`)

// devinResolveWorkspaceCwd mirrors resolveWorkspaceCwd: the first absolute
// existing directory found in the request's workspace fields or <cwd> tags; the
// temp dir otherwise.
func devinResolveWorkspaceCwd(body map[string]any) string {
	var candidates []string
	push := func(s string) {
		if s = strings.TrimSpace(s); s != "" {
			candidates = append(candidates, s)
		}
	}
	field := func(m map[string]any, k string) {
		if m == nil {
			return
		}
		if s, ok := m[k].(string); ok {
			push(s)
		}
	}
	for _, k := range []string{"cwd", "working_directory", "workdir", "workspace"} {
		field(body, k)
	}
	if meta, _ := body["metadata"].(map[string]any); meta != nil {
		field(meta, "cwd")
		field(meta, "working_directory")
	}
	scanText := func(s string) {
		for _, m := range devinCwdPattern.FindAllStringSubmatch(s, -1) {
			push(m[1])
		}
	}
	scanMessages := func(msgs any) {
		list, _ := msgs.([]any)
		for _, raw := range list {
			switch msg := raw.(type) {
			case string:
				scanText(msg)
				continue
			case map[string]any:
				switch c := msg["content"].(type) {
				case string:
					scanText(c)
				case []any:
					for _, pr := range c {
						switch p := pr.(type) {
						case string:
							scanText(p)
						case map[string]any:
							if s, ok := p["text"].(string); ok {
								scanText(s)
							}
							if s, ok := p["input_text"].(string); ok {
								scanText(s)
							}
							if s, ok := p["content"].(string); ok {
								scanText(s)
							}
						}
					}
				}
				if msg["type"] == "message" {
					if c, ok := msg["content"].([]any); ok {
						for _, pr := range c {
							if p, ok := pr.(map[string]any); ok {
								if s, ok := p["text"].(string); ok {
									scanText(s)
								} else if s, ok := p["input_text"].(string); ok {
									scanText(s)
								}
							}
						}
					}
				}
			}
		}
	}
	scanMessages(body["messages"])
	scanMessages(body["input"])

	for _, c := range candidates {
		if filepath.IsAbs(c) {
			if st, err := os.Stat(c); err == nil && st.IsDir() {
				return c
			}
		}
	}
	return os.TempDir()
}

// devinBuildPromptText mirrors buildPromptText: the whole conversation is
// inlined so the agent has full context.
func devinBuildPromptText(messages []any) string {
	lines := []string{}
	for _, raw := range messages {
		m, _ := raw.(map[string]any)
		if m == nil {
			continue
		}
		role, _ := m["role"].(string)
		if role == "" {
			role = "user"
		}
		text := ""
		switch content := m["content"].(type) {
		case string:
			text = content
		case []any:
			for _, pr := range content {
				p, _ := pr.(map[string]any)
				if p == nil {
					continue
				}
				switch p["type"] {
				case "text":
					if s, ok := p["text"].(string); ok {
						text += s
					}
				case "tool_use":
					text += fmt.Sprintf("\n[Tool call %v id=%v]\n%s\n", p["name"], p["id"], jsJSONOr(p["input"], map[string]any{}))
				case "tool_result":
					text += fmt.Sprintf("\n[Tool result id=%v]\n%s\n", p["tool_use_id"], jsContentString(p["content"]))
				}
			}
		}
		if role == "assistant" {
			if calls, ok := m["tool_calls"].([]any); ok && len(calls) > 0 {
				parts := make([]string, 0, len(calls))
				for _, c := range calls {
					tc, _ := c.(map[string]any)
					if tc == nil {
						continue
					}
					name := "tool"
					if fn, _ := tc["function"].(map[string]any); fn != nil {
						if s, ok := fn["name"].(string); ok && s != "" {
							name = s
						}
					} else if s, ok := tc["name"].(string); ok && s != "" {
						name = s
					}
					var args any
					if fn, _ := tc["function"].(map[string]any); fn != nil && fn["arguments"] != nil {
						args = fn["arguments"]
					} else if tc["arguments"] != nil {
						args = tc["arguments"]
					} else {
						args = map[string]any{}
					}
					argStr := jsContentString(args)
					parts = append(parts, fmt.Sprintf("[Tool call %s id=%v]\n%s", name, tc["id"], argStr))
				}
				all := append([]string{text}, parts...)
				kept := []string{}
				for _, s := range all {
					if s != "" {
						kept = append(kept, s)
					}
				}
				text = strings.Join(kept, "\n\n")
			}
		}
		if role == "tool" {
			text = fmt.Sprintf("[Tool result id=%v]\n%s", m["tool_call_id"], jsContentString(m["content"]))
		}
		if strings.TrimSpace(text) == "" {
			continue
		}
		switch role {
		case "system":
			lines = append(lines, "[System]\n"+text)
		case "assistant":
			lines = append(lines, "[Assistant]\n"+text)
		case "tool":
			lines = append(lines, "[Tool]\n"+text)
		default:
			lines = append(lines, "[User]\n"+text)
		}
	}
	if len(lines) == 0 {
		return "(empty)"
	}
	return strings.Join(lines, "\n\n")
}

// jsJSONOr is JSON.stringify(v ?? fallback).
func jsJSONOr(v, fallback any) string {
	if v == nil {
		v = fallback
	}
	return string(marshalRaw(v))
}

// devinExtractResultText mirrors extractResultText.
func devinExtractResultText(result map[string]any) string {
	if result == nil {
		return ""
	}
	for _, k := range []string{"content", "text"} {
		if s, ok := result[k].(string); ok {
			return s
		}
	}
	if msg, _ := result["message"].(map[string]any); msg != nil {
		if s, ok := msg["content"].(string); ok {
			return s
		}
	}
	if msgs, ok := result["messages"].([]any); ok {
		parts := []string{}
		for _, raw := range msgs {
			m, _ := raw.(map[string]any)
			if m != nil && m["role"] == "assistant" {
				parts = append(parts, jsString(m["content"]))
			}
		}
		return strings.Join(parts, "\n")
	}
	return ""
}

// devinCleanupMcp removes the throwaway XDG_CONFIG_HOME that carried the
// client-tools MCP config.
func devinCleanupMcp(dir *string) {
	if *dir == "" {
		return
	}
	_ = os.RemoveAll(*dir)
	*dir = ""
}

// executeDevinCLI spawns `devin acp` and bridges the ACP stream into OpenAI SSE.
func (e *HTTPExecutor) executeDevinCLI(ctx context.Context, call port.UpstreamCall) (*port.UpstreamResponse, error) {
	if call.Action == port.ActionListModels {
		return errorResponse(http.StatusBadRequest, "live model list is not available for devin-cli"), nil
	}
	var body map[string]any
	if json.Unmarshal(call.Body, &body) != nil || body == nil {
		body = map[string]any{}
	}
	messagesRaw := body["messages"]
	if _, ok := messagesRaw.([]any); !ok {
		messagesRaw = body["input"]
	}
	messages, _ := messagesRaw.([]any)

	promptText := devinBuildPromptText(messages)
	workspaceCwd := devinResolveWorkspaceCwd(body)
	devinBin := devinResolveBin()
	model := call.Model

	mcpServers := map[string]any{}
	if raw := strings.TrimSpace(os.Getenv("DEVIN_MCP_SERVERS")); raw != "" {
		var parsed map[string]any
		if json.Unmarshal([]byte(raw), &parsed) == nil {
			for k, v := range parsed {
				mcpServers[k] = v
			}
		}
	}
	clientTools, _ := body["tools"].([]any)
	clientToolResults := devinExtractClientToolResults(messages)
	clientToolsMcp := devinBuildClientToolsMcp(clientTools, clientToolResults)
	hasClientTools := clientToolsMcp != nil
	if hasClientTools {
		mcpServers["clientTools"] = clientToolsMcp
	}
	mcpConfigDir := ""
	if len(mcpServers) > 0 {
		if dir, err := os.MkdirTemp("", "devin-mcp-"); err == nil {
			cfgDev := filepath.Join(dir, "devin")
			if os.MkdirAll(cfgDev, 0o755) == nil {
				cfg, _ := json.Marshal(map[string]any{"mcpServers": mcpServers})
				if os.WriteFile(filepath.Join(cfgDev, "config.json"), cfg, 0o644) == nil {
					mcpConfigDir = dir
				}
			}
		}
	}

	pr, pw := io.Pipe()
	state := &devinStreamState{
		model:          model,
		responseID:     fmt.Sprintf("chatcmpl-devin-%d", e.now().UnixMilli()),
		created:        e.now().Unix(),
		promptLen:      len(promptText),
		hasClientTools: hasClientTools,
		pendingTools:   map[string]string{},
	}
	go func() {
		defer pw.Close()
		state.run(ctx, pw, devinBin, promptText, workspaceCwd, mcpConfigDir)
	}()

	resp := &port.UpstreamResponse{
		Status:      http.StatusOK,
		ContentType: "text/event-stream",
		Body:        pr,
	}
	return resp, nil
}

type devinStreamState struct {
	model          string
	responseID     string
	created        int64
	promptLen      int
	hasClientTools bool
	pendingTools   map[string]string

	mu          sync.Mutex
	roleEmitted bool
	finished    bool
	totalText   string
	toolUseEmit bool
	sessionID   string
	initDone    bool
	sessionMade bool
	promptSent  bool
	stdinClosed bool
}

func (s *devinStreamState) emit(pw *io.PipeWriter, frame map[string]any) {
	b, _ := json.Marshal(frame)
	_, _ = pw.Write([]byte("data: " + string(b) + "\n\n"))
}

func (s *devinStreamState) emitDelta(pw *io.PipeWriter, delta string) {
	if !s.roleEmitted {
		s.emit(pw, map[string]any{
			"id": s.responseID, "object": "chat.completion.chunk", "created": s.created, "model": s.model,
			"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"role": "assistant", "content": ""}, "finish_reason": nil}},
		})
		s.roleEmitted = true
	}
	s.totalText += delta
	s.emit(pw, map[string]any{
		"id": s.responseID, "object": "chat.completion.chunk", "created": s.created, "model": s.model,
		"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"content": delta}, "finish_reason": nil}},
	})
}

func (s *devinStreamState) emitToolUse(pw *io.PipeWriter, toolName, args, toolCallID string) {
	if !s.roleEmitted {
		s.emit(pw, map[string]any{
			"id": s.responseID, "object": "chat.completion.chunk", "created": s.created, "model": s.model,
			"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"role": "assistant", "content": nil}, "finish_reason": nil}},
		})
		s.roleEmitted = true
	}
	argsStr := args
	if !strings.HasPrefix(argsStr, "{") && !strings.HasPrefix(argsStr, "[") {
		argsStr = string(marshalRaw(argsStr))
	}
	s.emit(pw, map[string]any{
		"id": s.responseID, "object": "chat.completion.chunk", "created": s.created, "model": s.model,
		"choices": []any{map[string]any{"index": 0, "delta": map[string]any{
			"tool_calls": []any{map[string]any{"index": 0, "id": toolCallID, "type": "function",
				"function": map[string]any{"name": toolName, "arguments": argsStr}}},
		}, "finish_reason": nil}},
	})
}

func (s *devinStreamState) finish(pw *io.PipeWriter, child *exec.Cmd, errMsg, finishReason string) {
	s.mu.Lock()
	if s.finished {
		s.mu.Unlock()
		return
	}
	s.finished = true
	s.mu.Unlock()
	if errMsg != "" {
		s.emit(pw, map[string]any{"error": map[string]any{"message": errMsg, "type": "devin_cli_error"}})
	} else {
		s.emit(pw, map[string]any{
			"id": s.responseID, "object": "chat.completion.chunk", "created": s.created, "model": s.model,
			"choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": finishReason}},
			"usage": map[string]any{
				"prompt_tokens":     (s.promptLen + 3) / 4,
				"completion_tokens": (len(s.totalText) + 3) / 4,
				"total_tokens":      (s.promptLen + len(s.totalText) + 3) / 4,
				"estimated":         true,
			},
		})
	}
	_, _ = pw.Write([]byte("data: [DONE]\n\n"))
	if child != nil && child.Process != nil {
		time.AfterFunc(2*time.Second, func() { _ = child.Process.Kill() })
	}
	_ = pw.Close()
}

// run spawns the subprocess, drives the ACP state machine and writes SSE.
func (s *devinStreamState) run(ctx context.Context, pw *io.PipeWriter, devinBin, promptText, cwd, mcpDir string) {
	args := []string{"acp"}
	if at := strings.TrimSpace(os.Getenv("CLI_DEVIN_AGENT_TYPE")); at != "" {
		args = append(args, "--agent-type", at)
	}
	env := append([]string{}, os.Environ()...)
	perm := os.Getenv("DEVIN_PERMISSION_MODE")
	if perm == "" {
		perm = "bypass"
	}
	env = append(env, "DEVIN_PERMISSION_MODE="+perm)
	if mcpDir != "" {
		env = append(env, "XDG_CONFIG_HOME="+mcpDir)
	}
	cmd := exec.Command(devinBin, args...)
	cmd.Dir = cwd
	cmd.Env = env
	stdin, err := cmd.StdinPipe()
	if err != nil {
		s.finish(pw, nil, "Devin CLI spawn error: "+err.Error(), "")
		devinCleanupMcp(&mcpDir)
		return
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		s.finish(pw, nil, "Devin CLI spawn error: "+err.Error(), "")
		devinCleanupMcp(&mcpDir)
		return
	}
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		msg := "Devin CLI spawn error: " + err.Error()
		if strings.Contains(err.Error(), "executable file not found") || os.IsNotExist(err) {
			msg = "Devin CLI not found: " + devinBin + ". Install via https://cli.devin.ai or set CLI_DEVIN_BIN env var."
		}
		s.writeSpawnError(pw, msg)
		devinCleanupMcp(&mcpDir)
		return
	}
	defer devinCleanupMcp(&mcpDir)

	stop := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = cmd.Process.Kill()
		case <-stop:
		}
	}()
	defer close(stop)

	var writeMu sync.Mutex
	writeLine := func(b []byte) {
		writeMu.Lock()
		defer writeMu.Unlock()
		if !s.stdinClosed {
			_, _ = stdin.Write(b)
		}
	}
	idCounter := 0
	send := func(method string, params any) {
		idCounter++
		id := idCounter
		writeLine(devinEncodeRPC(method, params, &id))
	}

	// initialize
	send("initialize", map[string]any{
		"protocolVersion": "0.3",
		"clientInfo":      map[string]any{"name": "9router", "version": "1.0"},
		"capabilities":    map[string]any{},
	})

	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 0, 1<<20), 1<<24)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var msg map[string]any
		if json.Unmarshal([]byte(line), &msg) != nil {
			continue
		}
		_, hasResult := msg["result"]
		_, hasMethod := msg["method"]
		idVal := msg["id"]

		// Initialize response
		if !s.initDone && hasResult && !hasMethod {
			s.initDone = true
			params := map[string]any{"cwd": cwd, "mcpServers": []any{}}
			if s.model != "" {
				params["model"] = s.model
			}
			send("session/new", params)
			continue
		}
		// session/new response
		if s.initDone && !s.sessionMade && hasResult && !hasMethod {
			res, _ := msg["result"].(map[string]any)
			sid := ""
			if res != nil {
				sid, _ = res["sessionId"].(string)
			}
			if sid == "" {
				s.finish(pw, cmd, "Devin ACP: session/new returned no sessionId", "")
				return
			}
			s.sessionID = sid
			s.sessionMade = true
			s.promptSent = true
			send("session/prompt", map[string]any{
				"sessionId": sid,
				"prompt":    []any{map[string]any{"type": "text", "text": promptText}},
			})
			continue
		}
		// session/prompt response (final result when nothing streamed)
		if s.sessionMade && s.promptSent && hasResult && !hasMethod {
			if !s.roleEmitted {
				res, _ := msg["result"].(map[string]any)
				if content := devinExtractResultText(res); content != "" {
					s.totalText = content
					s.emitDelta(pw, content)
				}
				stopReason := jsString(res["stopReason"])
				if stopReason != "" && stopReason != "cancelled" {
					s.finish(pw, cmd, "", "stop")
				}
			}
			continue
		}
		method := jsString(msg["method"])
		params, _ := msg["params"].(map[string]any)

		// Permission requests → auto-approve the first allow option
		if method == "session/request_permission" && idVal != nil {
			options, _ := params["options"].([]any)
			var allow map[string]any
			for _, raw := range options {
				o, _ := raw.(map[string]any)
				if o == nil {
					continue
				}
				if strings.Contains(strings.ToLower(jsString(o["kind"])), "allow") {
					allow = o
					break
				}
			}
			if allow == nil && len(options) > 0 {
				allow, _ = options[0].(map[string]any)
			}
			if allow != nil {
				reply, _ := json.Marshal(map[string]any{
					"jsonrpc": "2.0", "id": idVal,
					"result": map[string]any{"outcome": map[string]any{"outcome": "selected", "optionId": allow["optionId"]}},
				})
				writeLine(append(reply, '\n'))
			}
			continue
		}
		// Agent stopped notification
		if method == "_cognition.ai/agent_stopped" || method == "$/agent_stopped" {
			if jsString(params["cause"]) == "error" {
				errText := firstNonEmpty(jsString(params["errorMessage"]), jsString(params["message"]), jsString(params["error"]), "Devin agent error")
				s.finish(pw, cmd, errText, "")
			} else {
				s.finish(pw, cmd, "", "stop")
			}
			return
		}
		// Streaming notifications
		if method == "session/update" || method == "$/update" {
			if params == nil {
				continue
			}
			update, _ := params["update"].(map[string]any)
			typ := jsString(params["type"])
			contentField := params["content"]
			if update != nil {
				if t := jsString(update["sessionUpdate"]); t != "" {
					typ = t
				}
				if v, ok := update["content"]; ok {
					contentField = v
				}
			}
			deltaText := ""
			switch c := contentField.(type) {
			case string:
				deltaText = c
			case map[string]any:
				deltaText = jsString(c["text"])
			}
			if deltaText == "" {
				deltaText = firstNonEmpty(jsString(params["delta"]), jsString(params["text"]))
			}
			// Client-tool bridge
			if s.hasClientTools && !s.toolUseEmit && (typ == "tool_call" || typ == "tool_call_update") {
				var upd map[string]any
				if update != nil {
					upd = update
				} else {
					upd = params
				}
				tcID := jsString(upd["toolCallId"])
				title := jsString(upd["title"])
				if strings.HasPrefix(title, "Calling mcp_") && strings.Contains(title, "from clientTools") {
					m := regexp.MustCompile(`^Calling (mcp_\S+)\b`).FindStringSubmatch(title)
					if m != nil {
						orig := devinFromMcpToolName(m[1])
						if tcID != "" && orig != "" {
							s.pendingTools[tcID] = orig
						}
					}
				}
				orig := s.pendingTools[tcID]
				if orig != "" && upd["rawInput"] != nil {
					s.toolUseEmit = true
					delete(s.pendingTools, tcID)
					if tcID == "" {
						tcID = fmt.Sprintf("call_%d", s.created)
					}
					s.emitToolUse(pw, orig, string(marshalRaw(upd["rawInput"])), tcID)
					s.finish(pw, cmd, "", "tool_calls")
					return
				}
				continue
			}
			switch typ {
			case "agent_message_chunk", "message_delta", "text_delta", "content_delta":
				if deltaText != "" {
					s.emitDelta(pw, deltaText)
				}
			case "message_stop", "stop", "done":
				s.finish(pw, cmd, "", "stop")
				return
			case "error":
				s.finish(pw, cmd, firstNonEmpty(jsString(params["message"]), jsString(params["error"]), "Devin ACP error"), "")
				return
			}
			continue
		}
		// Error responses
		if errObj, ok := msg["error"].(map[string]any); ok && errObj != nil {
			s.finish(pw, cmd, fmt.Sprintf("Devin ACP error %s: %s", jsString(errObj["code"]), jsString(errObj["message"])), "")
			return
		}
	}

	// Close stdin → devin exits; wait for exit code.
	writeMu.Lock()
	s.stdinClosed = true
	writeMu.Unlock()
	_ = stdin.Close()
	waitErr := cmd.Wait()
	if !s.finished {
		code := 0
		if waitErr != nil {
			if ee, ok := waitErr.(*exec.ExitError); ok {
				code = ee.ExitCode()
			}
		}
		if code != 0 && !s.roleEmitted {
			s.finish(pw, cmd, fmt.Sprintf("Devin CLI exited with code %d", code), "")
		} else {
			s.finish(pw, cmd, "", "stop")
		}
	}
}

func (s *devinStreamState) writeSpawnError(pw *io.PipeWriter, msg string) {
	s.emit(pw, map[string]any{"error": map[string]any{"message": msg, "type": "devin_cli_error", "code": "spawn_failed"}})
	_, _ = pw.Write([]byte("data: [DONE]\n\n"))
	_ = pw.Close()
}
