// Package legacy9router reads a 9router SQLite database (~/.9router/db/data.sqlite)
// and maps it to the 9FlowGo domain model. It never writes to the old database.
package legacy9router

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/migration"
	"github.com/keyzerra/9FlowGo/internal/domain/access"
	"github.com/keyzerra/9FlowGo/internal/domain/auth"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/combo"
	"github.com/keyzerra/9FlowGo/internal/domain/connection"
	"github.com/keyzerra/9FlowGo/internal/domain/proxypool"
	"github.com/keyzerra/9FlowGo/internal/domain/routing"
	"github.com/keyzerra/9FlowGo/internal/domain/settings"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
	"github.com/keyzerra/9FlowGo/internal/domain/usage"

	_ "modernc.org/sqlite"
)

// Reader implements migration.LegacySource.
type Reader struct {
	Path string
	// KnownProvider reports whether a provider id exists in the new catalog;
	// unknown providers are still imported but reported as warnings.
	KnownProvider func(id string) bool
	// Options turns a connection's stored fields (providerSpecificData and the
	// top-level extras) into 9FlowGo options; notes say what was left out.
	Options func(provider string, custom bool, data map[string]any) (options map[string]string, notes []string)
}

var _ migration.LegacySource = (*Reader)(nil)

func (r *Reader) Read(ctx context.Context) (*migration.LegacySnapshot, error) {
	q := url.Values{}
	q.Set("mode", "ro")
	q.Add("_pragma", "busy_timeout(5000)")
	db, err := sql.Open("sqlite", "file:"+r.Path+"?"+q.Encode())
	if err != nil {
		return nil, err
	}
	defer db.Close()
	if err := db.PingContext(ctx); err != nil {
		return nil, fmt.Errorf("open 9router db: %w", err)
	}

	snap := &migration.LegacySnapshot{Aliases: map[string]string{}, MITMAliases: map[string]json.RawMessage{}, Pricing: map[catalog.ModelRef]usage.Pricing{}, Disabled: map[string][]string{}}
	warn := func(format string, a ...any) { snap.Warnings = append(snap.Warnings, fmt.Sprintf(format, a...)) }

	// ---- settings ----
	var comboCfg map[string]legacyComboCfg
	var data string
	if err := db.QueryRowContext(ctx, `SELECT data FROM settings WHERE id = 1`).Scan(&data); err == nil {
		s := settings.Default()
		_ = json.Unmarshal([]byte(data), &s) // JSON field names match 9router
		var extra struct {
			ComboStrategies map[string]legacyComboCfg `json:"comboStrategies"`
		}
		_ = json.Unmarshal([]byte(data), &extra)
		comboCfg = extra.ComboStrategies
		// Strategies 9FlowGo does not support fall back to defaults.
		if s.ComboStrategy != routing.ComboFallback && s.ComboStrategy != routing.ComboRoundRobin {
			warn("global comboStrategy %q not supported globally, using fallback", s.ComboStrategy)
			s.ComboStrategy = routing.ComboFallback
		}
		snap.Settings = &s
		snap.Auth = readLogin([]byte(data), &s)
	}

	// ---- provider nodes (old id → prefix, because 9FlowGo keys nodes by prefix) ----
	nodePrefix := map[string]string{}
	rows, err := db.QueryContext(ctx, `SELECT id, COALESCE(type,''), COALESCE(name,''), data FROM providerNodes`)
	if err != nil {
		return nil, fmt.Errorf("read providerNodes: %w", err)
	}
	for rows.Next() {
		var id, typ, name, d string
		if err := rows.Scan(&id, &typ, &name, &d); err != nil {
			rows.Close()
			return nil, err
		}
		var nd struct {
			Prefix  string `json:"prefix"`
			APIType string `json:"apiType"`
			BaseURL string `json:"baseUrl"`
		}
		_ = json.Unmarshal([]byte(d), &nd)
		format := shared.FormatOpenAI
		switch {
		case typ == "anthropic-compatible":
			format = shared.FormatClaude
		case typ == "openai-compatible" && nd.APIType == "responses":
			format = shared.FormatOpenAIResponses
		case typ == "custom-embedding": // the embeddings API is OpenAI's
		case typ != "openai-compatible":
			warn("provider node %s (%s): type %q not supported, skipped", name, nd.Prefix, typ)
			continue
		}
		n, err := catalog.NewProviderNode(id, nd.Prefix, name, format, nd.BaseURL)
		if err != nil {
			warn("provider node %s: %v", nd.Prefix, err)
			continue
		}
		nodePrefix[id] = n.Prefix
		snap.Nodes = append(snap.Nodes, n)
	}
	rows.Close()
	if snap.Settings != nil {
		rekey(snap.Settings.ProviderStrategies, nodePrefix)
		rekey(snap.Settings.ProviderOverrides, nodePrefix)
		rekey(snap.Settings.ProviderThinking, nodePrefix)
	}

	// ---- proxy pools (connections and provider strategies name them by id) ----
	if err := readPools(ctx, db, snap, warn); err != nil {
		return nil, err
	}
	pools := map[string]bool{}
	for _, p := range snap.Pools {
		pools[p.ID] = true
	}

	// ---- connections ----
	rows, err = db.QueryContext(ctx, `SELECT id, provider, authType, COALESCE(name,''), COALESCE(email,''),
	  COALESCE(priority, 1), COALESCE(isActive, 1), data, createdAt, updatedAt FROM providerConnections`)
	if err != nil {
		return nil, fmt.Errorf("read providerConnections: %w", err)
	}
	unknown := map[string]int{}
	for rows.Next() {
		var c connection.Connection
		var authType, email, d, created, updated string
		var active int
		if err := rows.Scan(&c.ID, &c.Provider, &authType, &c.Name, &email, &c.Priority, &active, &d, &created, &updated); err != nil {
			rows.Close()
			return nil, err
		}
		var extra struct {
			DisplayName  string `json:"displayName"`
			APIKey       string `json:"apiKey"`
			AccessToken  string `json:"accessToken"`
			RefreshToken string `json:"refreshToken"`
			ExpiresAt    string `json:"expiresAt"`
		}
		_ = json.Unmarshal([]byte(d), &extra)
		p, custom := nodePrefix[c.Provider]
		if custom {
			c.Provider = p
		} else if r.KnownProvider != nil && !r.KnownProvider(c.Provider) {
			unknown[c.Provider]++
		}
		if c.Name == "" {
			c.Name = firstNonEmpty(extra.DisplayName, email)
		}
		if r.Options != nil {
			fields := map[string]any{}
			_ = json.Unmarshal([]byte(d), &fields)
			var notes []string
			c.Options, notes = r.Options(c.Provider, custom, fields)
			for _, n := range notes {
				warn("connection %s (%s): %s", c.Name, c.Provider, n)
			}
			if id := c.Options[proxypool.OptionKey]; id != "" && !pools[id] {
				delete(c.Options, proxypool.OptionKey)
				warn("connection %s (%s): its proxy pool no longer exists; choose one again", c.Name, c.Provider)
			}
		}
		c.Active = active == 1
		c.APIKey, c.AccessToken, c.RefreshToken = extra.APIKey, extra.AccessToken, extra.RefreshToken
		c.AuthType = connection.AuthAPIKey
		if authType != "apikey" || (c.APIKey == "" && c.AccessToken != "") {
			c.AuthType = connection.AuthOAuth
		}
		if authType == string(connection.AuthLease) {
			c.AuthType = connection.AuthLease
		}
		if t, err := time.Parse(time.RFC3339, extra.ExpiresAt); err == nil {
			c.ExpiresAt = &t
		}
		if c.Priority <= 0 {
			c.Priority = 1
		}
		c.Status, c.Locks = connection.StatusActive, map[string]time.Time{}
		c.CreatedAt, c.UpdatedAt = parseTime(created), parseTime(updated)
		snap.Connections = append(snap.Connections, &c)
	}
	rows.Close()
	for p, n := range unknown {
		warn("%d connection(s) for provider %q imported, but 9FlowGo has no executor for it yet", n, p)
	}

	// ---- combos ----
	// kind exists on newer 9router databases only.
	rows, err = db.QueryContext(ctx, `SELECT id, name, models, createdAt, updatedAt, COALESCE(kind, '') FROM combos`)
	if err != nil {
		rows, err = db.QueryContext(ctx, `SELECT id, name, models, createdAt, updatedAt, '' FROM combos`)
	}
	if err != nil {
		return nil, fmt.Errorf("read combos: %w", err)
	}
	for rows.Next() {
		var id, name, models, created, updated, kind string
		if err := rows.Scan(&id, &name, &models, &created, &updated, &kind); err != nil {
			rows.Close()
			return nil, err
		}
		var ms []string
		_ = json.Unmarshal([]byte(models), &ms)
		cfg := comboCfg[name]
		strategy := routing.ComboStrategy(cfg.FallbackStrategy)
		if !combo.Kinds[kind] {
			warn("combo %s: unknown kind %q, importing as a chat combo", name, kind)
			kind = ""
		}
		c, err := combo.NewWithKind(id, name, kind, ms, "", parseTime(created))
		if err != nil {
			warn("combo %s: %v", name, err)
			continue
		}
		if err := c.Configure(strategy, combo.Config{RouterModel: cfg.RouterModel, JudgeModel: cfg.JudgeModel,
			SmartPolicy: cfg.SmartPolicy, ConfidenceThreshold: cfg.ConfidenceThreshold, SessionSticky: cfg.SessionSticky,
			MinPanel: cfg.FusionTuning.MinPanel, StragglerGraceMs: cfg.FusionTuning.StragglerGraceMs, PanelHardTimeoutMs: cfg.FusionTuning.PanelHardTimeoutMs}, parseTime(updated)); err != nil {
			warn("combo %s: strategy %q not supported, using fallback", name, strategy)
		}
		snap.Combos = append(snap.Combos, c)
	}
	rows.Close()

	// ---- kv: aliases, pricing, custom and disabled models ----
	rows, err = db.QueryContext(ctx, `SELECT scope, key, value FROM kv WHERE scope IN ('modelAliases', 'mitmAlias', 'pricing', 'customModels', 'disabledModels')`)
	if err != nil {
		return nil, fmt.Errorf("read kv: %w", err)
	}
	for rows.Next() {
		var scope, key, value string
		if err := rows.Scan(&scope, &key, &value); err != nil {
			rows.Close()
			return nil, err
		}
		// provider maps a stored provider name; ok is false for a node that is gone.
		provider := func(name string) (string, bool) {
			if prefix, ok := nodePrefix[name]; ok {
				return prefix, true
			}
			return name, name != "" && !catalog.IsNodeID(name)
		}
		switch scope {
		case "customModels":
			var m catalog.CustomModel
			if json.Unmarshal([]byte(value), &m) != nil || strings.TrimSpace(m.ID) == "" {
				warn("custom model %s: unreadable, skipped", key)
				continue
			}
			var ok bool
			if m.Provider, ok = provider(m.Provider); !ok {
				warn("custom model %s: its provider no longer exists, skipped", m.ID)
				continue
			}
			if m.Type == "" {
				m.Type = "llm"
			}
			snap.Custom = append(snap.Custom, m)
		case "disabledModels":
			var ids []string
			name, ok := provider(key)
			if json.Unmarshal([]byte(value), &ids) == nil && ok && len(ids) > 0 {
				snap.Disabled[name] = append(snap.Disabled[name], ids...)
			}
		case "modelAliases":
			var target string
			if json.Unmarshal([]byte(value), &target) == nil && strings.Contains(target, "/") && !strings.Contains(key, "/") {
				snap.Aliases[key] = rewriteNodeRef(target, nodePrefix)
			}
		case "mitmAlias":
			if json.Valid([]byte(value)) && strings.HasPrefix(strings.TrimSpace(value), "{") {
				snap.MITMAliases[key] = json.RawMessage(value)
			}
		case "pricing":
			var models map[string]struct {
				Input         float64 `json:"input"`
				Output        float64 `json:"output"`
				Cached        float64 `json:"cached"`
				CacheCreation float64 `json:"cache_creation"`
				Reasoning     float64 `json:"reasoning"`
			}
			if json.Unmarshal([]byte(value), &models) != nil {
				continue
			}
			name, ok := provider(key)
			if !ok {
				continue
			}
			for m, p := range models {
				snap.Pricing[catalog.ModelRef{Provider: name, Model: m}] = usage.Pricing{
					Input: p.Input, Output: p.Output, CacheRead: p.Cached, CacheWrite: p.CacheCreation, Reasoning: p.Reasoning,
				}
			}
		}
	}
	rows.Close()

	// ---- api keys ----
	rows, err = db.QueryContext(ctx, `SELECT id, key, COALESCE(name,''), COALESCE(machineId,''), COALESCE(isActive,1),
	  COALESCE(accessRestricted,0), COALESCE(accessAllow,'[]'), expiresAt, createdAt FROM apiKeys`)
	if err != nil {
		return nil, fmt.Errorf("read apiKeys: %w", err)
	}
	for rows.Next() {
		var k access.APIKey
		var active, restricted int
		var allow, created string
		var expires sql.NullString
		if err := rows.Scan(&k.ID, &k.Key, &k.Name, &k.MachineID, &active, &restricted, &allow, &expires, &created); err != nil {
			rows.Close()
			return nil, err
		}
		k.Active, k.Restricted = active == 1, restricted == 1
		_ = json.Unmarshal([]byte(allow), &k.Allow)
		for i, a := range k.Allow {
			k.Allow[i] = rewriteNodeRef(a, nodePrefix)
		}
		if expires.Valid {
			if t, err := time.Parse(time.RFC3339, expires.String); err == nil {
				k.ExpiresAt = &t
			}
		}
		k.CreatedAt = parseTime(created)
		snap.Keys = append(snap.Keys, &k)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return snap, readUsage(ctx, db, nodePrefix, snap, warn)
}

// readLogin reads the dashboard login, which 9FlowGo keeps apart, and keeps
// the settings only the dashboard uses.
func readLogin(data []byte, s *settings.Settings) *auth.Config {
	var raw map[string]json.RawMessage
	if json.Unmarshal(data, &raw) != nil {
		return nil
	}
	for _, k := range []string{"quotaVisibility", "enableObservability", "observabilityMaxRecords", "observabilityBatchSize",
		"observabilityFlushIntervalMs", "observabilityMaxJsonSize", "pxpipeAutoInstall"} {
		if v, ok := raw[k]; ok {
			if s.UIExtra == nil {
				s.UIExtra = map[string]json.RawMessage{}
			}
			s.UIExtra[k] = v
		}
	}
	text := func(k, def string) string {
		var v string
		_ = json.Unmarshal(raw[k], &v)
		if v = strings.TrimSpace(v); v == "" {
			return def
		}
		return v
	}
	c := auth.Default()
	c.PasswordHash, c.LoginOff = text("password", ""), string(raw["requireLogin"]) == "false"
	switch m := auth.Mode(text("authMode", "")); m {
	case auth.ModeSSO, auth.ModeOIDC, auth.ModeSAML, auth.ModeBoth:
		c.Mode = m
	}
	if t := text("ssoType", ""); t == "oidc" || t == "saml" {
		c.SSOType = t
	}
	c.OIDC.IssuerURL, c.OIDC.ClientID, c.OIDC.ClientSecret = strings.TrimRight(text("oidcIssuerUrl", ""), "/"), text("oidcClientId", ""), text("oidcClientSecret", "")
	c.OIDC.Scopes, c.OIDC.LoginLabel = text("oidcScopes", c.OIDC.Scopes), text("oidcLoginLabel", c.OIDC.LoginLabel)
	c.SAML.EntryPoint, c.SAML.IdPCert, c.SAML.SPEntityID = text("samlEntryPoint", ""), text("samlCert", ""), text("samlIssuer", c.SAML.SPEntityID)
	c.SAML.LoginLabel, c.SAML.AttributeEmail, c.SAML.AttributeName = text("samlLoginLabel", c.SAML.LoginLabel), text("samlAttributeEmail", ""), text("samlAttributeName", "")
	return &c
}

// readPools reads the proxy pools, with their last test result.
func readPools(ctx context.Context, db *sql.DB, snap *migration.LegacySnapshot, warn func(string, ...any)) error {
	var tables int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'proxyPools'`).Scan(&tables); err != nil || tables == 0 {
		return err // a database from before there were pools
	}
	rows, err := db.QueryContext(ctx, `SELECT id, COALESCE(isActive,1), COALESCE(testStatus,''), data, createdAt, updatedAt FROM proxyPools`)
	if err != nil {
		return fmt.Errorf("read proxyPools: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id, status, d, created, updated string
		var active int
		if err := rows.Scan(&id, &active, &status, &d, &created, &updated); err != nil {
			return err
		}
		var f map[string]any
		_ = json.Unmarshal([]byte(d), &f)
		text := func(k string) string { s, _ := f[k].(string); return s }
		p := &proxypool.Pool{ID: id}
		if err := p.Update(proxypool.Input{Name: firstNonEmpty(strings.TrimSpace(text("name")), "Proxy pool"), Type: text("type"), ProxyURL: text("proxyUrl"),
			NoProxy: text("noProxy"), Active: active == 1, Strict: f["strictProxy"] == true}, parseTime(updated)); err != nil {
			warn("proxy pool %s: %v, skipped", firstNonEmpty(text("name"), id), err)
			continue
		}
		p.CreatedAt, p.TestStatus, p.LastError = parseTime(created), firstNonEmpty(status, proxypool.TestUnknown), text("lastError")
		if t, err := time.Parse(time.RFC3339, text("lastTestedAt")); err == nil {
			p.LastTestedAt = &t
		}
		snap.Pools = append(snap.Pools, p)
	}
	return rows.Err()
}

// readUsage reads the usage history. Token counts and costs are taken as
// 9router wrote them.
func readUsage(ctx context.Context, db *sql.DB, nodePrefix map[string]string, snap *migration.LegacySnapshot, warn func(string, ...any)) error {
	var tables int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'usageHistory'`).Scan(&tables); err != nil || tables == 0 {
		return err // a database from before the usage table
	}
	rows, err := db.QueryContext(ctx, `SELECT id, timestamp, COALESCE(provider,''), COALESCE(model,''), COALESCE(connectionId,''),
	  COALESCE(apiKey,''), COALESCE(endpoint,''), COALESCE(promptTokens,0), COALESCE(completionTokens,0), COALESCE(cost,0),
	  COALESCE(status,''), COALESCE(tokens,'') FROM usageHistory ORDER BY id`)
	if err != nil {
		return fmt.Errorf("read usageHistory: %w", err)
	}
	defer rows.Close()
	unreadable := 0
	for rows.Next() {
		var id, prompt int64
		var ts, status, tokens string
		var u usage.Imported
		if err := rows.Scan(&id, &ts, &u.Provider, &u.Model, &u.ConnectionID, &u.APIKey, &u.Endpoint, &prompt,
			&u.Tokens.Completion, &u.Cost, &status, &tokens); err != nil {
			return err
		}
		if u.Timestamp, err = time.Parse(time.RFC3339Nano, ts); err != nil {
			unreadable++
			continue
		}
		if p, ok := nodePrefix[u.Provider]; ok {
			u.Provider = p
		}
		var t struct {
			Cached     float64 `json:"cached_tokens"`
			CacheRead  float64 `json:"cache_read_input_tokens"`
			CacheWrite float64 `json:"cache_creation_input_tokens"`
		}
		_ = json.Unmarshal([]byte(tokens), &t)
		if t.Cached == 0 {
			t.Cached = t.CacheRead
		}
		u.Tokens.CacheRead, u.Tokens.CacheWrite = int64(t.Cached), int64(t.CacheWrite)
		// The prompt includes cached tokens, except in old Claude rows.
		if cache := u.Tokens.CacheRead + u.Tokens.CacheWrite; prompt >= cache {
			prompt -= cache
		}
		u.Tokens.Prompt = prompt
		u.Status = 200
		if s := strings.ToLower(status); strings.Contains(s, "error") || strings.Contains(s, "fail") {
			u.Status = 500
		}
		u.APIKey = strings.TrimSpace(u.APIKey)
		u.ImportKey = fmt.Sprintf("9router|%d|%s", id, ts)
		snap.Usage = append(snap.Usage, u)
	}
	if unreadable > 0 {
		warn("%d usage record(s) without a readable time, skipped", unreadable)
	}
	return rows.Err()
}

