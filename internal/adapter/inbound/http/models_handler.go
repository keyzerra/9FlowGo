package http

import (
	"context"
	"encoding/json"
	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/upstream"
	"io"
	"net"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/connection"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// registerModels adds model management and provider test routes (from
// 9router src/app/api/models/* and src/app/api/providers/*).
func (s *Server) registerModels(mux *http.ServeMux) {
	if s.ModelAdmin == nil {
		return
	}
	m := s.ModelAdmin
	mux.HandleFunc("GET /api/models", func(w http.ResponseWriter, r *http.Request) {
		v, err := m.List(r.Context())
		if err != nil {
			writeDomainError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"models": v})
	})
	// {model, alias}: give a model another name.
	mux.HandleFunc("PUT /api/models", func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Model, Alias string }
		if err := decode(r, &in); err != nil || in.Model == "" || in.Alias == "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Model and alias required"})
			return
		}
		as, err := s.Aliases.List(r.Context())
		if err != nil {
			writeDomainError(w, err)
			return
		}
		if target, used := as[in.Alias]; used && target != in.Model {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Alias already in use"})
			return
		}
		if err := s.Aliases.Set(r.Context(), in.Alias, in.Model); err != nil {
			writeDomainError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"success": true, "model": in.Model, "alias": in.Alias})
	})
	mux.HandleFunc("GET /api/models/availability", func(w http.ResponseWriter, r *http.Request) {
		v, err := m.Availability(r.Context())
		if err != nil {
			writeDomainError(w, err)
			return
		}
		if ids, err := s.providerIDs(r.Context()); err == nil {
			for _, e := range v {
				if p, ok := e["provider"].(string); ok {
					e["provider"] = ids.uiProvider(p)
				}
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"models": v, "unavailableCount": len(v)})
	})
	mux.HandleFunc("POST /api/models/availability", func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Action, Provider, Model string }
		if err := decode(r, &in); err != nil || in.Action != "clearCooldown" || in.Provider == "" || in.Model == "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Invalid request"})
			return
		}
		ids, err := s.providerIDs(r.Context())
		if err == nil {
			in.Provider, err = ids.goProvider(in.Provider)
		}
		if err == nil {
			err = m.ClearCooldown(r.Context(), in.Provider, in.Model)
		}
		if err != nil {
			writeDomainError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "success": true})
	})
	mux.HandleFunc("GET /api/models/disabled", func(w http.ResponseWriter, r *http.Request) {
		all, err := m.Disabled(r.Context())
		if err != nil {
			writeDomainError(w, err)
			return
		}
		ids, err := s.providerIDs(r.Context())
		if err != nil {
			writeDomainError(w, err)
			return
		}
		if pa := r.URL.Query().Get("providerAlias"); pa != "" {
			if goID, err := ids.goProvider(pa); err == nil {
				pa = goID
			}
			ids := all[pa]
			if ids == nil {
				ids = []string{}
			}
			writeJSON(w, http.StatusOK, map[string]any{"ids": ids})
			return
		}
		ui := make(map[string][]string, len(all))
		for provider, models := range all {
			ui[ids.uiProvider(provider)] = models
		}
		writeJSON(w, http.StatusOK, map[string]any{"disabled": ui})
	})
	mux.HandleFunc("POST /api/models/disabled", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			ProviderAlias string   `json:"providerAlias"`
			IDs           []string `json:"ids"`
		}
		if err := decode(r, &in); err != nil {
			writeDomainError(w, err)
			return
		}
		provider, err := s.goProviderID(r.Context(), in.ProviderAlias)
		if err == nil {
			err = m.Disable(r.Context(), provider, in.IDs)
		}
		if err != nil {
			writeDomainError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"success": true})
	})
	mux.HandleFunc("DELETE /api/models/disabled", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		provider, err := s.goProviderID(r.Context(), q.Get("providerAlias"))
		if err == nil {
			err = m.Enable(r.Context(), provider, q.Get("id"))
		}
		if err != nil {
			writeDomainError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"success": true})
	})
	mux.HandleFunc("GET /api/models/custom", func(w http.ResponseWriter, r *http.Request) {
		v, err := m.CustomModels(r.Context())
		if err != nil {
			writeDomainError(w, err)
			return
		}
		ids, err := s.providerIDs(r.Context())
		if err != nil {
			writeDomainError(w, err)
			return
		}
		for i := range v {
			v[i].Provider = ids.uiProvider(v[i].Provider)
		}
		writeJSON(w, http.StatusOK, map[string]any{"models": v})
	})
	mux.HandleFunc("POST /api/models/custom", func(w http.ResponseWriter, r *http.Request) {
		var in catalog.CustomModel
		if err := decode(r, &in); err != nil {
			writeDomainError(w, err)
			return
		}
		var err error
		if in.Provider, err = s.goProviderID(r.Context(), in.Provider); err != nil {
			writeDomainError(w, err)
			return
		}
		added, err := m.AddCustom(r.Context(), in)
		if err != nil {
			writeDomainError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"success": true, "added": added})
	})
	mux.HandleFunc("DELETE /api/models/custom", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		provider, err := s.goProviderID(r.Context(), q.Get("providerAlias"))
		if err == nil {
			err = m.DeleteCustom(r.Context(), provider, q.Get("id"), q.Get("type"))
		}
		if err != nil {
			writeDomainError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"success": true})
	})
	mux.HandleFunc("GET /api/models/catalog-sync", func(w http.ResponseWriter, r *http.Request) {
		if s.CatalogSync == nil {
			writeJSON(w, http.StatusOK, map[string]any{"running": false, "catalog": nil})
			return
		}
		writeJSON(w, http.StatusOK, s.CatalogSync.State())
	})
	mux.HandleFunc("POST /api/models/catalog-sync", func(w http.ResponseWriter, r *http.Request) {
		if s.CatalogSync == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "catalog sync is not configured"})
			return
		}
		res, err := s.CatalogSync.Sync(r.Context())
		if err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"success": true, "result": res})
	})
	mux.HandleFunc("POST /api/models/test", func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Model, Kind string }
		if err := decode(r, &in); err != nil || strings.TrimSpace(in.Model) == "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Model required"})
			return
		}
		res := s.Chat.Ping(r.Context(), in.Model, in.Kind)
		writeJSON(w, http.StatusOK, map[string]any{"ok": res.OK, "latencyMs": res.LatencyMs, "error": nullStr(res.Error), "status": res.Status})
	})

	// Provider tests
	mux.HandleFunc("POST /api/providers/{id}/test", func(w http.ResponseWriter, r *http.Request) {
		res, err := s.Chat.TestConnection(r.Context(), r.PathValue("id"))
		if err != nil {
			writeDomainError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"valid": res.Valid, "error": nullStr(res.Error), "refreshed": res.Refreshed,
			"latencyMs": res.LatencyMs, "testedAt": res.TestedAt, "model": res.Model})
	})
	mux.HandleFunc("POST /api/providers/{id}/test-models", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		list, err := s.Chat.ProviderModels(r.Context(), id)
		if err != nil {
			writeDomainError(w, err)
			return
		}
		models, _ := list["models"].([]any)
		if len(models) == 0 {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "No models configured for this provider"})
			return
		}
		if len(models) > 50 {
			models = models[:50]
		}
		prov, _ := list["provider"].(string)
		results := make([]map[string]any, len(models))
		var wg sync.WaitGroup
		sem := make(chan struct{}, 4)
		for i, it := range models {
			mm, _ := it.(map[string]any)
			mid, _ := mm["id"].(string)
			kind, _ := mm["kind"].(string)
			if kind == "" {
				kind = "llm"
			}
			wg.Add(1)
			go func(i int, mid, kind string, name any) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				res := s.Chat.Ping(r.Context(), prov+"/"+mid, kind)
				results[i] = map[string]any{"modelId": mid, "name": name, "ok": res.OK, "latencyMs": res.LatencyMs, "error": nullStr(res.Error), "status": res.Status}
			}(i, mid, kind, mm["name"])
		}
		wg.Wait()
		writeJSON(w, http.StatusOK, map[string]any{"provider": prov, "connectionId": id, "results": results})
	})
	mux.HandleFunc("POST /api/providers/test-batch", func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Mode, ProviderID string }
		if err := decode(r, &in); err != nil || in.Mode == "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "mode is required"})
			return
		}
		ids, err := s.providerIDs(r.Context())
		if err != nil {
			writeDomainError(w, err)
			return
		}
		goID, err := ids.goProvider(in.ProviderID)
		if err != nil {
			writeDomainError(w, err)
			return
		}
		var filter func(c *connection.Connection, p catalog.Provider) bool
		switch in.Mode {
		case "provider":
			filter = func(c *connection.Connection, _ catalog.Provider) bool { return c.Provider == goID }
		case "oauth":
			filter = func(c *connection.Connection, _ catalog.Provider) bool { return c.AuthType == connection.AuthOAuth }
		case "apikey":
			filter = func(c *connection.Connection, p catalog.Provider) bool {
				return c.AuthType == connection.AuthAPIKey && !p.Custom
			}
		case "compatible":
			filter = func(_ *connection.Connection, p catalog.Provider) bool { return p.Custom }
		case "free":
			filter = func(_ *connection.Connection, p catalog.Provider) bool { return p.NoAuth }
		case "all":
			filter = func(*connection.Connection, catalog.Provider) bool { return true }
		default:
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Invalid mode. Use: provider, oauth, free, apikey, compatible, all"})
			return
		}
		results, err := s.Chat.TestConnections(r.Context(), filter)
		if err != nil {
			writeDomainError(w, err)
			return
		}
		passed := 0
		for _, x := range results {
			if x["valid"] == true {
				passed++
			}
			if id, ok := x["provider"].(string); ok {
				x["provider"] = ids.uiProvider(id)
			}
		}
		var pid any
		if in.ProviderID != "" {
			pid = in.ProviderID
		}
		writeJSON(w, http.StatusOK, map[string]any{"mode": in.Mode, "providerId": pid, "results": results,
			"summary": map[string]any{"total": len(results), "passed": passed, "failed": len(results) - passed}, "testedAt": time.Now().UTC()})
	})
	mux.HandleFunc("POST /api/providers/validate", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Provider string            `json:"provider"`
			APIKey   string            `json:"apiKey"`
			Options  map[string]string `json:"options"`
			PSD      map[string]any    `json:"providerSpecificData"`
		}
		if err := decode(r, &in); err != nil || in.Provider == "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Provider and API key required"})
			return
		}
		ids, err := s.providerIDs(r.Context())
		if err == nil {
			in.Provider, err = ids.goProvider(in.Provider)
		}
		if err == nil && in.PSD != nil {
			if p, ok, perr := s.Connections.Resolver.Provider(r.Context(), in.Provider); perr == nil && ok {
				in.Options, err = connectionOptions(p, in.Options, in.PSD, nil)
			}
		}
		if err != nil {
			writeDomainError(w, err)
			return
		}
		res, err := s.Chat.ValidateKey(r.Context(), in.Provider, in.APIKey, in.Options)
		if err != nil {
			writeDomainError(w, err)
			return
		}
		out := map[string]any{"valid": res.Valid, "error": nil}
		if !res.Valid {
			out["error"] = nullStr(res.Error)
		}
		writeJSON(w, http.StatusOK, out)
	})
	// Go always asks the provider, so a refresh (POST) is the same read.
	providerModels := func(w http.ResponseWriter, r *http.Request) {
		v, err := s.Chat.ProviderModels(r.Context(), r.PathValue("id"))
		if err != nil {
			writeDomainError(w, err)
			return
		}
		ids, err := s.providerIDs(r.Context())
		if err != nil {
			writeDomainError(w, err)
			return
		}
		if id, ok := v["provider"].(string); ok {
			v["provider"] = ids.uiProvider(id)
			if v["source"] == "live" {
				s.Models.Remember(r.PathValue("id"), id, v["models"])
			}
			s.describeModels(id, v["models"])
		}
		writeJSON(w, http.StatusOK, v)
	}
	mux.HandleFunc("GET /api/providers/{id}/models", providerModels)
	mux.HandleFunc("POST /api/providers/{id}/models", providerModels)
	mux.HandleFunc("GET /api/providers/{id}/overrides", func(w http.ResponseWriter, r *http.Request) {
		p, err := s.providerParam(r)
		if err != nil {
			writeDomainError(w, err)
			return
		}
		h, b, err := m.Overrides(r.Context(), p)
		if err != nil {
			writeDomainError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"headers": h, "builtinHeaders": b})
	})
	mux.HandleFunc("PUT /api/providers/{id}/overrides", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Headers map[string]string `json:"headers"`
		}
		if err := decode(r, &in); err != nil {
			writeDomainError(w, err)
			return
		}
		p, err := s.providerParam(r)
		if err != nil {
			writeDomainError(w, err)
			return
		}
		h, err := m.SetOverrides(r.Context(), p, in.Headers)
		if err != nil {
			writeDomainError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"headers": h})
	})
	mux.HandleFunc("POST /api/provider-nodes/validate", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			BaseURL string `json:"baseUrl"`
			APIKey  string `json:"apiKey"`
			Type    string `json:"type"`
			APIType string `json:"apiType"`
			ModelID string `json:"modelId"`
		}
		if err := decode(r, &in); err != nil || in.BaseURL == "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "baseUrl is required"})
			return
		}
		f := shared.FormatOpenAI
		if t := strings.ToLower(in.Type + in.APIType); strings.Contains(t, "anthropic") || strings.Contains(t, "claude") {
			f = shared.FormatClaude
		} else if in.APIType == "responses" {
			f = shared.FormatOpenAIResponses
		}
		res, err := s.Chat.ValidateNode(r.Context(), f, in.Type == "custom-embedding", nodeBaseURL(f, in.BaseURL), in.APIKey, in.ModelID)
		respondValue(w, http.StatusOK, res, err, same)
	})
	mux.HandleFunc("GET /api/providers/kilo/free-models", s.kiloFreeModels)
	mux.HandleFunc("GET /api/providers/suggested-models", s.suggestedModels)
}

