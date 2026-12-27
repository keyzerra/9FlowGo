package management

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/usage"
)

// Usage detail views of the dashboard, from 9router src/app/api/usage/*
// (chart, keys, logs, providers, request-details) and
// src/lib/db/repos/usageRepo.js. Times use the server's local zone, as the
// original does.

// UsagePeriods are the accepted ?period= values.
var UsagePeriods = map[string]bool{"today": true, "24h": true, "7d": true, "30d": true, "60d": true, "all": true}

// UsageNames resolves display names for usage views (all optional).
type UsageNames struct {
	Connections port.ConnectionRepository
	Keys        port.APIKeyRepository
	Nodes       port.NodeRepository
	Catalog     port.ProviderCatalog
}

// periodStart is the first instant counted by a period.
func periodStart(period string, now time.Time) time.Time {
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	switch period {
	case "today":
		return day
	case "24h":
		return now.Add(-24 * time.Hour)
	case "7d":
		return day.AddDate(0, 0, -6)
	case "30d":
		return day.AddDate(0, 0, -29)
	case "60d":
		return day.AddDate(0, 0, -59)
	}
	return time.Time{}
}

// ChartBucket is one bar of the usage chart.
type ChartBucket struct {
	Label    string  `json:"label"`
	Tokens   int64   `json:"tokens"`
	Cost     float64 `json:"cost"`
	Requests int     `json:"requests"`

	// Per-metric series behind the overview stat boxes (9FlowGo addition).
	PromptTokens     int64 `json:"promptTokens"`
	CachedTokens     int64 `json:"cachedTokens"`
	CompletionTokens int64 `json:"completionTokens"`
}

func (s *UsageService) now() time.Time {
	if s.Clock != nil {
		return s.Clock.Now().Local()
	}
	return time.Now()
}

// Chart buckets usage by hour (today, 24h) or by day.
func (s *UsageService) Chart(ctx context.Context, period string) ([]ChartBucket, error) {
	if !UsagePeriods[period] {
		return nil, invalid("Invalid period")
	}
	now := s.now()
	start := periodStart(period, now)
	if period != "today" && period != "24h" {
		hours, err := s.Repo.Hours(ctx, port.UsageFilter{Since: start})
		if err != nil {
			return nil, err
		}
		if wholeHours(hours, start, now.Location()) {
			return chartOf(hours, period, now), nil
		}
	}
	recs, err := s.Repo.List(ctx, port.UsageFilter{Since: start})
	if err != nil {
		return nil, err
	}
	return chartOf(single(recs), period, now), nil
}

// wholeHours reports whether every day here starts on a full hour of UTC. It
// does not where the clock is off by half an hour, as in India.
func wholeHours(hours []usage.Hour, start time.Time, loc *time.Location) bool {
	whole := func(t time.Time) bool { _, off := t.In(loc).Zone(); return off%3600 == 0 }
	if !start.IsZero() && !whole(start) {
		return false
	}
	return !slices.ContainsFunc(hours, func(h usage.Hour) bool { return !whole(h.Start) })
}

// single turns records into sums of one request each, at their exact time.
func single(recs []usage.Record) []usage.Hour {
	out := make([]usage.Hour, len(recs))
	for i, r := range recs {
		out[i] = usage.Hour{Start: r.Timestamp, Requests: 1, Tokens: r.Tokens, Cost: r.Cost}
	}
	return out
}

