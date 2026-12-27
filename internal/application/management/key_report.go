package management

import (
	"context"
	"sort"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/port"
)

// KeyReport is what the holder of an API key sees of its usage. It leaves out
// the accounts behind the models.
type KeyReport struct {
	Period           string          `json:"period"`
	Requests         int             `json:"requests"`
	PromptTokens     int64           `json:"promptTokens"`
	CompletionTokens int64           `json:"completionTokens"`
	Cost             float64         `json:"cost"`
	Chart            []ChartBucket   `json:"chart"`
	Models           []KeyModelUsage `json:"models"`
	Recent           []KeyRequest    `json:"recent"`
}

type KeyModelUsage struct {
	Model    string  `json:"model"`
	Requests int     `json:"requests"`
	Tokens   int64   `json:"tokens"`
	Cost     float64 `json:"cost"`
}

type KeyRequest struct {
	At               time.Time `json:"at"`
	Model            string    `json:"model"`
	PromptTokens     int64     `json:"promptTokens"`
	CompletionTokens int64     `json:"completionTokens"`
	Cost             float64   `json:"cost"`
}

const keyRecent = 50

// KeyReport sums up one key. keyID must name one: a filter without it would
// match the requests of every key.
func (s *UsageService) KeyReport(ctx context.Context, keyID, period string) (*KeyReport, error) {
	if keyID == "" {
		return nil, invalid("keyId is required")
	}
	if !UsagePeriods[period] {
		return nil, invalid("Invalid period")
	}
	now := s.now()
	recs, err := s.Repo.List(ctx, port.UsageFilter{APIKeyID: keyID, Since: periodStart(period, now)})
	if err != nil {
		return nil, err
	}
	out := &KeyReport{Period: period, Chart: chartOf(single(recs), period, now), Models: []KeyModelUsage{}, Recent: []KeyRequest{}}
	byModel := map[string]*KeyModelUsage{}
	for i, r := range recs { // newest first
		name, in := r.Provider+"/"+r.Model, r.Tokens.Input()
		out.Requests++
		out.PromptTokens += in
		out.CompletionTokens += r.Tokens.Completion
		out.Cost += r.Cost
		m := byModel[name]
		if m == nil {
			m = &KeyModelUsage{Model: name}
			byModel[name] = m
		}
		m.Requests++
		m.Tokens += in + r.Tokens.Completion
		m.Cost += r.Cost
		if i < keyRecent {
			out.Recent = append(out.Recent, KeyRequest{At: r.Timestamp, Model: name, PromptTokens: in, CompletionTokens: r.Tokens.Completion, Cost: r.Cost})
		}
	}
	for _, m := range byModel {
		out.Models = append(out.Models, *m)
	}
	sort.Slice(out.Models, func(i, j int) bool {
		a, b := out.Models[i], out.Models[j]
		if a.Requests != b.Requests {
			return a.Requests > b.Requests
		}
		return a.Model < b.Model
	})
	return out, nil
}