// describeModels adds what the model pickers show (context window, vision,
// reasoning) to a provider's model list.
func (s *Server) describeModels(provider string, models any) {
	list, _ := models.([]any)
	if s.ModelAdmin.Caps == nil {
		return
	}
	for _, it := range list {
		m, ok := it.(map[string]any)
		if !ok {
			continue
		}
		id, _ := m["id"].(string)
		caps := s.ModelAdmin.Caps.Caps(provider, id)
		// What the provider reports is better than what the name suggests.
		if n, ok := m["context_length"].(float64); ok && n > 0 && m["contextLength"] == nil {
			m["contextLength"] = n
		}
		for k, v := range map[string]any{"contextLength": caps["contextWindow"], "isVL": caps["vision"] == true,
			"isReasoning": caps["reasoning"] == true} {
			if _, set := m[k]; !set && v != nil {
				m[k] = v
			}
		}
	}
}

// ---------- public model lists ----------

type cachedList struct {
	mu   sync.Mutex
	at   time.Time
	data []map[string]any
}

var kiloCache cachedList

// publicHTTP fetches only https URLs on public addresses.
var publicHTTP = &http.Client{
	Timeout: 15 * time.Second,
	Transport: &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{Timeout: 10 * time.Second, Control: func(_, address string, _ syscall.RawConn) error {
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return err
			}
			ip := net.ParseIP(host)
			if ip == nil || ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsUnspecified() || ip.IsMulticast() {
				return &net.AddrError{Err: "blocked non-public address", Addr: address}
			}
			return nil
		}}).DialContext,
	},
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 3 || req.URL.Scheme != "https" {
			return http.ErrUseLastResponse
		}
		return nil
	},
}

