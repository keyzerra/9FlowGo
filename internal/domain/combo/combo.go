// Package combo holds the Combo aggregate: an ordered list of model references
// (or other combo names) tried one after another, or fused in parallel.
package combo

import (
	"fmt"
	"strings"
	"time"

	"github.com/keyzerra/9FlowGo/internal/domain/routing"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// Config holds strategy-specific settings.
type Config struct {
	// RouterModel is the System One model that answers "which member fits this
	// request?" (smart strategy); empty = the built-in default.
	RouterModel string `json:"routerModel,omitempty"`
	// SmartPolicy: smart | strict | per-turn | smart-switch-70 | smart-switch-90 | custom.
	SmartPolicy         string  `json:"smartPolicy,omitempty"`
	ConfidenceThreshold float64 `json:"confidenceThreshold,omitempty"`
	// SessionSticky false re-evaluates every turn; nil keeps the default (on).
	SessionSticky *bool `json:"sessionSticky,omitempty"`
	// JudgeModel fuses panel answers (fusion strategy); defaults to the first member.
	JudgeModel string `json:"judgeModel,omitempty"`
	// MinPanel answers required before stragglers get StragglerGraceMs (fusion).
	MinPanel           int `json:"minPanel,omitempty"`
	StragglerGraceMs   int `json:"stragglerGraceMs,omitempty"`
	PanelHardTimeoutMs int `json:"panelHardTimeoutMs,omitempty"`
}

// Combo is the aggregate root.
type Combo struct {
	ID       string
	Name     string
	Models   []string
	Strategy routing.ComboStrategy // empty = use global setting
	// Kind is the media kind of a media combo (webSearch, tts, ...); empty
	// or "llm" is a chat combo.
	Kind      string
	Config    Config
	CreatedAt time.Time
	UpdatedAt time.Time
}

// Kinds are the accepted combo kinds (9router MEDIA_PROVIDER_KINDS + llm).
var Kinds = map[string]bool{"": true, "llm": true, "embedding": true, "image": true, "imageToText": true,
	"tts": true, "stt": true, "webSearch": true, "webFetch": true, "video": true, "music": true, "systemone": true}

// LLM reports whether the combo is a chat combo.
func (c *Combo) LLM() bool { return c.Kind == "" || c.Kind == "llm" }

// SetKind changes the combo kind.
func (c *Combo) SetKind(kind string) error {
	kind = strings.TrimSpace(kind)
	if !Kinds[kind] {
		return fmt.Errorf("%w: unknown combo kind %q", shared.ErrInvalid, kind)
	}
	if kind == "llm" {
		kind = ""
	}
	c.Kind = kind
	return nil
}

// NewWithKind builds a combo of the given kind.
func NewWithKind(id, name, kind string, models []string, strategy routing.ComboStrategy, now time.Time) (*Combo, error) {
	c := &Combo{ID: id, CreatedAt: now}
	if err := c.SetKind(kind); err != nil {
		return nil, err
	}
	if err := c.Update(name, models, strategy, now); err != nil {
		return nil, err
	}
	return c, nil
}

// New validates and builds a combo.
func New(id, name string, models []string, strategy routing.ComboStrategy, now time.Time) (*Combo, error) {
	c := &Combo{ID: id, CreatedAt: now}
	if err := c.Update(name, models, strategy, now); err != nil {
		return nil, err
	}
	return c, nil
}

// Update changes the combo while enforcing invariants.
func (c *Combo) Update(name string, models []string, strategy routing.ComboStrategy, now time.Time) error {
	name = strings.TrimSpace(name)
	if name == "" || strings.Contains(name, "/") {
		return fmt.Errorf("%w: combo name must be non-empty and contain no '/'", shared.ErrInvalid)
	}
	// A combo may be empty (the dashboard fills it later), repeat a model or
	// name itself: requests skip members that are already being expanded.
	cleaned := make([]string, 0, len(models))
	for _, m := range models {
		if m = strings.TrimSpace(m); m != "" {
			cleaned = append(cleaned, m)
		}
	}
	if !strategy.Valid() {
		return fmt.Errorf("%w: unsupported combo strategy %q", shared.ErrInvalid, strategy)
	}
	c.Name, c.Models, c.Strategy, c.UpdatedAt = name, cleaned, strategy, now
	return nil
}

// Configure sets the strategy and its settings.
func (c *Combo) Configure(strategy routing.ComboStrategy, cfg Config, now time.Time) error {
	if !strategy.Valid() {
		return fmt.Errorf("%w: unsupported combo strategy %q", shared.ErrInvalid, strategy)
	}
	if cfg.ConfidenceThreshold < 0 || cfg.ConfidenceThreshold > 1 {
		return fmt.Errorf("%w: confidenceThreshold must be within 0..1", shared.ErrInvalid)
	}
	if cfg.MinPanel < 0 || cfg.StragglerGraceMs < 0 || cfg.PanelHardTimeoutMs < 0 {
		return fmt.Errorf("%w: fusion tuning values must be >= 0", shared.ErrInvalid)
	}
	cfg.RouterModel, cfg.JudgeModel = strings.TrimSpace(cfg.RouterModel), strings.TrimSpace(cfg.JudgeModel)
	c.Strategy, c.Config, c.UpdatedAt = strategy, cfg, now
	return nil
}

// FusionTuning returns the fusion timings for a panel, defaults applied. A
// quorum is at least two answers.
func (c Config) FusionTuning(panel int) (minPanel int, grace, hard time.Duration) {
	minPanel, grace, hard = min(max(2, c.MinPanel), panel), 8*time.Second, 90*time.Second
	if c.StragglerGraceMs > 0 {
		grace = time.Duration(c.StragglerGraceMs) * time.Millisecond
	}
	if c.PanelHardTimeoutMs > 0 {
		hard = time.Duration(c.PanelHardTimeoutMs) * time.Millisecond
	}
	return
}
