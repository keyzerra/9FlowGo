// Package mcpbridge exposes local stdio MCP servers over the MCP SSE
// transport (from 9router src/lib/mcp/stdioSseBridge.js). One child process
// runs per plugin while at least one SSE session is open; each stdout line
// (a JSON-RPC frame) is sent to every open session of that plugin. Long
// tool-result texts (page snapshots) are trimmed before forwarding.
package mcpbridge

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
)

// Plugin is one local stdio MCP server.
type Plugin struct {
	Name         string   `json:"name"`
	Title        string   `json:"title"`
	Description  string   `json:"description"`
	ExtensionURL string   `json:"extensionUrl,omitempty"`
	Command      string   `json:"-"`
	Args         []string `json:"-"`
	ToolNames    []string `json:"toolNames"`
}

// DefaultPlugins are the plugins of the original.
var DefaultPlugins = []Plugin{{
	Name: "browsermcp", Title: "Browser MCP", Description: "Control your running Chrome (requires Chrome extension)",
	ExtensionURL: "https://chromewebstore.google.com/detail/browser-mcp-automate-your/bjfgambnhccakkhmkepdoekmckoijdlc",
	Command:      "npx", Args: []string{"-y", "@browsermcp/mcp@latest"},
	ToolNames: []string{"browser_navigate", "browser_snapshot", "browser_click", "browser_type", "browser_screenshot",
		"browser_get_console_logs", "browser_wait", "browser_press_key", "browser_go_back", "browser_go_forward"},
}}

// ErrUnknown means the plugin name is not configured.
var ErrUnknown = errors.New("unknown plugin")

// ErrNotRunning means no process is running for the plugin.
var ErrNotRunning = errors.New("bridge not running")

type child struct {
	cmd      *exec.Cmd
	stdin    io.WriteCloser
	sessions map[string]func(string)
	done     chan struct{}
}

// Bridge manages the child processes.
type Bridge struct {
	Plugins []Plugin
	Logger  *slog.Logger

	mu       sync.Mutex
	children map[string]*child
}

// Find returns a configured plugin.
func (b *Bridge) Find(name string) (Plugin, bool) {
	for _, p := range b.Plugins {
		if p.Name == name {
			return p, true
		}
	}
	return Plugin{}, false
}

// List returns the configured plugins.
func (b *Bridge) List() []Plugin { return b.Plugins }

func (b *Bridge) log() *slog.Logger {
	if b.Logger != nil {
		return b.Logger
	}
	return slog.Default()
}

// Register opens a session (spawning the plugin if needed); send receives
// SSE-formatted frames. It returns the session id.
func (b *Bridge) Register(name string, send func(string)) (string, error) {
	p, ok := b.Find(name)
	if !ok {
		return "", ErrUnknown
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.children == nil {
		b.children = map[string]*child{}
	}
	c := b.children[name]
	if c == nil {
		var err error
		if c, err = b.spawn(p); err != nil {
			return "", err
		}
		b.children[name] = c
	}
	var raw [16]byte
	_, _ = rand.Read(raw[:])
	sid := hex.EncodeToString(raw[:])
	c.sessions[sid] = send
	return sid, nil
}

// Unregister closes a session; the process stops with the last session.
func (b *Bridge) Unregister(name, sid string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	c := b.children[name]
	if c == nil {
		return
	}
	delete(c.sessions, sid)
	if len(c.sessions) == 0 {
		_ = c.cmd.Process.Kill()
		delete(b.children, name)
	}
}

// HasSession reports whether sid is an open session of the plugin.
func (b *Bridge) HasSession(name, sid string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	c := b.children[name]
	if c == nil {
		return false
	}
	_, ok := c.sessions[sid]
	return ok
}

// Send writes one JSON-RPC message to the plugin's stdin.
func (b *Bridge) Send(name string, msg json.RawMessage) error {
	b.mu.Lock()
	c := b.children[name]
	b.mu.Unlock()
	if c == nil {
		return ErrNotRunning
	}
	var compact strings.Builder
	if !json.Valid(msg) {
		return fmt.Errorf("invalid JSON-RPC message")
	}
	compact.Write(msg)
	line := strings.ReplaceAll(compact.String(), "\n", " ") + "\n"
	_, err := io.WriteString(c.stdin, line)
	return err
}

// Close stops every child process.
func (b *Bridge) Close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	for name, c := range b.children {
		_ = c.cmd.Process.Kill()
		delete(b.children, name)
	}
}