func fetchJSONList(ctx context.Context, u string) ([]any, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := publicHTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, &httpStatusErr{resp.StatusCode}
	}
	var v any
	if err := json.NewDecoder(io.LimitReader(resp.Body, 32<<20)).Decode(&v); err != nil {
		return nil, err
	}
	switch t := v.(type) {
	case []any:
		return t, nil
	case map[string]any:
		if d, ok := t["data"].([]any); ok {
			return d, nil
		}
		if d, ok := t["models"].([]any); ok {
			return d, nil
		}
		return []any{t}, nil
	}
	return nil, nil
}

type httpStatusErr struct{ code int }

func (e *httpStatusErr) Error() string { return "upstream returned HTTP " + http.StatusText(e.code) }

// kiloFreeModels lists Kilo Gateway's free models (cached for an hour).
func (s *Server) kiloFreeModels(w http.ResponseWriter, r *http.Request) {
	kiloCache.mu.Lock()
	defer kiloCache.mu.Unlock()
	if kiloCache.data != nil && time.Since(kiloCache.at) < time.Hour {
		writeJSON(w, http.StatusOK, map[string]any{"models": kiloCache.data, "cached": true})
		return
	}
	list, err := fetchJSONList(r.Context(), "https://api.kilo.ai/api/gateway/models")
	if err != nil {
		if kiloCache.data != nil {
			writeJSON(w, http.StatusOK, map[string]any{"models": kiloCache.data, "cached": true, "warning": err.Error()})
			return
		}
		writeJSON(w, http.StatusBadGateway, map[string]any{"models": []any{}, "error": "Failed to fetch Kilo models: " + err.Error()})
		return
	}
	out := []map[string]any{}
	for _, it := range list {
		m, _ := it.(map[string]any)
		if m["isFree"] != true {
			continue
		}
		cl, _ := m["context_length"].(float64)
		out = append(out, map[string]any{"id": m["id"], "name": m["name"], "isFree": true, "context_length": cl})
	}
	kiloCache.data, kiloCache.at = out, time.Now()
	writeJSON(w, http.StatusOK, map[string]any{"models": out, "cached": false})
}

