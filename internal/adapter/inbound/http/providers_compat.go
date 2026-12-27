package http

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/keyzerra/9FlowGo/internal/application/autoping"
	"github.com/keyzerra/9FlowGo/internal/application/management"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/connection"
	"github.com/keyzerra/9FlowGo/internal/domain/proxypool"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// Provider connections in the shape of 9router src/app/api/providers (route.js
// and [id]/route.js), for the original dashboard (web-ui/).
//
// Differences from 9FlowGo's own model, bridged here:
//   - 9router names a custom node's provider by the node id
//     ("openai-compatible-chat-<id>"); 9FlowGo by the node prefix.
//   - 9router keeps free-form providerSpecificData; 9FlowGo keeps the options
//     a provider declares as flat strings and everything else in the
//     connection.OAuthPSDOptionsKey JSON blob (what the executors read).
//   - Model cooldowns are flat "modelLock_<model>" fields in 9router.

// psdSecrets never leave the server (9router providerConnectionResponse.js).
var psdSecrets = map[string]bool{"sessionToken": true, "opendesignControlKey": true, "dpopJwk": true}

// nodeDerivedPSD are filled from the node, not stored per connection.
var nodeDerivedPSD = map[string]bool{"prefix": true, "apiType": true, "baseUrl": true, "nodeName": true}

// psdExtras are top-level 9router connection fields 9FlowGo has no column
// for; they are kept in the provider-specific data blob.
var psdExtras = []string{"defaultModel", "globalPriority"}

// providerIDs translates between 9router provider ids and 9FlowGo's.
type providerIDs struct {
	toGo   map[string]string // compat node id → prefix
	toUI   map[string]string // prefix → compat node id
	byUIID map[string]catalog.ProviderNode
}

func (s *Server) providerIDs(ctx context.Context) (providerIDs, error) {
	ids := providerIDs{toGo: map[string]string{}, toUI: map[string]string{}, byUIID: map[string]catalog.ProviderNode{}}
	if s.Nodes == nil {
		return ids, nil
	}
	nodes, err := s.Nodes.List(ctx)
	if err != nil {
		return ids, err
	}
	for _, n := range nodes {
		id := n.ID
		ids.toGo[id], ids.toUI[n.Prefix], ids.byUIID[id] = n.Prefix, id, n
	}
	return ids, nil
}

func (ids providerIDs) goProvider(uiID string) (string, error) {
	if !catalog.IsNodeID(uiID) {
		return uiID, nil
	}
	if p, ok := ids.toGo[uiID]; ok {
		return p, nil
	}
	return "", errors.Join(shared.ErrNotFound, errors.New("provider node not found"))
}

// providerParam reads a {id} path value that names a provider, accepting a
// 9router node id for a custom node.
func (s *Server) providerParam(r *http.Request) (string, error) {
	return s.goProviderID(r.Context(), r.PathValue("id"))
}

// goProviderID is goProvider for a request that names one provider.
func (s *Server) goProviderID(ctx context.Context, id string) (string, error) {
	id = strings.TrimSpace(id)
	if !catalog.IsNodeID(id) {
		return id, nil
	}
	ids, err := s.providerIDs(ctx)
	if err != nil {
		return "", err
	}
	return ids.goProvider(id)
}

func (ids providerIDs) uiProvider(goID string) string {
	if id, ok := ids.toUI[goID]; ok {
		return id
	}
	return goID
}

func psdBlob(c *connection.Connection) map[string]any {
	out := map[string]any{}
	if c.Options != nil {
		if raw := c.Options[connection.OAuthPSDOptionsKey]; raw != "" {
			_ = json.Unmarshal([]byte(raw), &out)
		}
	}
	return out
}

func sensitiveOption(k string) bool {
	lk := strings.ToLower(k)
	return strings.Contains(lk, "token") || strings.Contains(lk, "secret") || strings.Contains(lk, "key") ||
		strings.Contains(lk, "password") || strings.Contains(lk, "cookie")
}

// compatConnection renders a connection like 9router's
// toProviderConnectionResponse (secrets removed).
func compatConnection(c *connection.Connection, ids providerIDs) map[string]any {
	return renderConnection(c, ids, false)
}