type legacyComboCfg struct {
	SessionSticky *bool `json:"sessionSticky"`
	FusionTuning  struct {
		MinPanel           int `json:"minPanel"`
		StragglerGraceMs   int `json:"stragglerGraceMs"`
		PanelHardTimeoutMs int `json:"panelHardTimeoutMs"`
	} `json:"fusionTuning"`
	FallbackStrategy    string  `json:"fallbackStrategy"`
	RouterModel         string  `json:"routerModel"`
	JudgeModel          string  `json:"judgeModel"`
	SmartPolicy         string  `json:"smartPolicy"`
	ConfidenceThreshold float64 `json:"confidenceThreshold"`
}

// rekey renames the node ids among m's keys to their prefixes.
func rekey[V any](m map[string]V, nodePrefix map[string]string) {
	for id, prefix := range nodePrefix {
		if v, ok := m[id]; ok {
			delete(m, id)
			m[prefix] = v
		}
	}
}

// rewriteNodeRef turns "<node-id>/model" into "<prefix>/model".
func rewriteNodeRef(ref string, nodePrefix map[string]string) string {
	p, m, ok := strings.Cut(ref, "/")
	if !ok {
		return ref
	}
	if prefix, found := nodePrefix[p]; found {
		return prefix + "/" + m
	}
	return ref
}

func parseTime(s string) time.Time {
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t
	}
	return time.Now().UTC()
}

func firstNonEmpty(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}