// chartOf sorts sums (newest first) into the buckets of a period.
func chartOf(recs []usage.Hour, period string, now time.Time) []ChartBucket {
	start := periodStart(period, now)
	hourly := period == "today" || period == "24h"
	var n int
	var step func(i int) time.Time
	switch {
	case hourly:
		n = 24
		if period == "24h" {
			start = now.Add(-24 * time.Hour)
		}
		step = func(i int) time.Time { return start.Add(time.Duration(i) * time.Hour) }
	case period == "all":
		if len(recs) == 0 {
			return []ChartBucket{}
		}
		first := recs[len(recs)-1].Start.In(now.Location())
		start = time.Date(first.Year(), first.Month(), first.Day(), 0, 0, 0, 0, now.Location())
		n = int(periodStart("today", now).Sub(start).Hours()/24+0.5) + 1
		step = func(i int) time.Time { return start.AddDate(0, 0, i) }
	default:
		n = map[string]int{"7d": 7, "30d": 30, "60d": 60}[period]
		step = func(i int) time.Time { return start.AddDate(0, 0, i) }
	}
	out := make([]ChartBucket, n)
	for i := range out {
		t := step(i)
		if hourly {
			out[i].Label = t.Format("15:04")
		} else {
			out[i].Label = t.Format("Jan 2")
		}
	}
	for _, r := range recs {
		t := r.Start.In(now.Location())
		var i int
		if hourly {
			i = int(t.Sub(start) / time.Hour)
		} else {
			d := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, now.Location())
			i = int(d.Sub(start).Hours()/24 + 0.5)
		}
		if i < 0 || i >= n {
			if hourly && i == n {
				i = n - 1
			} else {
				continue
			}
		}
		out[i].Tokens += r.Tokens.Input() + r.Tokens.Completion
		out[i].Cost += r.Cost
		out[i].Requests += r.Requests
		out[i].PromptTokens += r.Tokens.Input()
		out[i].CachedTokens += r.Tokens.CacheRead
		out[i].CompletionTokens += r.Tokens.Completion
	}
	return out
}

// KeyUsage is usage per API key (keys without traffic included).
type KeyUsage struct {
	KeyID            string     `json:"keyId"`
	KeyName          string     `json:"keyName"`
	Requests         int        `json:"requests"`
	PromptTokens     int64      `json:"promptTokens"`
	CompletionTokens int64      `json:"completionTokens"`
	Cost             float64    `json:"cost"`
	LastUsed         *time.Time `json:"lastUsed"`
}

func (s *UsageService) KeyUsage(ctx context.Context, period, keyID string) ([]KeyUsage, error) {
	if !UsagePeriods[period] {
		return nil, invalid("Invalid period")
	}
	if s.Names.Keys == nil {
		return []KeyUsage{}, nil
	}
	keys, err := s.Names.Keys.List(ctx)
	if err != nil {
		return nil, err
	}
	out := []KeyUsage{}
	for _, k := range keys {
		if keyID != "" && k.ID != keyID {
			continue
		}
		groups, err := s.Repo.Totals(ctx, port.UsageFilter{APIKeyID: k.ID, Since: periodStart(period, s.now())})
		if err != nil {
			return nil, err
		}
		ku := KeyUsage{KeyID: k.ID, KeyName: k.Name}
		for _, r := range groups {
			ku.Requests += r.Requests
			ku.PromptTokens += r.Tokens.Input()
			ku.CompletionTokens += r.Tokens.Completion
			ku.Cost += r.Cost
			if ku.LastUsed == nil || r.LastUsed.After(*ku.LastUsed) {
				t := r.LastUsed
				ku.LastUsed = &t
			}
		}
		out = append(out, ku)
	}
	return out, nil
}

// nodeNames maps custom node prefixes to their display names.
func (s *UsageService) nodeNames(ctx context.Context) map[string]string {
	names := map[string]string{}
	if s.Names.Nodes == nil {
		return names
	}
	if ns, err := s.Names.Nodes.List(ctx); err == nil {
		for _, n := range ns {
			names[n.Prefix] = n.Name
		}
	}
	return names
}

func (s *UsageService) connNames(ctx context.Context) map[string]string {
	names := map[string]string{}
	if s.Names.Connections == nil {
		return names
	}
	if cs, err := s.Names.Connections.List(ctx); err == nil {
		for _, c := range cs {
			names[c.ID] = c.DisplayName()
		}
	}
	return names
}

// RecentLogs renders the newest records as log lines:
// "DD-MM-YYYY HH:MM:SS | model | PROVIDER | account | sent | received | status".
func (s *UsageService) RecentLogs(ctx context.Context, limit int) ([]string, error) {
	recs, err := s.Repo.List(ctx, port.UsageFilter{Limit: limit})
	if err != nil {
		return nil, err
	}
	names := s.connNames(ctx)
	out := make([]string, 0, len(recs))
	for _, r := range recs {
		acc := names[r.ConnectionID]
		if acc == "" {
			acc = "-"
			if r.ConnectionID != "" {
				acc = r.ConnectionID[:min(8, len(r.ConnectionID))]
			}
		}
		model, prov := r.Model, strings.ToUpper(r.Provider)
		if model == "" {
			model = "-"
		}
		if prov == "" {
			prov = "-"
		}
		out = append(out, fmt.Sprintf("%s | %s | %s | %s | %d | %d | %s", r.Timestamp.In(s.now().Location()).Format("02-01-2006 15:04:05"),
			model, prov, acc, r.Tokens.Input(), r.Tokens.Completion, r.StatusText()))
	}
	return out, nil
}

