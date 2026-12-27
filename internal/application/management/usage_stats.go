package management

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/connection"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
	"github.com/keyzerra/9FlowGo/internal/domain/usage"
)

// UsageBucket is one row of the Usage page tables. Which descriptive fields
// are set depends on the breakdown it belongs to.
type UsageBucket struct {
	Requests         int     `json:"requests"`
	PromptTokens     int64   `json:"promptTokens"`
	CompletionTokens int64   `json:"completionTokens"`
	CachedTokens     int64   `json:"cachedTokens"`
	Cost             float64 `json:"cost"`

	RawModel     string     `json:"rawModel,omitempty"`
	Provider     string     `json:"provider,omitempty"`
	ConnectionID string     `json:"connectionId,omitempty"`
	AccountName  string     `json:"accountName,omitempty"`
	KeyName      string     `json:"keyName,omitempty"`
	APIKeyMasked string     `json:"apiKeyMasked,omitempty"`
	APIKeyKey    string     `json:"apiKeyKey,omitempty"`
	Endpoint     string     `json:"endpoint,omitempty"`
	LastUsed     *time.Time `json:"lastUsed,omitempty"`
}

// MinuteBucket is one minute of the last ten.
type MinuteBucket struct {
	Requests         int     `json:"requests"`
	PromptTokens     int64   `json:"promptTokens"`
	CompletionTokens int64   `json:"completionTokens"`
	Cost             float64 `json:"cost"`
}

// PeriodStats is the Usage page payload, from 9router getUsageStats
// (src/lib/db/repos/usageRepo.js).
type PeriodStats struct {
	TotalRequests         int                     `json:"totalRequests"`
	TotalPromptTokens     int64                   `json:"totalPromptTokens"`
	TotalCompletionTokens int64                   `json:"totalCompletionTokens"`
	TotalCachedTokens     int64                   `json:"totalCachedTokens"`
	TotalCost             float64                 `json:"totalCost"`
	ByProvider            map[string]*UsageBucket `json:"byProvider"`
	ByModel               map[string]*UsageBucket `json:"byModel"`
	ByAccount             map[string]*UsageBucket `json:"byAccount"`
	ByAPIKey              map[string]*UsageBucket `json:"byApiKey"`
	ByEndpoint            map[string]*UsageBucket `json:"byEndpoint"`
	Last10Minutes         []MinuteBucket          `json:"last10Minutes"`
	RecentRequests        []RecentRequest         `json:"recentRequests"`
	LiveUsage
}

// LiveUsage is what changes while requests run.
type LiveUsage struct {
	Pending        PendingUsage    `json:"pending"`
	ActiveRequests []ActiveRequest `json:"activeRequests"`
	ErrorProvider  string          `json:"errorProvider"`
}

// PendingUsage counts the calls in flight. Models are named like the keys of
// PeriodStats.ByModel: "model (provider)".
type PendingUsage struct {
	ByModel   map[string]int            `json:"byModel"`
	ByAccount map[string]map[string]int `json:"byAccount"`
}

// ActiveRequest is a model with calls in flight on one account.
type ActiveRequest struct {
	Model    string `json:"model"`
	Provider string `json:"provider"`
	Account  string `json:"account"`
	Count    int    `json:"count"`
}

// InFlight is one group of running upstream calls.
type InFlight struct {
	Provider, Model, ConnectionID string
	Count                         int
}

// Live describes the running calls; failed is the provider that just failed.
func (s *UsageService) Live(ctx context.Context, calls []InFlight, failed string) LiveUsage {
	out := LiveUsage{Pending: PendingUsage{ByModel: map[string]int{}, ByAccount: map[string]map[string]int{}},
		ActiveRequests: []ActiveRequest{}, ErrorProvider: failed}
	var accounts map[string]string
	for _, c := range calls {
		key := modelKey(c.Model, c.Provider)
		out.Pending.ByModel[key] += c.Count
		if c.ConnectionID == "" {
			continue
		}
		if accounts == nil {
			accounts = s.connNames(ctx)
		}
		if out.Pending.ByAccount[c.ConnectionID] == nil {
			out.Pending.ByAccount[c.ConnectionID] = map[string]int{}
		}
		out.Pending.ByAccount[c.ConnectionID][key] += c.Count
		out.ActiveRequests = append(out.ActiveRequests, ActiveRequest{Model: c.Model, Provider: c.Provider,
			Account: accountName(accounts, c.ConnectionID), Count: c.Count})
	}
	return out
}