// suggestedSources are the lists behind /api/providers/suggested-models: a
// filter per type and the sites the providers fetch it from (the first is the
// default). Unlike the original, other URLs are refused (that was an open
// server-side fetch).
var suggestedSources = map[string]struct {
	urls   []string
	filter func([]any) []map[string]any
}{
	"openrouter-free": {[]string{"https://openrouter.ai/api/v1/models", "https://api.kilo.ai/api/gateway/models"}, func(list []any) []map[string]any {
		out := []map[string]any{}
		for _, it := range list {
			m, _ := it.(map[string]any)
			pr, _ := m["pricing"].(map[string]any)
			cl, _ := m["context_length"].(float64)
			if pr["prompt"] == "0" && pr["completion"] == "0" && cl >= 200000 {
				out = append(out, map[string]any{"id": m["id"], "name": m["name"], "contextLength": cl})
			}
		}
		sort.SliceStable(out, func(i, j int) bool { return out[i]["contextLength"].(float64) > out[j]["contextLength"].(float64) })
		return out
	}},
	"mimo-free": {[]string{"https://models.dev/api.json"}, nil},
	"opencode-free": {[]string{"https://opencode.ai/zen/v1/models"}, func(list []any) []map[string]any {
		return pickModels(list, func(id string, _ map[string]any) bool {
			// deepseek-v4-flash-free answers "Model is unavailable" upstream.
			return (strings.HasSuffix(id, "-free") || id == "big-pickle") && id != "deepseek-v4-flash-free"
		})
	}},
	"opencode-go": {[]string{"https://opencode.ai/inference/go/v1/models"}, func(list []any) []map[string]any {
		return pickModels(list, func(string, map[string]any) bool { return true })
	}},
	"airforce-free": {[]string{"https://api.airforce/v1/models"}, func(list []any) []map[string]any {
		out := pickModels(list, func(id string, m map[string]any) bool {
			mt, _ := m["media_type"].(string)
			return (m["tier"] == "free" || strings.HasSuffix(id, ":free")) && m["supports_chat"] == true &&
				(mt == "" || mt == "chat" || mt == "text")
		})
		sort.Slice(out, func(i, j int) bool { return out[i]["id"].(string) < out[j]["id"].(string) })
		return out
	}},
	"minimax-code": {[]string{"https://agent.minimax.cn/mavis/api/v1/models?region=cn&buildEnv=prod",
		"https://agent.minimax.io/mavis/api/v1/models?region=en&buildEnv=prod"}, minimaxCodeModels},
	"nous-free": {[]string{"https://inference-api.nousresearch.com/v1/models"}, func(list []any) []map[string]any {
		models := upstream.NormalizeNousFreeModels(list)
		out := make([]map[string]any, 0, len(models))
		for _, m := range models {
			out = append(out, map[string]any{"id": m.ID, "name": m.Name, "contextLength": m.ContextLength})
		}
		return out
	}},
}

