// Package autoping keeps the 5-hour quota window of opted-in Claude and Codex
// accounts running, by sending a tiny request right after a reset or at fixed
// times of day (9router src/shared/services/quotaAutoPing.js).
package autoping

import (
	"context"
	"encoding/json"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/connection"
	"github.com/keyzerra/9FlowGo/internal/domain/settings"
)

const (
	tick            = time.Minute
	pingLead        = 5 * time.Second
	refreshAhead    = 5 * time.Minute
	failureCooldown = 15 * time.Minute

	// StateOption is the connection option holding what was already pinged.
	StateOption = "autoPingState"
)

type provider struct {
	id       string
	settings func(settings.Settings) *settings.AutoPing
	quotaKey string
	model    string
	body     map[string]any
	// slides: the window is inactive while its reset time keeps moving, so a
	// moved reset time (not a passed one) asks for a ping.
	slides            bool
	drift             time.Duration
	minInterval       time.Duration
	skipWhenExhausted bool
}

var providers = []provider{
	{
		id: "claude", settings: func(s settings.Settings) *settings.AutoPing { return s.ClaudeAutoPing },
		quotaKey: "session (5h)", model: "claude-haiku-4-5-20251001",
		body: map[string]any{"max_tokens": 1, "messages": []any{map[string]any{"role": "user", "content": "hi"}}},
	},
	{
		id: "codex", settings: func(s settings.Settings) *settings.AutoPing { return s.CodexAutoPing },
		quotaKey: "session", model: "gpt-5.6-terra",
		body: map[string]any{
			"input": []any{map[string]any{"type": "message", "role": "user",
				"content": []any{map[string]any{"type": "input_text", "text": "hi"}}}},
			"instructions": "Reply with OK.", "reasoning": map[string]any{"effort": "none", "summary": "auto"},
			"store": false, "stream": true,
		},
		slides: true, drift: 30 * time.Second, minInterval: 10 * time.Minute, skipWhenExhausted: true,
	},
}

// Accounts sends requests with one stored account.
type Accounts interface {
	// EnsureFresh renews the account's access token when it is about to expire.
	EnsureFresh(ctx context.Context, connID string) error
	// SendAs sends a provider-format body and reads the answer to its end.
	SendAs(ctx context.Context, connID, model string, body map[string]any) error
}

// Service is the scheduler.
type Service struct {
	Settings    port.SettingsRepository
	Connections port.ConnectionRepository
	Accounts    Accounts
	Quota       func(ctx context.Context, connID string) (map[string]any, error)
	Clock       port.Clock
	Logger      *slog.Logger

	resets   map[string]time.Time // last reset time seen, by connection
	failures map[string]time.Time
}