// renderConnection leaves the secrets in the provider-specific data when reveal
// is set (for a backup).
func renderConnection(c *connection.Connection, ids providerIDs, reveal bool) map[string]any {
	m := map[string]any{
		"id": c.ID, "provider": ids.uiProvider(c.Provider), "authType": string(c.AuthType), "name": c.Name,
		"priority": c.Priority, "isActive": c.Active, "testStatus": string(c.Status),
		"backoffLevel": c.BackoffLevel, "consecutiveUseCount": c.ConsecutiveUseCount,
		"createdAt": c.CreatedAt, "updatedAt": c.UpdatedAt,
	}
	if c.LastError != "" {
		m["lastError"] = c.LastError
		// No separate time is kept; a success clears the error, so the last
		// save is when it was recorded (or the account edited since).
		m["lastErrorAt"] = c.UpdatedAt
	}
	if c.LastErrorStatus != 0 {
		m["errorCode"] = c.LastErrorStatus
	}
	if c.ExpiresAt != nil {
		m["expiresAt"] = c.ExpiresAt
	}
	if c.LastUsedAt != nil {
		m["lastUsedAt"] = c.LastUsedAt
	}
	for model, until := range c.Locks {
		m["modelLock_"+model] = until
	}
	if c.Options["email"] == "" {
		m["email"] = nil
	}
	// The connection form always reads these.
	psd := map[string]any{"connectionProxyEnabled": false, "connectionProxyUrl": "", "connectionNoProxy": ""}
	for k, v := range psdBlob(c) {
		if psdSecrets[k] && !reveal {
			continue
		}
		if slices.Contains(psdExtras, k) {
			m[k] = v
			continue
		}
		psd[k] = v
	}
	for k, v := range c.Options {
		switch {
		case k == connection.OAuthPSDOptionsKey || k == autoping.StateOption:
		case k == "email" || k == "displayName":
			m[k] = v
		case psdSecrets[k] && !reveal:
		case k == "accessKeyId": // an id, not a secret; the edit form sends it back
			psd[k] = v
		case sensitiveOption(k) && !reveal:
			psd[k] = connection.Mask(v)
		default:
			psd[k] = v
		}
	}
	for web, goName := range webOptions[c.Provider] {
		if v, ok := psd[goName]; ok {
			psd[web] = v
			delete(psd, goName)
		}
	}
	if n, ok := ids.byUIID[ids.uiProvider(c.Provider)]; ok {
		psd["prefix"], psd["baseUrl"], psd["nodeName"] = n.Prefix, n.BaseURL, n.Name
		if n.Format == shared.FormatOpenAIResponses {
			psd["apiType"] = "responses"
		} else if n.Format == shared.FormatOpenAI {
			psd["apiType"] = "chat"
		}
	}
	m["providerSpecificData"] = psd
	return m
}

func optionString(v any) (string, bool) {
	switch t := v.(type) {
	case nil:
		return "", true
	case string:
		return t, true
	case bool:
		return strconv.FormatBool(t), true
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64), true
	}
	return "", false
}

// webOptions are connection options the dashboard names differently.
var webOptions = map[string]map[string]string{
	"azure":          {"azureEndpoint": "endpoint"},
	"vertex":         {"projectId": "project"},
	"vertex-partner": {"projectId": "project"},
}

