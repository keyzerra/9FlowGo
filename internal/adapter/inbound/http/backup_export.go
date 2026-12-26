package http

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/connection"
	"github.com/keyzerra/9FlowGo/internal/domain/proxypool"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// A backup file works in both applications: it has the shape of 9router's
// exportDb (lib/db/index.js), so 9router restores it, plus 9FlowGo's own
// tables under ownBackupKey, which 9router ignores and 9FlowGo restores
// from. A file that went through 9router has lost that part and is read like
// any other 9router backup.
const ownBackupKey = "9flow-go"

// oldBackupKey held them in files made before the program had its name.
const oldBackupKey = "routerGo"

// jsTime is how 9router writes times.
func jsTime(t time.Time) string {
	if t.IsZero() {
		t = time.Now()
	}
	return t.UTC().Format("2006-01-02T15:04:05.000Z")
}

// exportBackup builds the backup file. password is the one just checked, or
// empty when the caller used ADMIN_TOKEN.
func (s *Server) exportBackup(r *http.Request, password string) (map[string]any, error) {
	ctx := r.Context()
	own, err := s.Backup.Export(ctx)
	if err != nil {
		return nil, err
	}
	ids, err := s.providerIDs(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string]any{ownBackupKey: own}
	if out["settings"], err = s.exportSettings(r, password); err != nil {
		return nil, err
	}

	nodes := []any{}
	for id, n := range ids.byUIID {
		m := map[string]any{"id": id, "name": n.Name, "prefix": n.Prefix, "baseUrl": n.BaseURL,
			"createdAt": jsTime(n.CreatedAt), "updatedAt": jsTime(n.UpdatedAt)}
		switch {
		case strings.HasPrefix(id, catalog.EmbeddingNodePrefix):
			m["type"] = "custom-embedding"
		case n.Format == shared.FormatClaude:
			m["type"] = "anthropic-compatible"
		default:
			m["type"], m["apiType"] = "openai-compatible", "chat"
			if n.Format == shared.FormatOpenAIResponses {
				m["apiType"] = "responses"
			}
		}
		nodes = append(nodes, m)
	}
	out["providerNodes"] = nodes

	conns, err := s.Connections.List(ctx)
	if err != nil {
		return nil, err
	}
	list := []any{}
	for _, c := range conns {
		list = append(list, exportConnection(c, ids))
	}
	out["providerConnections"] = list

	pools := []any{}
	if s.ProxyPools != nil {
		ps, err := s.ProxyPools.List(ctx)
		if err != nil {
			return nil, err
		}
		for _, p := range ps {
			typ := p.Type
			if typ == proxypool.TypeRelay { // the same protocol under a name 9router knows
				typ = proxypool.TypeVercel
			}
			m := map[string]any{"id": p.ID, "name": p.Name, "proxyUrl": p.ProxyURL, "noProxy": p.NoProxy, "type": typ,
				"isActive": p.Active, "strictProxy": p.Strict, "testStatus": p.TestStatus, "lastError": nullStr(p.LastError), "lastTestedAt": nil,
				"createdAt": jsTime(p.CreatedAt), "updatedAt": jsTime(p.UpdatedAt)}
			if p.LastTestedAt != nil {
				m["lastTestedAt"] = jsTime(*p.LastTestedAt)
			}
			pools = append(pools, m)
		}
	}
	out["proxyPools"] = pools

	keys := []any{}
	if s.Keys != nil {
		ks, err := s.Keys.List(ctx)
		if err != nil {
			return nil, err
		}
		for _, k := range ks {
			allow := k.Allow
			if allow == nil || !k.Restricted {
				allow = []string{}
			}
			m := map[string]any{"id": k.ID, "key": k.Key, "name": k.Name, "note": nullStr(k.Note), "machineId": k.MachineID,
				"isActive": k.Active, "createdAt": jsTime(k.CreatedAt), "access": map[string]any{"restricted": k.Restricted, "allow": allow}}
			if k.ExpiresAt != nil {
				m["expiresAt"] = jsTime(*k.ExpiresAt)
			}
			keys = append(keys, m)
		}
	}
	out["apiKeys"] = keys

	combos := []any{}
	if s.Combos != nil {
		cs, err := s.Combos.List(ctx)
		if err != nil {
			return nil, err
		}
		for _, c := range cs {
			m := compatCombo(c)
			delete(m, "strategy") // in settings.comboStrategies
			delete(m, "config")
			m["createdAt"], m["updatedAt"] = jsTime(c.CreatedAt), jsTime(c.UpdatedAt)
			combos = append(combos, m)
		}
	}
	out["combos"] = combos

	aliases := map[string]string{}
	if s.Aliases != nil {
		as, err := s.Aliases.List(ctx)
		if err != nil {
			return nil, err
		}
		for a, target := range as {
			if p, m, ok := strings.Cut(target, "/"); ok { // aliases name a custom node by its id
				target = ids.uiProvider(p) + "/" + m
			}
			aliases[a] = target
		}
	}
	out["modelAliases"] = aliases

	custom := []catalog.CustomModel{}
	if s.ModelAdmin != nil && s.ModelAdmin.Prefs != nil {
		if custom, err = s.ModelAdmin.Prefs.CustomModels(ctx); err != nil {
			return nil, err
		}
		for i := range custom {
			custom[i].Provider = ids.uiProvider(custom[i].Provider)
		}
	}
	out["customModels"] = append([]catalog.CustomModel{}, custom...)

	prices := map[string]map[string]any{}
	if s.Usage != nil && s.Usage.Pricing != nil {
		ps, err := s.Usage.Pricing.List(ctx)
		if err != nil {
			return nil, err
		}
		for ref, p := range ps {
			provider, model, _ := strings.Cut(ref, "/")
			provider = ids.uiProvider(provider)
			if prices[provider] == nil {
				prices[provider] = map[string]any{}
			}
			prices[provider][model] = map[string]any{"input": p.Input, "output": p.Output, "cached": p.CacheRead,
				"cache_creation": p.CacheWrite, "reasoning": p.Reasoning}
		}
	}
	out["pricing"] = prices

	mitm := map[string]any{}
	tables, _ := own["tables"].(map[string]any)
	rows, _ := tables["mitm_aliases"].([]map[string]any)
	for _, row := range rows {
		tool, _ := row["tool"].(string)
		if raw, _ := row["mappings"].(string); tool != "" && json.Valid([]byte(raw)) {
			mitm[tool] = json.RawMessage(raw)
		}
	}
	out["mitmAlias"] = mitm
	return out, nil
}