// ProviderName is a provider seen in usage, with its display name.
type ProviderName struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Providers lists the providers among the stored request details.
func (s *UsageService) Providers(ctx context.Context) ([]ProviderName, error) {
	ids, err := s.Repo.DetailProviders(ctx)
	if err != nil {
		return nil, err
	}
	nodes := s.nodeNames(ctx)
	out := make([]ProviderName, 0, len(ids))
	for _, id := range ids {
		out = append(out, ProviderName{ID: id, Name: s.providerLabel(nodes, id)})
	}
	return out, nil
}

// RequestDetail is one attempt as listed by /api/usage/request-details.
// Bodies are never stored, so request/response are always redacted.
type RequestDetail struct {
	ID           string           `json:"id"`
	Timestamp    time.Time        `json:"timestamp"`
	Provider     string           `json:"provider"`
	Model        string           `json:"model"`
	ConnectionID string           `json:"connectionId,omitempty"`
	Account      string           `json:"account,omitempty"`
	Endpoint     string           `json:"endpoint"`
	Status       string           `json:"status"` // success or error
	HTTPStatus   int              `json:"httpStatus"`
	Stream       bool             `json:"stream"`
	Latency      map[string]int64 `json:"latency"`
	Tokens       map[string]int64 `json:"tokens"`
	Pxpipe       json.RawMessage  `json:"pxpipe,omitempty"`

	Request          map[string]bool `json:"request"`
	ProviderRequest  map[string]bool `json:"providerRequest"`
	ProviderResponse map[string]bool `json:"providerResponse"`
	Response         map[string]bool `json:"response"`
}

// Pagination describes one page.
type Pagination struct {
	Page       int  `json:"page"`
	PageSize   int  `json:"pageSize"`
	TotalItems int  `json:"totalItems"`
	TotalPages int  `json:"totalPages"`
	HasNext    bool `json:"hasNext"`
	HasPrev    bool `json:"hasPrev"`
}

func (s *UsageService) RequestDetails(ctx context.Context, f port.UsageFilter, page, pageSize int) ([]RequestDetail, Pagination, error) {
	if page < 1 {
		return nil, Pagination{}, invalid("Page must be >= 1")
	}
	if pageSize < 1 || pageSize > 100 {
		return nil, Pagination{}, invalid("PageSize must be between 1 and 100")
	}
	f.Limit, f.Offset = pageSize, (page-1)*pageSize
	recs, total, err := s.Repo.Details(ctx, f)
	if err != nil {
		return nil, Pagination{}, err
	}
	names := s.connNames(ctx)
	redacted := map[string]bool{"redacted": true}
	out := make([]RequestDetail, 0, len(recs))
	for _, r := range recs {
		status := "success"
		if r.Status >= 400 {
			status = "error"
		}
		out = append(out, RequestDetail{ID: r.ID, Timestamp: r.Timestamp, Provider: r.Provider, Model: r.Model, ConnectionID: r.ConnectionID,
			Account: names[r.ConnectionID], Endpoint: r.Endpoint, Status: status, HTTPStatus: r.Status, Stream: r.Stream,
			Latency: map[string]int64{"ttft": r.TTFTMs, "total": r.LatencyMs},
			Tokens: map[string]int64{"prompt_tokens": r.Tokens.Input(), "completion_tokens": r.Tokens.Completion,
				"cached_tokens": r.Tokens.CacheRead, "cache_creation_input_tokens": r.Tokens.CacheWrite},
			Pxpipe: json.RawMessage(r.Pxpipe), Request: redacted, ProviderRequest: redacted, ProviderResponse: redacted, Response: redacted})
	}
	pages := (total + pageSize - 1) / pageSize
	return out, Pagination{Page: page, PageSize: pageSize, TotalItems: total, TotalPages: pages, HasNext: page < pages, HasPrev: page > 1}, nil
}

// LastID returns the newest usage record id (for change detection).
func (s *UsageService) LastID(ctx context.Context) (int64, error) { return s.Repo.LastID(ctx) }