// Run ticks until ctx ends. A tick with nothing enabled only reads settings.
func (s *Service) Run(ctx context.Context) {
	t := time.NewTicker(tick)
	defer t.Stop()
	for {
		s.Tick(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Tick checks every opted-in account once. It is not safe for concurrent use.
func (s *Service) Tick(ctx context.Context) {
	if s.resets == nil {
		s.resets, s.failures = map[string]time.Time{}, map[string]time.Time{}
	}
	st, err := s.Settings.Get(ctx)
	if err != nil {
		s.Logger.Warn("auto-ping: read settings", "error", err)
		return
	}
	for _, p := range providers {
		cfg := p.settings(st)
		if cfg == nil || (len(cfg.Connections) == 0 && len(cfg.Schedules) == 0) {
			continue
		}
		conns, err := s.Connections.ListByProvider(ctx, p.id)
		if err != nil {
			s.Logger.Warn("auto-ping: list accounts", "provider", p.id, "error", err)
			continue
		}
		for _, c := range conns {
			sch, reactive := parseSchedule(cfg.Schedules[c.ID]), cfg.Connections[c.ID]
			if !c.Active || c.AuthType != connection.AuthOAuth || (!reactive && sch == nil) {
				continue
			}
			cctx, cancel := context.WithTimeout(ctx, time.Minute)
			sent, err := s.check(cctx, p, c, sch, reactive)
			cancel()
			switch {
			case err != nil:
				s.failures[c.ID] = s.Clock.Now()
				s.Logger.Warn("auto-ping failed", "provider", p.id, "connection", c.ID, "error", err)
			case sent:
				delete(s.failures, c.ID)
				s.Logger.Info("auto-ping sent", "provider", p.id, "connection", c.ID)
			}
		}
	}
}

// state is stored on the connection so a restart does not ping twice.
type state struct {
	ResetKey string    `json:"resetKey,omitempty"`
	SlotKey  string    `json:"slotKey,omitempty"`
	At       time.Time `json:"at"`
}

func (s *Service) check(ctx context.Context, p provider, c *connection.Connection, sch *schedule, reactive bool) (bool, error) {
	now := s.Clock.Now()
	cached := s.resets[c.ID]
	if sch == nil && !p.slides && !cached.IsZero() && now.Before(cached.Add(-refreshAhead)) {
		return false, nil
	}
	if at, ok := s.failures[c.ID]; ok && now.Sub(at) < failureCooldown {
		return false, nil
	}
	if err := s.Accounts.EnsureFresh(ctx, c.ID); err != nil {
		return false, err
	}
	usage, err := s.Quota(ctx, c.ID)
	if err != nil {
		return false, err
	}
	quotas := map[string]quota{}
	raw, _ := json.Marshal(usage["quotas"])
	_ = json.Unmarshal(raw, &quotas)
	q := quotas[p.quotaKey]
	reset := q.reset()
	if !reset.IsZero() {
		s.resets[c.ID] = reset
	}
	if p.skipWhenExhausted {
		for name, other := range quotas {
			if !strings.Contains(strings.ToLower(name), "session") && other.exhausted() {
				return false, nil
			}
		}
	}
	if q.exhausted() {
		return false, nil
	}

	var done state
	_ = json.Unmarshal([]byte(c.Options[StateOption]), &done)
	recent := p.minInterval > 0 && now.Sub(done.At) < p.minInterval
	slot := ""
	if sch != nil {
		slot = sch.dueSlot(now)
	}
	target := reset
	if slot != "" && slot != done.SlotKey {
		if recent {
			return false, nil
		}
		done.SlotKey = slot
	} else {
		if !reactive || reset.IsZero() {
			return false, nil
		}
		// A tick can miss the short lead before a reset and see the next one:
		// catch up on the deadline seen last, unless it was pinged.
		if !p.slides && !cached.IsZero() && done.ResetKey != resetKey(cached) && !now.Before(cached.Add(-pingLead)) {
			target = cached
		}
		due := !now.Before(target.Add(-pingLead))
		if p.slides {
			due = !cached.IsZero() && reset.Sub(cached) >= p.drift
		}
		if !due || recent || done.ResetKey == resetKey(target) {
			return false, nil
		}
	}
	if !target.Equal(reset) {
		s.resets[c.ID] = target // retried after the cooldown if sending fails
	}
	if err := s.Accounts.SendAs(ctx, c.ID, p.model, p.body); err != nil {
		return false, err
	}
	if !reset.IsZero() {
		s.resets[c.ID] = reset
		done.ResetKey = resetKey(target)
	}
	done.At = now
	fresh, err := s.Connections.Get(ctx, c.ID)
	if err != nil {
		return true, err
	}
	if fresh.Options == nil {
		fresh.Options = map[string]string{}
	}
	b, _ := json.Marshal(done)
	fresh.Options[StateOption] = string(b)
	return true, s.Connections.Save(ctx, fresh)
}

// resetKey names a window by its reset minute: providers jitter by seconds.
func resetKey(t time.Time) string { return t.UTC().Truncate(time.Minute).Format(time.RFC3339) }

type quota struct {
	ResetAt   any  `json:"resetAt"`
	Unlimited bool `json:"unlimited"`
	Remaining any  `json:"remaining"`
	Used      any  `json:"used"`
	Total     any  `json:"total"`
}

func (q quota) reset() time.Time {
	s, _ := q.ResetAt.(string)
	t, _ := time.Parse(time.RFC3339Nano, s)
	return t
}

func (q quota) exhausted() bool {
	if q.Unlimited {
		return false
	}
	if r, ok := finite(q.Remaining); ok {
		return r <= 0
	}
	used, ok1 := finite(q.Used)
	total, ok2 := finite(q.Total)
	return ok1 && ok2 && total > 0 && used >= total
}

func finite(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(n), 64)
		return f, err == nil
	}
	return 0, false
}
