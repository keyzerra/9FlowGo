package management

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/keyzerra/9FlowGo/internal/domain/connection"
)

// Port of 9router open-sse/services/cursorModels.js: the live Cursor catalog
// comes from the AgentService `GetUsableModels` Connect RPC (an unframed
// protobuf body, application/proto). The model-picker flags in field 2 resolve
// the "Auto (Server Picks)" entry to the account's default agent-capable model.

const (
	CursorModelsEndpoint = "https://agent.api5.cursor.sh/agent.v1.AgentService/GetUsableModels"
	cursorModelCacheTTL  = 5 * time.Minute
	cursorFetchTimeout   = 10 * time.Second
)

// CursorModel is one live catalog entry.
type CursorModel struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	DefaultOn     bool   `json:"defaultOn,omitempty"`
	IsChatOnly    bool   `json:"isChatOnly,omitempty"`
	SupportsAgent bool   `json:"supportsAgent,omitempty"`
	IsHidden      bool   `json:"isHidden,omitempty"`
}

// CursorCatalog is a live catalog lookup; Endpoint/Client are overridable in tests.
type CursorCatalog struct {
	Endpoint string
	Client   *http.Client
	// Headers builds the Cursor IDE header set for a connection. It is injected
	// by the adapter (upstream.BuildCursorHeaders) so management does not import
	// the wire package.
	Headers func(accessToken, machineID string) (map[string]string, error)
	Now     func() time.Time

	mu    sync.Mutex
	cache map[string]cursorCatalogEntry
}

type cursorCatalogEntry struct {
	expiresAt time.Time
	models    []CursorModel
}

// Models fetches the live catalog for one Cursor connection (nil on failure).
func (c *CursorCatalog) Models(ctx context.Context, conn *connection.Connection, forceRefresh bool) []CursorModel {
	if conn == nil || conn.AccessToken == "" || c.Headers == nil {
		return nil
	}
	machineID := ""
	if conn.Options != nil {
		if raw := conn.Options[connection.OAuthPSDOptionsKey]; raw != "" {
			var psd map[string]any
			if json.Unmarshal([]byte(raw), &psd) == nil {
				machineID, _ = psd["machineId"].(string)
			}
		}
	}
	if machineID == "" {
		return nil
	}
	key := conn.AccessToken + ":" + machineID
	now := time.Now()
	if c.Now != nil {
		now = c.Now()
	}
	if !forceRefresh {
		c.mu.Lock()
		if e, ok := c.cache[key]; ok && e.expiresAt.After(now) {
			out := e.models
			c.mu.Unlock()
			return out
		}
		c.mu.Unlock()
	}
	headers, err := c.Headers(conn.AccessToken, machineID)
	if err != nil {
		return nil
	}
	headers["accept"] = "application/proto"
	headers["content-type"] = "application/proto"
	delete(headers, "connect-accept-encoding")
	delete(headers, "connect-protocol-version")

	endpoint := c.Endpoint
	if endpoint == "" {
		endpoint = CursorModelsEndpoint
	}
	client := c.Client
	if client == nil {
		client = &http.Client{Timeout: cursorFetchTimeout}
	}
	reqCtx, cancel := context.WithTimeout(ctx, cursorFetchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, endpoint, bytes.NewReader(nil))
	if err != nil {
		return nil
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil
	}
	models := ParseCursorCatalog(raw)
	if len(models) == 0 {
		return nil
	}
	c.mu.Lock()
	if c.cache == nil {
		c.cache = map[string]cursorCatalogEntry{}
	}
	c.cache[key] = cursorCatalogEntry{expiresAt: now.Add(cursorModelCacheTTL), models: models}
	c.mu.Unlock()
	return models
}