// connectionOptions merges 9router providerSpecificData (and the top-level
// extras) into 9FlowGo options. existing is the connection's current options
// (nil on create).
func connectionOptions(p catalog.Provider, existing map[string]string, psd map[string]any, extras map[string]any) (map[string]string, error) {
	out := map[string]string{}
	for k, v := range existing {
		out[k] = v
	}
	blob := map[string]any{}
	if raw := out[connection.OAuthPSDOptionsKey]; raw != "" {
		_ = json.Unmarshal([]byte(raw), &blob)
	}
	declared := map[string]bool{proxypool.OptionKey: true}
	for _, k := range p.Options {
		declared[k] = true
	}
	for k, v := range psd {
		if goName := webOptions[p.ID][k]; goName != "" {
			k = goName
		}
		switch {
		case p.Custom && nodeDerivedPSD[k]:
			continue // comes from the node
		case declared[k]:
			// Forms send back what they were shown, and leave a saved session
			// token blank: neither is a new value.
			if sv, ok := v.(string); ok && sensitiveOption(k) && existing[k] != "" &&
				(sv == connection.Mask(existing[k]) || sv == "" && psdSecrets[k]) {
				continue
			}
			sv, ok := optionString(v)
			if !ok {
				return nil, errors.Join(shared.ErrInvalid, errors.New("option "+k+" must be a string"))
			}
			if k == proxypool.OptionKey && sv == proxypool.None {
				sv = ""
			}
			if sv == "" {
				delete(out, k)
			} else {
				out[k] = sv
			}
		case v == nil:
			delete(blob, k)
		default:
			blob[k] = v
		}
	}
	for k, v := range extras {
		if v == nil {
			delete(blob, k)
		} else {
			blob[k] = v
		}
	}
	if len(blob) > 0 {
		b, err := json.Marshal(blob)
		if err != nil {
			return nil, err
		}
		out[connection.OAuthPSDOptionsKey] = string(b)
	} else {
		delete(out, connection.OAuthPSDOptionsKey)
	}
	return out, nil
}

// LegacyOptions converts the stored fields of a 9router connection for the
// importer.
func LegacyOptions(p catalog.Provider, data map[string]any) (options map[string]string, notes []string) {
	stored, _ := data["providerSpecificData"].(map[string]any)
	psd := maps.Clone(stored)
	// Signed-in accounts keep these beside the provider-specific data.
	for _, k := range []string{"projectId", "idToken"} {
		if v, _ := data[k].(string); v != "" && psd[k] == nil {
			if psd == nil {
				psd = map[string]any{}
			}
			psd[k] = v
		}
	}
	extras := map[string]any{}
	for _, k := range psdExtras {
		if v, ok := data[k]; ok {
			extras[k] = v
		}
	}
	options, err := connectionOptions(p, nil, psd, extras)
	if err != nil {
		return nil, append(notes, "its provider settings were not imported: "+err.Error())
	}
	return options, notes
}

var errOwnProxy = errors.New("Connection proxy URL is required when connection proxy is enabled")

func bodyError(err error) string {
	if errors.Is(err, errOwnProxy) {
		return errOwnProxy.Error()
	}
	return "Invalid JSON body"
}

// connectionBody is the 9router create/update body.
type connectionBody struct {
	ID                   string         `json:"id"`
	Provider             string         `json:"provider"`
	APIKey               string         `json:"apiKey"`
	Name                 *string        `json:"name"`
	DisplayName          string         `json:"displayName"`
	Priority             *int           `json:"priority"`
	IsActive             *bool          `json:"isActive"`
	TestStatus           *string        `json:"testStatus"`
	ProviderSpecificData map[string]any `json:"providerSpecificData"`
	ProxyPoolID          *string        `json:"proxyPoolId"`
	AllowOverwrite       bool           `json:"allowOverwrite"`
	Overwrite            bool           `json:"overwrite"`
	extras               map[string]any
}

func decodeConnectionBody(r *http.Request) (connectionBody, error) {
	var raw map[string]json.RawMessage
	var b connectionBody
	if err := decode(r, &raw); err != nil {
		return b, err
	}
	all, _ := json.Marshal(raw)
	if err := json.Unmarshal(all, &b); err != nil {
		return b, errors.Join(shared.ErrInvalid, err)
	}
	b.extras = map[string]any{}
	for _, k := range psdExtras {
		if v, ok := raw[k]; ok {
			var x any
			_ = json.Unmarshal(v, &x)
			b.extras[k] = x
		}
	}
	if b.ProviderSpecificData == nil {
		b.ProviderSpecificData = map[string]any{}
	}
	// A proxy of the connection's own (from before there were pools) is saved
	// with the provider-specific data.
	if raw["connectionProxyEnabled"] != nil || raw["connectionProxyUrl"] != nil || raw["connectionNoProxy"] != nil {
		text := func(k string) (s string) {
			_ = json.Unmarshal(raw[k], &s)
			return strings.TrimSpace(s)
		}
		on, u := string(raw["connectionProxyEnabled"]) == "true", text("connectionProxyUrl")
		if on && u == "" {
			return b, errOwnProxy
		}
		b.ProviderSpecificData["connectionProxyEnabled"] = on
		b.ProviderSpecificData["connectionProxyUrl"] = u
		b.ProviderSpecificData["connectionNoProxy"] = text("connectionNoProxy")
	}
	if b.ProxyPoolID != nil {
		b.ProviderSpecificData[proxypool.OptionKey] = *b.ProxyPoolID
	} else if _, ok := raw["proxyPoolId"]; ok { // null: no pool
		b.ProviderSpecificData[proxypool.OptionKey] = nil
	}
	return b, nil
}

