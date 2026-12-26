package http

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/gateway"
	"github.com/keyzerra/9FlowGo/internal/application/management"
	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// registerUsageDetail adds the dashboard usage views (from 9router
// src/app/api/usage/*): chart, keys, logs, providers, request-details,
// a live SSE stream and per-connection provider quotas.
func (s *Server) registerUsageDetail(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/usage/chart", func(w http.ResponseWriter, r *http.Request) {
		period := r.URL.Query().Get("period")
		if period == "" {
			period = "7d"
		}
		v, err := s.Usage.Chart(r.Context(), period)
		respondValue(w, http.StatusOK, v, err, same)
	})
	mux.HandleFunc("GET /api/usage/keys", func(w http.ResponseWriter, r *http.Request) {
		period, keyID, ok := usageQuery(w, r)
		if !ok {
			return
		}
		v, err := s.Usage.KeyUsage(r.Context(), period, keyID)
		if err == nil && keyID != "" && len(v) == 0 {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "Unknown keyId"})
			return
		}
		respondValue(w, http.StatusOK, v, err, func(v []management.KeyUsage) any { return map[string]any{"period": period, "keys": v} })
	})
	logs := func(w http.ResponseWriter, r *http.Request) {
		v, err := s.Usage.RecentLogs(r.Context(), 200)
		respondValue(w, http.StatusOK, v, err, same)
	}
	mux.HandleFunc("GET /api/usage/logs", logs)
	mux.HandleFunc("GET /api/usage/request-logs", logs)
	mux.HandleFunc("GET /api/usage/providers", func(w http.ResponseWriter, r *http.Request) {
		v, err := s.Usage.Providers(r.Context())
		if ids, ierr := s.providerIDs(r.Context()); ierr == nil {
			for i := range v {
				v[i].ID = ids.uiProvider(v[i].ID)
			}
		}
		respondValue(w, http.StatusOK, v, err, func(v []management.ProviderName) any { return map[string]any{"providers": v} })
	})
	mux.HandleFunc("GET /api/usage/request-details", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		atoi := func(k string, d int) int {
			if n, err := strconv.Atoi(q.Get(k)); err == nil {
				return n
			}
			return d
		}
		ids, err := s.providerIDs(r.Context())
		if err != nil {
			writeDomainError(w, err)
			return
		}
		f := port.UsageFilter{Provider: q.Get("provider"), Model: q.Get("model"), ConnectionID: q.Get("connectionId"), Outcome: q.Get("status")}
		if p, err := ids.goProvider(f.Provider); err == nil {
			f.Provider = p
		}
		for k, dst := range map[string]*time.Time{"startDate": &f.Since, "endDate": &f.Until} {
			if v := q.Get(k); v != "" {
				t, err := parseDate(v)
				if err != nil {
					writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Invalid " + k})
					return
				}
				*dst = t
			}
		}
		details, pg, err := s.Usage.RequestDetails(r.Context(), f, atoi("page", 1), atoi("pageSize", 20))
		if err != nil {
			writeDomainError(w, err)
			return
		}
		for i := range details {
			details[i].Provider = ids.uiProvider(details[i].Provider)
		}
		writeJSON(w, http.StatusOK, map[string]any{"details": details, "pagination": pg})
	})
	mux.HandleFunc("GET /api/usage/stream", s.usageStream)
	mux.HandleFunc("GET /api/usage/{connectionId}", func(w http.ResponseWriter, r *http.Request) {
		v, err := s.Chat.AccountQuota(r.Context(), r.PathValue("connectionId"), r.URL.Query().Get("force") == "1")
		if err != nil {
			writeQuotaError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, v)
	})
	mux.HandleFunc("POST /api/usage/{connectionId}/claude-reset", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			GrantID string `json:"grantId"`
		}
		_ = decode(r, &in)
		out, err := s.Chat.ResetClaude(r.Context(), r.PathValue("connectionId"), in.GrantID)
		if err != nil {
			writeQuotaError(w, err)
			return
		}
		status := http.StatusOK
		if out["ok"] != true {
			if status = http.StatusConflict; out["status"].(int) >= 400 && out["status"].(int) < 500 {
				status = out["status"].(int)
			}
			if out["message"] == nil {
				why := "unknown"
				for _, v := range []any{out["result"], out["reason"]} {
					if t, _ := v.(string); t != "" {
						why = t
					}
				}
				out["message"] = "Reset not applied: " + why
			}
		}
		writeJSON(w, status, out)
	})
	mux.HandleFunc("GET /api/usage/{connectionId}/codex-reset-credits", func(w http.ResponseWriter, r *http.Request) {
		out, err := s.Chat.CodexCredits(r.Context(), r.PathValue("connectionId"))
		if err != nil {
			writeQuotaError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, out)
	})
	mux.HandleFunc("POST /api/usage/{connectionId}/codex-reset-credits", func(w http.ResponseWriter, r *http.Request) {
		res, id, err := s.Chat.RedeemCodex(r.Context(), r.PathValue("connectionId"))
		if err != nil {
			writeQuotaError(w, err)
			return
		}
		out := map[string]any{"code": res.Code, "reset": res.OK, "windows_reset": res.WindowsReset}
		status := http.StatusOK
		switch {
		case res.OK:
			out["redeemRequestId"], out["credit"] = id, res.Credit
		case res.NoCredit:
			status = http.StatusConflict
			out["message"] = "No Codex reset credits available."
		default:
			if status = http.StatusBadGateway; res.Status >= 400 && res.Status < 500 {
				status = res.Status
			}
			out["code"] = firstNonEmptyStr(res.Code, "unknown_response")
			out["message"] = firstNonEmptyStr(res.Message, "Codex reset credit consume returned an unexpected response.")
		}
		writeJSON(w, status, out)
	})
}

