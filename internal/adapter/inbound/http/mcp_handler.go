package http

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/clitools"
)

// MCPBridge runs local stdio MCP plugins behind the MCP SSE transport.
type MCPBridge interface {
	Known(name string) bool
	Register(name string, send func(string)) (string, error)
	Unregister(name, sid string)
	HasSession(name, sid string) bool
	Send(name string, msg json.RawMessage) error
	ListJSON() any
}

// MCPTokenHeader carries the bridge token Cowork sends to /api/mcp/*.
const MCPTokenHeader = "X-Router-MCP-Token"

// mcpAuthorized: local caller with an admin session/token, or the bridge
// token (which is valid only for /api/mcp/*).
func (s *Server) mcpAuthorized(r *http.Request) bool {
	if !s.isLocal(r) {
		return false
	}
	if t := r.Header.Get(MCPTokenHeader); t != "" && s.MCPToken != "" {
		return subtle.ConstantTimeCompare([]byte(t), []byte(s.MCPToken)) == 1
	}
	return s.authorized(r)
}

// registerMCP adds the stdio→SSE bridge (from 9router src/app/api/mcp/[plugin]).
func (s *Server) registerMCP(mux *http.ServeMux) {
	if s.MCP == nil {
		return
	}
	mux.HandleFunc("GET /api/mcp/{plugin}/sse", func(w http.ResponseWriter, r *http.Request) {
		if !s.mcpAuthorized(r) {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "Local only: authorization required"})
			return
		}
		name := r.PathValue("plugin")
		if !s.MCP.Known(name) {
			http.Error(w, "Unknown plugin: "+name, http.StatusNotFound)
			return
		}
		fl, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "streaming unsupported", http.StatusInternalServerError)
			return
		}
		frames := make(chan string, 256)
		var once sync.Once
		done := make(chan struct{})
		sid, err := s.MCP.Register(name, func(f string) {
			select {
			case frames <- f:
			case <-done:
			default: // slow client: drop rather than block the plugin
			}
		})
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		defer once.Do(func() { close(done); s.MCP.Unregister(name, sid) })
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache, no-transform")
		w.Header().Set("X-Accel-Buffering", "no")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "event: endpoint\ndata: /api/mcp/"+url.PathEscape(name)+"/message?sessionId="+sid+"\n\n")
		fl.Flush()
		ping := time.NewTicker(25 * time.Second)
		defer ping.Stop()
		for {
			select {
			case <-r.Context().Done():
				return
			case f := <-frames:
				if _, err := io.WriteString(w, f); err != nil {
					return
				}
				fl.Flush()
			case <-ping.C:
				if _, err := io.WriteString(w, ": ping\n\n"); err != nil {
					return
				}
				fl.Flush()
			}
		}
	})
	mux.HandleFunc("POST /api/mcp/{plugin}/message", func(w http.ResponseWriter, r *http.Request) {
		if !s.mcpAuthorized(r) {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "Local only: authorization required"})
			return
		}
		name := r.PathValue("plugin")
		if !s.MCP.Known(name) {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "Unknown plugin: " + name})
			return
		}
		if !s.MCP.HasSession(name, r.URL.Query().Get("sessionId")) {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "unknown session"})
			return
		}
		b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4<<20))
		if err != nil || !json.Valid(b) {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid JSON-RPC message"})
			return
		}
		if err := s.MCP.Send(name, b); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		w.WriteHeader(http.StatusAccepted)
	})
}

// registerMCPAdmin adds plugin listing, the MCP registry and the tool probe
// (from 9router src/app/api/cli-tools/cowork-mcp-{registry,tools}).
func (s *Server) registerMCPAdmin(mux *http.ServeMux) {
	if s.MCP != nil {
		mux.HandleFunc("GET /api/mcp", func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, http.StatusOK, map[string]any{"plugins": s.MCP.ListJSON()})
		})
	}
	mux.HandleFunc("GET /api/cli-tools/cowork-mcp-registry", s.mcpRegistry)
	mux.HandleFunc("POST /api/cli-tools/cowork-mcp-tools", s.mcpTools)
}