// pickModels keeps the entries that pass, as {id, name, contextLength}.
func pickModels(list []any, keep func(id string, m map[string]any) bool) []map[string]any {
	out := []map[string]any{}
	for _, it := range list {
		m, _ := it.(map[string]any)
		id, _ := m["id"].(string)
		if id == "" || !keep(id, m) {
			continue
		}
		name, _ := m["name"].(string)
		e := map[string]any{"id": id, "name": firstStr(name, id)}
		if cl, ok := m["context_length"].(float64); ok {
			e["contextLength"] = cl
		}
		out = append(out, e)
	}
	return out
}

// minimaxCodeModels reads {providers:[{providerId:"minimax",
// config:{models:{<id>:{name, limit:{context}}}}}]}.
func minimaxCodeModels(list []any) []map[string]any {
	raw, _ := json.Marshal(list)
	var envs []struct {
		Providers []struct {
			ProviderID string `json:"providerId"`
			Config     struct {
				Models map[string]struct {
					Name  string `json:"name"`
					Limit struct {
						Context float64 `json:"context"`
					} `json:"limit"`
				} `json:"models"`
			} `json:"config"`
		} `json:"providers"`
	}
	out := []map[string]any{}
	if json.Unmarshal(raw, &envs) != nil || len(envs) == 0 {
		return out
	}
	for _, p := range envs[0].Providers {
		if p.ProviderID != "minimax" {
			continue
		}
		for id, m := range p.Config.Models {
			out = append(out, map[string]any{"id": id, "name": firstStr(m.Name, id), "contextLength": m.Limit.Context})
		}
		break
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i]["contextLength"].(float64), out[j]["contextLength"].(float64)
		if a != b {
			return a > b
		}
		return out[i]["id"].(string) < out[j]["id"].(string)
	})
	return out
}