// exportSettings is the settings row as 9router stores it, login included.
func (s *Server) exportSettings(r *http.Request, password string) (map[string]any, error) {
	st, err := s.Settings.Get(r.Context())
	if err != nil {
		return nil, err
	}
	out, err := s.settingsResponse(r, st)
	if err != nil {
		return nil, err
	}
	for k := range readOnlySettings { // computed, or about this machine
		delete(out, k)
	}
	delete(out, "mitmCertInstalled")
	if s.Auth != nil {
		hash, secret, err := s.Auth.ExportSecrets(r.Context(), password)
		if err != nil {
			return nil, err
		}
		if hash != "" {
			out["password"] = hash
		}
		out["oidcClientSecret"] = secret
	}
	return out, nil
}

// exportConnection is a connection with its credentials, as 9router stores it.
func exportConnection(c *connection.Connection, ids providerIDs) map[string]any {
	m := renderConnection(c, ids, true)
	m["createdAt"], m["updatedAt"] = jsTime(c.CreatedAt), jsTime(c.UpdatedAt)
	for k, v := range map[string]string{"apiKey": c.APIKey, "accessToken": c.AccessToken, "refreshToken": c.RefreshToken} {
		if v != "" {
			m[k] = v
		}
	}
	if c.ExpiresAt != nil {
		m["expiresAt"] = jsTime(*c.ExpiresAt)
	}
	psd, _ := m["providerSpecificData"].(map[string]any)
	stored := psdBlob(c)
	for _, k := range []string{"projectId", "idToken"} { // kept beside it by 9router
		if v, _ := stored[k].(string); v != "" {
			m[k] = v
		}
	}
	for k, v := range psd { // options are text here; 9router tests them as booleans
		switch v {
		case "true":
			psd[k] = true
		case "false":
			psd[k] = false
		}
	}
	return m
}

// ownBackup is the 9FlowGo part of a backup file, if it has one.
func ownBackup(payload map[string]any) (map[string]any, bool) {
	for _, key := range []string{ownBackupKey, oldBackupKey} {
		if payload[key] != nil {
			own, _ := payload[key].(map[string]any)
			return own, true
		}
	}
	return nil, false
}
