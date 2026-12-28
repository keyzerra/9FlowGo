// Package usage models token usage, pricing and cost.
package usage

import (
	"strings"
	"time"
)

// TokenUsage counts tokens of one request.
type TokenUsage struct {
	Prompt     int64
	Completion int64
	CacheRead  int64
	CacheWrite int64
	// CacheWrite1h is the part of CacheWrite kept for an hour (Anthropic),
	// which costs twice the input price. It only matters for the cost.
	CacheWrite1h int64
	// Reasoning is the part of Completion spent on thinking, when known.
	Reasoning int64
}

// Total returns prompt + completion tokens.
func (u TokenUsage) Total() int64 { return u.Prompt + u.Completion }

// Input is the whole prompt. Prompt leaves cache tokens out; the dashboard and
// key limits count them, as 9router does.
func (u TokenUsage) Input() int64 { return u.Prompt + u.CacheRead + u.CacheWrite }

// Pricing is USD per one million tokens.
type Pricing struct {
	Input      float64
	Output     float64
	CacheRead  float64
	CacheWrite float64
	// Reasoning is shown in the price editor; reasoning tokens are part of the
	// completion here and bill at Output.
	Reasoning float64
	// Long is the price of requests whose whole prompt exceeds a threshold.
	Long *LongContext `json:",omitempty"`
}

// LongContext is a long-prompt price tier.
type LongContext struct {
	Threshold int64
	Pricing
}

// Cost computes the USD cost of u under p. Cache tokens fall back to the input
// price when no dedicated cache price is set.
func (p Pricing) Cost(u TokenUsage) float64 {
	if p.Long != nil && u.Input() > p.Long.Threshold {
		return p.Long.Pricing.Cost(u)
	}
	cr, cw := p.CacheRead, p.CacheWrite
	if cr == 0 {
		cr = p.Input
	}
	if cw == 0 {
		cw = p.Input
	}
	const perM = 1_000_000.0
	hour := min(u.CacheWrite, u.CacheWrite1h)
	return (float64(u.Prompt)*p.Input + float64(u.Completion)*p.Output +
		float64(u.CacheRead)*cr + float64(u.CacheWrite-hour)*cw + float64(hour)*2*p.Input) / perM
}

// Record is an append-only usage entry (emitted as the RequestCompleted event).
type Record struct {
	ID           int64
	Timestamp    time.Time
	Provider     string
	Model        string
	ConnectionID string
	APIKeyID     string
	Endpoint     string
	Status       int
	Tokens       TokenUsage
	Cost         float64
	LatencyMs    int64
	Stream       bool
}

// Imported is a record taken over from 9router.
type Imported struct {
	Record
	// APIKey is the client key that made the request; the importer turns it
	// into APIKeyID and never stores it.
	APIKey string
	// ImportKey names the source row.
	ImportKey string
}

// IsImageEndpoint reports image generation, whose requests count even when the
// provider reports no tokens.
func IsImageEndpoint(endpoint string) bool {
	return strings.TrimPrefix(endpoint, "/api") == "/v1/images/generations"
}

// Countable reports whether the request belongs in the usage history: one
// without any tokens tells nothing.
func (r Record) Countable() bool {
	return r.Tokens.Input()+r.Tokens.Completion > 0 || IsImageEndpoint(r.Endpoint)
}

// StatusText is the status as 9router writes it.
func (r Record) StatusText() string {
	if r.Status >= 400 {
		return "error"
	}
	switch strings.TrimPrefix(r.Endpoint, "/api") {
	case "/v1/embeddings", "/v1/images/generations", "/v1/systemone":
		return "success"
	}
	return "ok"
}

// Group sums the records that share provider, model, account, key and endpoint.
type Group struct {
	Provider, Model, ConnectionID, APIKeyID, Endpoint string

	Requests int
	Tokens   TokenUsage
	Cost     float64
	LastUsed time.Time
}

// Hour is the sum of the requests in one hour, or a shorter time from Start.
type Hour struct {
	Start    time.Time
	Requests int
	Tokens   TokenUsage
	Cost     float64
}

// Detail describes one chat attempt for the Details tab, failed ones included.
// Prompts and answers are never part of it.
type Detail struct {
	ID           string
	Timestamp    time.Time
	Provider     string
	Model        string
	ConnectionID string
	Endpoint     string
	Status       int
	Stream       bool
	Tokens       TokenUsage
	TTFTMs       int64
	LatencyMs    int64
	Pxpipe       string // JSON summary, "" when pxpipe did not run
}