// writeQuotaError answers like 9router's quota routes: {"error": text}.
func writeQuotaError(w http.ResponseWriter, err error) {
	status, msg := http.StatusInternalServerError, err.Error()
	var refused *gateway.ResetError
	switch {
	case errors.Is(err, shared.ErrNotFound):
		status, msg = http.StatusNotFound, "Connection not found"
	case errors.Is(err, gateway.ErrCredentialRefresh):
		status = http.StatusUnauthorized
	case errors.As(err, &refused):
		status = refused.Status
	}
	writeJSON(w, status, map[string]any{"error": msg})
}

func same[T any](v T) T { return v }

func parseDate(v string) (time.Time, error) {
	for _, l := range []string{time.RFC3339Nano, "2006-01-02T15:04", "2006-01-02"} {
		if t, err := time.ParseInLocation(l, v, time.Local); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("bad date")
}

// usageQuery reads ?period= (default 7d) and ?keyId=. It answers a malformed
// keyId itself and reports false.
func usageQuery(w http.ResponseWriter, r *http.Request) (period, keyID string, ok bool) {
	q := r.URL.Query()
	if period = q.Get("period"); period == "" {
		period = "7d"
	}
	if ids, set := q["keyId"]; set {
		if len(ids) != 1 || strings.TrimSpace(ids[0]) == "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Invalid keyId"})
			return "", "", false
		}
		keyID = ids[0]
	}
	return period, keyID, true
}

// usageStats serves the Usage page payload.
func (s *Server) usageStats(w http.ResponseWriter, r *http.Request, period, keyID string) {
	st, err := s.Usage.PeriodStats(r.Context(), period, keyID)
	if management.IsUnknownKey(err) {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "Unknown keyId"})
		return
	}
	if err == nil {
		var ids providerIDs
		if ids, err = s.providerIDs(r.Context()); err == nil {
			// Running calls and failures cannot be told apart by key.
			st.LiveUsage = s.liveUsage(r.Context(), ids, keyID == "")
			uiRecent(ids, st.RecentRequests)
		}
	}
	respondValue(w, http.StatusOK, st, err, same)
}