// RecentRequest is one line of the "Recent requests" list.
type RecentRequest struct {
	ID               int64     `json:"id"`
	Timestamp        time.Time `json:"timestamp"`
	Provider         string    `json:"provider"`
	ProviderName     string    `json:"providerName"`
	Model            string    `json:"model"`
	Endpoint         string    `json:"endpoint"`
	Status           string    `json:"status"`
	PromptTokens     int64     `json:"promptTokens"`
	CompletionTokens int64     `json:"completionTokens"`
	CachedTokens     int64     `json:"cachedTokens"`
}

const recentRequestLimit = 20

// Recent lists the newest requests, repeats within a minute left out. Image
// requests carry no telling token counts, so each of them counts.
func (s *UsageService) Recent(ctx context.Context, keyID string) ([]RecentRequest, error) {
	recs, err := s.Repo.List(ctx, port.UsageFilter{APIKeyID: keyID, Limit: 100})
	if err != nil {
		return nil, err
	}
	nodes := s.nodeNames(ctx)
	out := []RecentRequest{}
	seen := map[string]bool{}
	for _, r := range recs {
		if !usage.IsImageEndpoint(r.Endpoint) {
			key := fmt.Sprintf("%s|%s|%d|%d|%d", r.Model, r.Provider, r.Tokens.Input(), r.Tokens.Completion, r.Timestamp.Unix()/60)
			if r.Tokens.Input()+r.Tokens.Completion == 0 || seen[key] {
				continue
			}
			seen[key] = true
		}
		out = append(out, RecentRequest{ID: r.ID, Timestamp: r.Timestamp, Provider: r.Provider, ProviderName: nodes[r.Provider],
			Model: r.Model, Endpoint: r.Endpoint, Status: r.StatusText(),
			PromptTokens: r.Tokens.Input(), CompletionTokens: r.Tokens.Completion, CachedTokens: r.Tokens.CacheRead})
		if len(out) == recentRequestLimit {
			break
		}
	}
	return out, nil
}

func modelKey(model, provider string) string {
	if provider == "" {
		return model
	}
	return model + " (" + provider + ")"
}

func accountName(names map[string]string, id string) string {
	if n := names[id]; n != "" {
		return n
	}
	return "Account " + shortID(id)
}

func shortID(id string) string {
	return id[:min(8, len(id))] + "..."
}