// ParseCursorCatalog mirrors mergeCursorModelFlags: usable models (field 1)
// get the picker flags from the AvailableModels entries (field 2) attached.
func ParseCursorCatalog(payload []byte) []CursorModel {
	usable := parseCursorUsable(payload)
	if len(usable) == 0 {
		return nil
	}
	available := parseCursorAvailable(payload)
	if len(available) == 0 {
		return usable
	}
	flags := map[string]CursorModel{}
	for _, m := range available {
		flags[m.ID] = m
	}
	for i := range usable {
		if f, ok := flags[usable[i].ID]; ok {
			usable[i].DefaultOn = f.DefaultOn
			usable[i].IsChatOnly = f.IsChatOnly
			usable[i].SupportsAgent = f.SupportsAgent
			usable[i].IsHidden = f.IsHidden
		}
	}
	return usable
}

// cursorResolveAuto mirrors resolveAutoModelSelection.
func cursorResolveAuto(models []CursorModel) string {
	for _, m := range models {
		if m.SupportsAgent && !m.IsChatOnly && !m.IsHidden {
			if m.DefaultOn {
				return m.ID
			}
		}
	}
	for _, m := range models {
		if m.SupportsAgent && !m.IsChatOnly && !m.IsHidden {
			return m.ID
		}
	}
	return ""
}

// parseCursorUsable decodes GetUsableModelsResponse field 1 (agent.v1.ModelDetails).
func parseCursorUsable(payload []byte) []CursorModel {
	response := decodePB(payload)
	seen := map[string]bool{}
	out := []CursorModel{}
	for _, entry := range response[1] {
		if len(entry) == 0 {
			continue
		}
		detail := decodePB(entry)
		id := strings.TrimSpace(pbString(detail, 1))
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		name := strings.TrimSpace(firstNonEmptyStr(pbString(detail, 4), pbString(detail, 5), pbString(detail, 3), id))
		out = append(out, CursorModel{ID: id, Name: name})
	}
	return out
}

// parseCursorAvailable decodes AvailableModels (field 2).
func parseCursorAvailable(payload []byte) []CursorModel {
	response := decodePB(payload)
	seen := map[string]bool{}
	out := []CursorModel{}
	for _, entry := range response[2] {
		if len(entry) == 0 {
			continue
		}
		fields := decodePB(entry)
		id := strings.TrimSpace(pbString(fields, 1))
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		firstBool := func(n int) bool {
			v, ok := fields[n]
			return ok && len(v) > 0 && len(v[0]) > 0 && v[0][0] == 1
		}
		out = append(out, CursorModel{ID: id, DefaultOn: firstBool(2), IsChatOnly: firstBool(4),
			SupportsAgent: firstBool(5), IsHidden: firstBool(35)})
	}
	return out
}

// decodePB splits a protobuf message into field number → byte payloads (varint
// values are stored as a single byte 0/1 so booleans read naturally).
func decodePB(data []byte) map[int][][]byte {
	out := map[int][][]byte{}
	pos := 0
	for pos < len(data) {
		tag, next := readVarint(data, pos)
		if next == pos {
			break
		}
		field, wire := int(tag>>3), int(tag&7)
		pos = next
		switch wire {
		case 0:
			v, p2 := readVarint(data, pos)
			pos = p2
			if v == 1 {
				out[field] = append(out[field], []byte{1})
			} else {
				out[field] = append(out[field], []byte{0})
			}
		case 1:
			end := pos + 8
			if end > len(data) {
				end = len(data)
			}
			out[field] = append(out[field], data[pos:end])
			pos = end
		case 2:
			length, p2 := readVarint(data, pos)
			end := p2 + int(length)
			if end > len(data) {
				end = len(data)
			}
			out[field] = append(out[field], data[p2:end])
			pos = end
		case 5:
			end := pos + 4
			if end > len(data) {
				end = len(data)
			}
			out[field] = append(out[field], data[pos:end])
			pos = end
		default:
			return out
		}
	}
	return out
}

func readVarint(buf []byte, offset int) (uint32, int) {
	var result uint32
	var shift uint
	for offset < len(buf) {
		b := buf[offset]
		offset++
		result |= uint32(b&0x7f) << shift
		if b&0x80 == 0 {
			break
		}
		shift += 7
	}
	return result, offset
}

func pbString(fields map[int][][]byte, n int) string {
	v, ok := fields[n]
	if !ok || len(v) == 0 {
		return ""
	}
	return string(v[0])
}