// expandLocalPlugins turns local plugin names into bridge entries that
// carry the bridge token.
func (s *Server) expandLocalPlugins(p *clitools.Params, names []string) error {
	for _, n := range names {
		if s.MCP == nil || !s.MCP.Known(n) {
			return errors.New("unknown local plugin: " + n)
		}
		p.MCPServers = append(p.MCPServers, clitools.MCPServer{
			Name: n, URL: "http://localhost:" + strconv.Itoa(s.LocalPort) + "/api/mcp/" + n + "/sse", Transport: "sse",
			Headers: map[string]string{MCPTokenHeader: s.MCPToken}, ToolNames: clitools.LocalPluginTools(n),
		})
	}
	return nil
}

var registryCache struct {
	mu   sync.Mutex
	at   time.Time
	data []map[string]any
}

const mcpRegistryURL = "https://api.anthropic.com/mcp-registry/v0/servers"

func directConnect(u string) bool {
	low := strings.ToLower(u)
	if !strings.HasPrefix(low, "https://") || strings.ContainsAny(u, "<{") {
		return false
	}
	pu, err := url.Parse(u)
	if err != nil {
		return false
	}
	h := strings.ToLower(pu.Hostname())
	if h == "mcp.claude.com" || strings.HasSuffix(h, ".mcp.claude.com") || (h == "api.anthropic.com" && strings.HasPrefix(pu.Path, "/mcp")) {
		return false
	}
	return true
}

func (s *Server) mcpRegistry(w http.ResponseWriter, r *http.Request) {
	registryCache.mu.Lock()
	defer registryCache.mu.Unlock()
	if r.URL.Query().Get("refresh") != "1" && registryCache.data != nil && time.Since(registryCache.at) < time.Hour {
		writeJSON(w, http.StatusOK, map[string]any{"cached": true, "servers": registryCache.data, "total": len(registryCache.data)})
		return
	}
	out := []map[string]any{}
	seen := map[string]bool{}
	cursor := ""
	for i := 0; i < 20; i++ {
		u := mcpRegistryURL + "?limit=500&visibility=commercial,gsuite,gsuite-google"
		if cursor != "" {
			u += "&cursor=" + url.QueryEscape(cursor)
		}
		req, _ := http.NewRequestWithContext(r.Context(), http.MethodGet, u, nil)
		req.Header.Set("Accept", "application/json")
		resp, err := publicHTTP.Do(req)
		if err != nil {
			break
		}
		var page struct {
			Servers []struct {
				Server struct {
					Name, Title, Description string
					Remotes                  []struct{ Type, URL string } `json:"remotes"`
				} `json:"server"`
				Meta map[string]json.RawMessage `json:"_meta"`
			} `json:"servers"`
			Metadata struct {
				NextCursor string `json:"nextCursor"`
			} `json:"metadata"`
		}
		err = json.NewDecoder(io.LimitReader(resp.Body, 32<<20)).Decode(&page)
		resp.Body.Close()
		if err != nil || resp.StatusCode != http.StatusOK {
			break
		}
		for _, it := range page.Servers {
			var meta struct {
				Slug, DisplayName, OneLiner, IconURL string
				IsAuthless                           bool     `json:"isAuthless"`
				ToolNames                            []string `json:"toolNames"`
				RequiredFields                       []any    `json:"requiredFields"`
			}
			_ = json.Unmarshal(it.Meta["com.anthropic.api/mcp-registry"], &meta)
			if len(it.Server.Remotes) == 0 || !directConnect(it.Server.Remotes[0].URL) || len(meta.RequiredFields) > 0 {
				continue
			}
			rem := it.Server.Remotes[0]
			if seen[rem.URL] {
				continue
			}
			seen[rem.URL] = true
			tr := "http"
			if rem.Type == "sse" {
				tr = "sse"
			}
			tools := meta.ToolNames
			if tools == nil {
				tools = []string{}
			}
			out = append(out, map[string]any{"name": it.Server.Name, "slug": firstStr(meta.Slug, it.Server.Name),
				"title":       firstStr(it.Server.Title, firstStr(meta.DisplayName, it.Server.Name)),
				"description": firstStr(it.Server.Description, meta.OneLiner), "url": rem.URL, "transport": tr,
				"oauth": !meta.IsAuthless, "toolNames": tools, "toolCount": len(tools), "iconUrl": meta.IconURL})
		}
		if cursor = page.Metadata.NextCursor; cursor == "" {
			break
		}
	}
	registryCache.data, registryCache.at = out, time.Now()
	writeJSON(w, http.StatusOK, map[string]any{"cached": false, "servers": out, "total": len(out)})
}