func (s *Server) registerProvidersCompat(mux *http.ServeMux) {
	list := func(w http.ResponseWriter, r *http.Request) ([]*connection.Connection, providerIDs, bool) {
		cs, err := s.Connections.List(r.Context())
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "Failed to fetch providers"})
			return nil, providerIDs{}, false
		}
		ids, err := s.providerIDs(r.Context())
		if err != nil {
			writeDomainError(w, err)
			return nil, ids, false
		}
		return cs, ids, true
	}

	mux.HandleFunc("GET /api/providers", func(w http.ResponseWriter, r *http.Request) {
		cs, ids, ok := list(w, r)
		if !ok {
			return
		}
		out := make([]map[string]any, 0, len(cs))
		for _, c := range cs {
			m := compatConnection(c, ids)
			if n, ok := ids.byUIID[m["provider"].(string)]; ok && c.Name == "" {
				m["name"] = n.Name
			}
			out = append(out, m)
		}
		resp := map[string]any{"connections": out}
		if r.URL.Query().Get("include") == "models" {
			live, err := s.Models.AccountCatalogs(r.Context())
			if err != nil {
				writeDomainError(w, err)
				return
			}
			for id, models := range live {
				s.describeModels(id, models)
			}
			resp["liveModels"] = live
		}
		writeJSON(w, http.StatusOK, resp)
	})

	mux.HandleFunc("GET /api/providers/{id}", func(w http.ResponseWriter, r *http.Request) {
		c, err := s.Connections.Repo.Get(r.Context(), r.PathValue("id"))
		if err != nil {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "Connection not found"})
			return
		}
		ids, err := s.providerIDs(r.Context())
		if err != nil {
			writeDomainError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"connection": compatConnection(c, ids)})
	})

	mux.HandleFunc("POST /api/providers", func(w http.ResponseWriter, r *http.Request) {
		b, err := decodeConnectionBody(r)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": bodyError(err)})
			return
		}
		ids, err := s.providerIDs(r.Context())
		if err != nil {
			writeDomainError(w, err)
			return
		}
		goProvider, err := ids.goProvider(strings.TrimSpace(b.Provider))
		if err != nil {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "Provider node not found"})
			return
		}
		if b.APIKey == "" {
			if p, ok, _ := s.Connections.Resolver.Provider(r.Context(), goProvider); ok && !p.NoAuth && !p.Custom && len(b.ProviderSpecificData) == 0 {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": "API Key is required"})
				return
			}
		}
		p, found, err := s.Connections.Resolver.Provider(r.Context(), goProvider)
		if err != nil {
			writeDomainError(w, err)
			return
		}
		if !found || goProvider == "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Invalid provider"})
			return
		}
		name := strings.TrimSpace(b.DisplayName)
		if b.Name != nil && strings.TrimSpace(*b.Name) != "" {
			name = strings.TrimSpace(*b.Name)
		}
		if name == "" {
			name = p.Name
		}
		authType := connection.AuthAPIKey
		if strings.HasSuffix(p.ID, "-web") { // 9router WEB_COOKIE_PROVIDERS (registry category webCookie)
			authType = connection.AuthCookie
		}
		opts, err := connectionOptions(p, nil, b.ProviderSpecificData, b.extras)
		if err != nil {
			writeDomainError(w, err)
			return
		}
		all, err := s.Connections.List(r.Context())
		if err != nil {
			writeDomainError(w, err)
			return
		}
		// 9router #4311: a name collision on an API-key connection is refused
		// unless the caller means to replace it.
		var existing *connection.Connection
		for _, c := range all {
			if c.ID == b.ID || (c.Provider == goProvider && c.AuthType == authType && c.Name == name) {
				existing = c
				break
			}
		}
		if existing != nil {
			if b.ID == "" && !b.AllowOverwrite && !b.Overwrite {
				writeJSON(w, http.StatusConflict, map[string]any{
					"error": "A connection named \"" + existing.Name + "\" already exists for provider \"" + b.Provider +
						"\". Pass allowOverwrite: true to replace it.",
					"code": "PROVIDER_NAME_CONFLICT", "existingId": existing.ID, "existingName": existing.Name,
				})
				return
			}
			up := management.UpdateConnectionInput{Name: &name, Options: mergeOptions(existing.Options, opts)}
			if strings.TrimSpace(b.APIKey) != "" {
				up.APIKey = &b.APIKey
			}
			c, err := s.Connections.Update(r.Context(), existing.ID, up)
			if err != nil {
				writeDomainError(w, err)
				return
			}
			writeJSON(w, http.StatusCreated, map[string]any{"connection": compatConnection(c, ids)})
			return
		}
		priority := 1
		if b.Priority != nil && *b.Priority > 0 {
			priority = *b.Priority
		}
		status := connection.StatusUnknown // until the dashboard's check passed
		if b.TestStatus != nil && *b.TestStatus == "active" {
			status = connection.StatusActive
		}
		c, err := s.Connections.Create(r.Context(), management.CreateConnectionInput{
			Status:   status,
			Provider: goProvider, Name: name, APIKey: b.APIKey, Priority: priority, Options: opts, AuthType: authType,
		})
		if err != nil {
			writeDomainError(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{"connection": compatConnection(c, ids)})
	})

	mux.HandleFunc("PUT /api/providers/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		existing, err := s.Connections.Repo.Get(r.Context(), id)
		if err != nil {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "Connection not found"})
			return
		}
		b, err := decodeConnectionBody(r)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": bodyError(err)})
			return
		}
		p, found, err := s.Connections.Resolver.Provider(r.Context(), existing.Provider)
		if err != nil || !found {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Invalid provider"})
			return
		}
		up := management.UpdateConnectionInput{Name: b.Name, Active: b.IsActive}
		if b.Priority != nil && *b.Priority > 0 {
			up.Priority = b.Priority
		}
		if b.APIKey != "" && existing.AuthType == connection.AuthAPIKey {
			up.APIKey = &b.APIKey
		}
		if len(b.ProviderSpecificData) > 0 || len(b.extras) > 0 {
			if up.Options, err = connectionOptions(p, existing.Options, b.ProviderSpecificData, b.extras); err != nil {
				writeDomainError(w, err)
				return
			}
		}
		c, err := s.Connections.Update(r.Context(), id, up)
		if err != nil {
			writeDomainError(w, err)
			return
		}
		// 9router: marking a connection active clears its cooldowns.
		if b.TestStatus != nil && *b.TestStatus == "active" {
			if c, err = s.Connections.ResetLocks(r.Context(), id); err != nil {
				writeDomainError(w, err)
				return
			}
		}
		ids, err := s.providerIDs(r.Context())
		if err != nil {
			writeDomainError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"connection": compatConnection(c, ids)})
	})

	mux.HandleFunc("DELETE /api/providers/{id}", func(w http.ResponseWriter, r *http.Request) {
		if err := s.Connections.Delete(r.Context(), r.PathValue("id")); err != nil {
			if errors.Is(err, shared.ErrNotFound) {
				writeJSON(w, http.StatusNotFound, map[string]any{"error": "Connection not found"})
				return
			}
			writeDomainError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"message": "Connection deleted successfully"})
	})
}

// mergeOptions overlays b on a (an overwrite keeps credentials-importer data).
func mergeOptions(a, b map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range a {
		out[k] = v
	}
	for k, v := range b {
		out[k] = v
	}
	return out
}