func (b *Bridge) spawn(p Plugin) (*child, error) {
	cmd := exec.Command(p.Command, p.Args...)
	cmd.Env = os.Environ()
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start %s: %w", p.Name, err)
	}
	c := &child{cmd: cmd, stdin: stdin, sessions: map[string]func(string){}, done: make(chan struct{})}
	go func() {
		sc := bufio.NewScanner(stdout)
		sc.Buffer(make([]byte, 64<<10), 32<<20)
		for sc.Scan() {
			raw := strings.TrimSpace(sc.Text())
			if raw == "" {
				continue
			}
			frame := "event: message\ndata: " + FilterFrame(raw) + "\n\n"
			b.mu.Lock()
			sends := make([]func(string), 0, len(c.sessions))
			for _, s := range c.sessions {
				sends = append(sends, s)
			}
			b.mu.Unlock()
			for _, s := range sends {
				s(frame)
			}
		}
	}()
	go func() {
		sc := bufio.NewScanner(stderr)
		for sc.Scan() {
			b.log().Info("mcp", "plugin", p.Name, "stderr", sc.Text())
		}
	}()
	go func() {
		err := cmd.Wait()
		b.log().Info("mcp plugin exited", "plugin", p.Name, "err", err)
		b.mu.Lock()
		if b.children[p.Name] == c {
			delete(b.children, p.Name)
		}
		b.mu.Unlock()
		close(c.done)
	}()
	return c, nil
}

// ---------- frame filtering ----------

const (
	maxTextChars      = 50000
	collapseThreshold = 30
	keepHead          = 10
	keepTail          = 5
)

var (
	genericLine   = regexp.MustCompile(`(?m)^\s*-\s*generic:?\s*$\n?`)
	emptyTextLine = regexp.MustCompile(`(?m)^\s*-\s*text:\s*""\s*$\n?`)
	itemLine      = regexp.MustCompile(`^(\s*)-\s*([a-zA-Z]+)\b`)
)

// FilterFrame trims long text items of a tools/call result.
func FilterFrame(line string) string {
	var msg map[string]any
	if json.Unmarshal([]byte(line), &msg) != nil {
		return line
	}
	res, _ := msg["result"].(map[string]any)
	content, _ := res["content"].([]any)
	if content == nil {
		return line
	}
	changed := false
	for _, it := range content {
		m, _ := it.(map[string]any)
		if m["type"] != "text" {
			continue
		}
		t, _ := m["text"].(string)
		if f := SmartFilter(t); f != t {
			m["text"], changed = f, true
		}
	}
	if !changed {
		return line
	}
	b, err := json.Marshal(msg)
	if err != nil {
		return line
	}
	return string(b)
}

// SmartFilter drops empty snapshot lines, collapses long runs of sibling
// items and caps the text length.
func SmartFilter(text string) string {
	if len(text) < 2000 {
		return text
	}
	out := genericLine.ReplaceAllString(text, "")
	out = emptyTextLine.ReplaceAllString(out, "")
	out = collapse(out)
	if len(out) > maxTextChars {
		head := out[:maxTextChars-300]
		out = fmt.Sprintf("%s\n\n... [truncated %d chars by 9flow-go bridge. Page is large; ask user to scroll/navigate to a specific section, or click an element with the refs shown above]", head, len(text)-len(head))
	}
	return out
}

func collapse(text string) string {
	lines := strings.Split(text, "\n")
	var out []string
	for i := 0; i < len(lines); {
		m := itemLine.FindStringSubmatch(lines[i])
		if m == nil {
			out = append(out, lines[i])
			i++
			continue
		}
		indent, role := m[1], m[2]
		var sib []int // sibling start positions
		j := i
		for j < len(lines) {
			mm := itemLine.FindStringSubmatch(lines[j])
			if mm != nil && mm[1] == indent && mm[2] == role {
				sib = append(sib, j)
				j++
				continue
			}
			if strings.HasPrefix(lines[j], indent+" ") || strings.HasPrefix(lines[j], indent+"\t") {
				j++
				continue
			}
			break
		}
		if j-i >= collapseThreshold && len(sib) > keepHead+keepTail {
			headEnd, tailStart := sib[keepHead], sib[len(sib)-keepTail]
			out = append(out, lines[i:headEnd]...)
			out = append(out, fmt.Sprintf(`%s... [%d similar "%s" items omitted by 9flow-go bridge]`, indent, len(sib)-keepHead-keepTail, role))
			out = append(out, lines[tailStart:j]...)
		} else {
			out = append(out, lines[i:j]...)
		}
		i = j
	}
	return strings.Join(out, "\n")
}

// Known reports whether a plugin is configured.
func (b *Bridge) Known(name string) bool {
	_, ok := b.Find(name)
	return ok
}

// ListJSON returns the plugin list for the dashboard.
func (b *Bridge) ListJSON() any { return b.Plugins }