// mcpTools probes an MCP server (initialize + tools/list). Remote callers
// may only probe public https hosts.
func (s *Server) mcpTools(w http.ResponseWriter, r *http.Request) {
	var in struct {
		URL string `json:"url"`
	}
	if err := decode(r, &in); err != nil || in.URL == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "url required"})
		return
	}
	pu, err := url.Parse(in.URL)
	if err != nil || (pu.Scheme != "https" && pu.Scheme != "http") || pu.Host == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid url"})
		return
	}
	client := &http.Client{Timeout: 8 * time.Second}
	if !s.isLocal(r) {
		if pu.Scheme != "https" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "only https URLs can be probed remotely"})
			return
		}
		client = publicHTTP
	}
	writeJSON(w, http.StatusOK, probeMCP(r, client, in.URL))
}

func probeMCP(r *http.Request, client *http.Client, u string) map[string]any {
	post := func(body, session string) (*http.Response, error) {
		req, _ := http.NewRequestWithContext(r.Context(), http.MethodPost, u, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("MCP-Protocol-Version", "2025-06-18")
		if session != "" {
			req.Header.Set("Mcp-Session-Id", session)
		}
		return client.Do(req)
	}
	empty := []any{}
	resp, err := post(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"9flow-go","version":"1"}}}`, "")
	if err != nil {
		return map[string]any{"error": err.Error(), "tools": empty}
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	resp.Body.Close()
	if resp.StatusCode == 401 || resp.StatusCode == 403 {
		return map[string]any{"requiresAuth": true, "tools": empty}
	}
	if resp.StatusCode >= 300 {
		return map[string]any{"error": "init " + strconv.Itoa(resp.StatusCode), "tools": empty}
	}
	session := resp.Header.Get("Mcp-Session-Id")
	if r2, err := post(`{"jsonrpc":"2.0","method":"notifications/initialized","params":{}}`, session); err == nil {
		r2.Body.Close()
	}
	resp, err = post(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`, session)
	if err != nil {
		return map[string]any{"error": err.Error(), "tools": empty}
	}
	defer resp.Body.Close()
	if resp.StatusCode == 401 || resp.StatusCode == 403 {
		return map[string]any{"requiresAuth": true, "tools": empty}
	}
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	var parsed struct {
		ID     any `json:"id"`
		Result struct {
			Tools []struct{ Name, Description string } `json:"tools"`
		} `json:"result"`
	}
	if strings.Contains(resp.Header.Get("Content-Type"), "text/event-stream") {
		for _, line := range strings.Split(string(b), "\n") {
			if strings.HasPrefix(line, "data:") && json.Unmarshal([]byte(strings.TrimSpace(line[5:])), &parsed) == nil && parsed.ID == float64(2) {
				break
			}
		}
	} else {
		_ = json.Unmarshal(b, &parsed)
	}
	tools := []map[string]any{}
	for _, t := range parsed.Result.Tools {
		tools = append(tools, map[string]any{"name": t.Name, "description": t.Description})
	}
	return map[string]any{"tools": tools}
}