func (s *Server) suggestedModels(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	typ := q.Get("type")
	src, ok := suggestedSources[typ]
	if typ == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Missing url or type"})
		return
	}
	if typ == "openai" {
		// Venice, TokenRouter and others name this type, but the original has no
		// filter for it and answers 400 on each visit. Their lists hold paid
		// models too, so there is nothing to suggest as free.
		writeJSON(w, http.StatusOK, map[string]any{"data": []any{}})
		return
	}
	if !ok {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Unknown filter type"})
		return
	}
	u := q.Get("url")
	if u == "" {
		u = src.urls[0]
	}
	if !slices.Contains(src.urls, u) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "url does not match the filter's source"})
		return
	}
	if typ == "mimo-free" {
		s.mimoFree(w, r)
		return
	}
	list, err := fetchJSONList(r.Context(), u)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"data": []any{}})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": src.filter(list)})
}

// mimoFree lists Xiaomi MiMo models from models.dev.
func (s *Server) mimoFree(w http.ResponseWriter, r *http.Request) {
	req, _ := http.NewRequestWithContext(r.Context(), http.MethodGet, "https://models.dev/api.json", nil)
	resp, err := publicHTTP.Do(req)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"data": []any{}})
		return
	}
	defer resp.Body.Close()
	var all map[string]struct {
		Models map[string]struct {
			Name string `json:"name"`
		} `json:"models"`
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, 64<<20)).Decode(&all)
	out := []map[string]any{}
	seen := map[string]bool{}
	for _, p := range all {
		for id, m := range p.Models {
			if (strings.HasPrefix(id, "mimo") || strings.Contains(strings.ToLower(m.Name), "mimo")) && !seen[id] {
				seen[id] = true
				out = append(out, map[string]any{"id": id, "name": firstStr(m.Name, id)})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i]["id"].(string) < out[j]["id"].(string) })
	writeJSON(w, http.StatusOK, map[string]any{"data": out})
}