func (s *Server) liveUsage(ctx context.Context, ids providerIDs, all bool) management.LiveUsage {
	if s.Chat == nil || !all {
		return s.Usage.Live(ctx, nil, "")
	}
	act := s.Chat.Activity()
	_, failed := act.Snapshot()
	calls := []management.InFlight{}
	for c, n := range act.Calls() {
		calls = append(calls, management.InFlight{Provider: c.Provider, Model: c.Model, ConnectionID: c.ConnectionID, Count: n})
	}
	return s.Usage.Live(ctx, calls, ids.uiProvider(failed))
}

// uiRecent names custom nodes by their dashboard id (icons, links).
func uiRecent(ids providerIDs, recent []management.RecentRequest) {
	for i := range recent {
		recent[i].Provider = ids.uiProvider(recent[i].Provider)
	}
}

// liveDelay batches the changes of a burst of requests into one message.
const liveDelay = 150 * time.Millisecond

// usageStream is the live side of the Usage page (SSE). Every message without
// an event name is a full payload: totals are computed again when a request
// was recorded, running calls and the failing provider on every change. An
// "activity" event names the busy providers at once, and a comment every 25s
// keeps the connection open.
func (s *Server) usageStream(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "streaming unsupported"})
		return
	}
	period := r.URL.Query().Get("period")
	if period == "" {
		period = "all"
	}
	ctx := r.Context()
	ids, err := s.providerIDs(ctx)
	if err == nil && !management.UsagePeriods[period] {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Invalid period"})
		return
	}
	if err != nil {
		writeDomainError(w, err)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	write := func(format string, a ...any) bool {
		if _, err := fmt.Fprintf(w, format, a...); err != nil {
			return false
		}
		flusher.Flush()
		return true
	}

	var stats *management.PeriodStats
	last, sent := int64(-1), ""
	send := func() bool {
		id, err := s.Usage.LastID(ctx)
		if err != nil {
			return false
		}
		if stats == nil || id != last {
			if stats, err = s.Usage.PeriodStats(ctx, period, ""); err != nil {
				return false
			}
			uiRecent(ids, stats.RecentRequests)
		}
		stats.LiveUsage = s.liveUsage(ctx, ids, true)
		live, _ := json.Marshal(stats.LiveUsage)
		if id == last && string(live) == sent {
			return true
		}
		last, sent = id, string(live)
		b, _ := json.Marshal(stats)
		return write("data: %s\n\n", b)
	}

	var act *gateway.Activity
	var changed <-chan struct{}
	if s.Chat != nil {
		act = s.Chat.Activity()
		var cancel func()
		changed, cancel = act.Subscribe()
		defer cancel()
	}
	lastActive := ""
	sendActivity := func() bool {
		if act == nil {
			return true
		}
		active, _ := act.Snapshot()
		for i, id := range active {
			active[i] = ids.uiProvider(id)
		}
		b, _ := json.Marshal(active)
		if string(b) == lastActive {
			return true
		}
		lastActive = string(b)
		return write("event: activity\ndata: %s\n\n", b)
	}
	if !send() || !sendActivity() {
		return
	}
	// The tick drops an expired error mark and picks up new nodes.
	tick, keep := time.NewTicker(2*time.Second), time.NewTicker(25*time.Second)
	defer tick.Stop()
	defer keep.Stop()
	var due <-chan time.Time
	for {
		ok := true
		select {
		case <-ctx.Done():
			return
		case <-changed:
			if due == nil {
				due = time.After(liveDelay)
			}
			ok = sendActivity()
		case <-due:
			due = nil
			ok = send()
		case <-tick.C:
			if fresh, err := s.providerIDs(ctx); err == nil {
				ids = fresh
			}
			ok = send()
		case <-keep.C:
			ok = write(": ping\n\n")
		}
		if !ok {
			return
		}
	}
}
