package upstream

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
)

// The test program stands in for 9flow-go, and for Devin CLI itself.
func TestMain(m *testing.M) {
	switch {
	case len(os.Args) == 2 && os.Args[1] == DevinToolsCommand:
		if ServeDevinTools(os.Stdin, os.Stdout, os.Stderr) != nil {
			os.Exit(1)
		}
	case len(os.Args) > 1 && os.Args[1] == "acp":
		fakeDevin()
	default:
		os.Exit(m.Run())
	}
}

// fakeDevin speaks ACP: it starts the MCP server from its config as the real
// one does, and calls the first tool it lists.
func fakeDevin() {
	in, out := json.NewDecoder(os.Stdin), json.NewEncoder(os.Stdout)
	next := func() (id any) {
		var m map[string]any
		if in.Decode(&m) != nil {
			os.Exit(0)
		}
		return m["id"]
	}
	say := func(text string) {
		_ = out.Encode(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{
			"update": map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"text": text}}}})
	}
	_ = out.Encode(map[string]any{"jsonrpc": "2.0", "id": next(), "result": map[string]any{}})
	_ = out.Encode(map[string]any{"jsonrpc": "2.0", "id": next(), "result": map[string]any{"sessionId": "s1"}})
	next()

	b, _ := os.ReadFile(filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "devin", "config.json"))
	var cfg struct {
		McpServers map[string]struct {
			Command string
			Args    []string
			Env     map[string]string
		}
	}
	_ = json.Unmarshal(b, &cfg)
	srv, ok := cfg.McpServers["clientTools"]
	if !ok {
		say("no tools")
		_ = out.Encode(map[string]any{"jsonrpc": "2.0", "method": "$/agent_stopped", "params": map[string]any{}})
		time.Sleep(time.Minute)
	}
	c := exec.Command(srv.Command, srv.Args...)
	c.Env = os.Environ()
	for k, v := range srv.Env {
		c.Env = append(c.Env, k+"="+v)
	}
	c.Stdin = strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize"}` + "\n" + `{"jsonrpc":"2.0","method":"notifications/initialized"}` + "\n" +
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}` + "\n" + `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"mcp_read_file"}}` + "\n")
	reply, err := c.Output()
	lines := strings.Split(strings.TrimSpace(string(reply)), "\n")
	if err != nil || len(lines) != 3 {
		say("the tool server failed")
		os.Exit(0)
	}
	var list struct {
		Result struct{ Tools []struct{ Name string } }
	}
	_ = json.Unmarshal([]byte(lines[1]), &list)
	if !strings.Contains(lines[2], "awaiting client") { // it has the result already
		say(lines[2])
		_ = out.Encode(map[string]any{"jsonrpc": "2.0", "method": "$/agent_stopped", "params": map[string]any{}})
		time.Sleep(time.Minute)
	}
	_ = out.Encode(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"update": map[string]any{
		"sessionUpdate": "tool_call", "toolCallId": "t1", "title": "Calling " + list.Result.Tools[0].Name + " from clientTools", "rawInput": map[string]any{"path": "a.go"}}}})
	time.Sleep(time.Minute) // the gateway ends it
}

func askDevin(t *testing.T, body map[string]any) string {
	t.Helper()
	b, _ := json.Marshal(body)
	resp, err := NewHTTPExecutor(5*time.Second).Execute(context.Background(), port.UpstreamCall{
		Provider: catalog.Provider{ID: "devin-cli", Executor: catalog.ExecutorDevinCLI}, Model: "m", Body: b, Stream: true})
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return string(out)
}

func TestDevinClientTools(t *testing.T) {
	self, _ := os.Executable()
	t.Setenv("CLI_DEVIN_BIN", self)
	tools := []any{map[string]any{"type": "function", "function": map[string]any{"name": "read_file", "description": "Reads \"a\" <file>", "parameters": map[string]any{"type": "object"}}}}
	user := map[string]any{"role": "user", "content": "hi"}

	got := askDevin(t, map[string]any{"messages": []any{user}, "tools": tools})
	if !strings.Contains(got, `"name":"read_file"`) || !strings.Contains(got, `"finish_reason":"tool_calls"`) || !strings.Contains(got, "[DONE]") {
		t.Fatalf("no tool call:\n%s", got)
	}
	got = askDevin(t, map[string]any{"tools": tools, "messages": []any{user,
		map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"id": "c1", "function": map[string]any{"name": "read_file", "arguments": "{}"}}}},
		map[string]any{"role": "tool", "tool_call_id": "c1", "content": "package main"}}})
	if !strings.Contains(got, "package main") || !strings.Contains(got, `"finish_reason":"stop"`) {
		t.Fatalf("the result of the tool is lost:\n%s", got)
	}
	if got = askDevin(t, map[string]any{"messages": []any{user}}); !strings.Contains(got, "no tools") {
		t.Fatalf("without tools:\n%s", got)
	}
	if runtime.GOOS != "linux" {
		return
	}
	// Every process is cleared away once it has ended.
	for end := time.Now().Add(8 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		left, _ := exec.Command("ps", "--ppid", itoaDevin(os.Getpid()), "-o", "stat=,args=").Output()
		if !strings.Contains(string(left), " acp") && !strings.Contains(string(left), "defunct") {
			return
		}
		if time.Now().After(end) {
			t.Fatalf("processes are left:\n%s", left)
		}
	}
}

func itoaDevin(n int) string { b, _ := json.Marshal(n); return string(b) }