// PeriodStats totals a period and breaks it down by provider, model, account,
// API key and endpoint. keyID limits everything to one API key.
func (s *UsageService) PeriodStats(ctx context.Context, period, keyID string) (*PeriodStats, error) {
	if !UsagePeriods[period] {
		return nil, invalid("Invalid period")
	}
	type keyInfo struct{ name, masked string }
	keys := map[string]keyInfo{}
	if s.Names.Keys != nil {
		ks, err := s.Names.Keys.List(ctx)
		if err != nil {
			return nil, err
		}
		for _, k := range ks {
			keys[k.ID] = keyInfo{k.Name, connection.Mask(k.Key)}
		}
	}
	if _, ok := keys[keyID]; keyID != "" && !ok {
		return nil, errUnknownKey
	}
	groups, err := s.Repo.Totals(ctx, port.UsageFilter{Since: periodStart(period, s.now()), APIKeyID: keyID})
	if err != nil {
		return nil, err
	}
	accounts, nodes := s.connNames(ctx), s.nodeNames(ctx)

	st := &PeriodStats{ByProvider: map[string]*UsageBucket{}, ByModel: map[string]*UsageBucket{}, ByAccount: map[string]*UsageBucket{},
		ByAPIKey: map[string]*UsageBucket{}, ByEndpoint: map[string]*UsageBucket{}}
	add := func(m map[string]*UsageBucket, key string, g usage.Group, desc UsageBucket) {
		b := m[key]
		if b == nil {
			b = &desc
			m[key] = b
		}
		b.Requests += g.Requests
		b.PromptTokens += g.Tokens.Input()
		b.CompletionTokens += g.Tokens.Completion
		b.CachedTokens += g.Tokens.CacheRead
		b.Cost += g.Cost
		if b.LastUsed == nil || g.LastUsed.After(*b.LastUsed) {
			t := g.LastUsed
			b.LastUsed = &t
		}
	}
	for _, g := range groups {
		st.TotalRequests += g.Requests
		st.TotalPromptTokens += g.Tokens.Input()
		st.TotalCompletionTokens += g.Tokens.Completion
		st.TotalCachedTokens += g.Tokens.CacheRead
		st.TotalCost += g.Cost

		prov := g.Provider
		if n := nodes[prov]; n != "" {
			prov = n
		}
		add(st.ByProvider, g.Provider, g, UsageBucket{})
		add(st.ByModel, modelKey(g.Model, g.Provider), g, UsageBucket{RawModel: g.Model, Provider: prov})
		if g.ConnectionID != "" {
			acc := accountName(accounts, g.ConnectionID)
			add(st.ByAccount, fmt.Sprintf("%s (%s - %s)", g.Model, g.Provider, acc), g,
				UsageBucket{RawModel: g.Model, Provider: prov, ConnectionID: g.ConnectionID, AccountName: acc})
		}
		if g.APIKeyID == "" {
			add(st.ByAPIKey, "local-no-key|"+g.Model+"|"+g.Provider, g,
				UsageBucket{RawModel: g.Model, Provider: prov, KeyName: "Local (No API Key)", APIKeyKey: "local-no-key"})
		} else {
			k, ok := keys[g.APIKeyID]
			if !ok {
				k.name = "Deleted key " + shortID(g.APIKeyID)
			}
			add(st.ByAPIKey, g.APIKeyID+"|"+g.Model+"|"+g.Provider, g,
				UsageBucket{RawModel: g.Model, Provider: prov, KeyName: k.name, APIKeyMasked: k.masked, APIKeyKey: g.APIKeyID})
		}
		ep := g.Endpoint
		if ep == "" {
			ep = "Unknown"
		}
		add(st.ByEndpoint, ep+"|"+g.Model+"|"+g.Provider, g, UsageBucket{RawModel: g.Model, Provider: prov, Endpoint: ep})
	}
	if st.RecentRequests, err = s.Recent(ctx, keyID); err != nil {
		return nil, err
	}
	st.Last10Minutes, err = s.lastMinutes(ctx, keyID)
	return st, err
}

func (s *UsageService) lastMinutes(ctx context.Context, keyID string) ([]MinuteBucket, error) {
	out := make([]MinuteBucket, 10)
	start := s.now().Truncate(time.Minute).Add(-9 * time.Minute)
	minutes, err := s.Repo.Minutes(ctx, port.UsageFilter{Since: start, APIKeyID: keyID})
	for _, r := range minutes {
		if i := int(r.Start.Sub(start) / time.Minute); i >= 0 && i < len(out) {
			out[i].Requests += r.Requests
			out[i].PromptTokens += r.Tokens.Input()
			out[i].CompletionTokens += r.Tokens.Completion
			out[i].Cost += r.Cost
		}
	}
	return out, err
}

var errUnknownKey = errors.Join(shared.ErrNotFound, errors.New("Unknown keyId"))

// IsUnknownKey reports a keyId filter that names no key.
func IsUnknownKey(err error) bool { return errors.Is(err, errUnknownKey) }

// providerLabel is a provider's display name.
func (s *UsageService) providerLabel(nodes map[string]string, id string) string {
	if n := nodes[id]; n != "" {
		return n
	}
	if s.Names.Catalog != nil {
		if p, ok := s.Names.Catalog.Lookup(id); ok && strings.TrimSpace(p.Name) != "" {
			return p.Name
		}
	}
	return id
}
