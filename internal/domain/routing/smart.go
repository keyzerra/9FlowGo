package routing

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Smart policy modes.
const (
	SmartAdaptive = "smart-switch"
	SmartStrict   = "strict"
	SmartPerTurn  = "per-turn"
)

// SmartPolicy controls how a smart combo uses its router model.
//   - adaptive (default): consult the router each turn, but keep the session's
//     current model unless the router is confident (>= threshold) the task changed.
//   - strict: once a session has a model, never consult the router again.
//   - per-turn: consult every turn, no session stickiness.
type SmartPolicy struct {
	Mode      string
	Threshold float64
}

// ParseSmartPolicy mirrors the policies of open-sse/services/combo.js. sticky
// false means per-turn whatever the policy says; nil means unset.
func ParseSmartPolicy(policy string, threshold float64, sticky *bool) SmartPolicy {
	p := strings.ToLower(policy)
	sp := SmartPolicy{Mode: SmartAdaptive, Threshold: 0.8}
	switch {
	case p == "smart-switch-70":
		sp.Threshold = 0.7
	case p == "smart-switch-90":
		sp.Threshold = 0.9
	case threshold > 0 && (p == "" || p == "smart" || p == "custom" || strings.HasPrefix(p, "smart-switch")):
		sp.Threshold = threshold
	case p == SmartStrict:
		sp.Mode = SmartStrict
	}
	if p == SmartPerTurn || sticky != nil && !*sticky {
		sp.Mode = SmartPerTurn
	}
	return sp
}

// SmartDecision is the router model's answer.
type SmartDecision struct {
	Choice        string
	Confidence    *float64 // nil when the router gave none
	Probabilities map[string]float64
}

// ConfidenceText renders the confidence for the console.
func (d *SmartDecision) ConfidenceText() string {
	if d.Confidence == nil {
		return "N/A"
	}
	return strconv.FormatFloat(*d.Confidence, 'g', -1, 64)
}

// order puts the choice first and the rest by descending probability.
func (d *SmartDecision) order(members []string) []string {
	out := OrderByChoice(members, d.Choice)
	slices.SortStableFunc(out[1:], func(a, b string) int { return cmp.Compare(d.Probabilities[b], d.Probabilities[a]) })
	return out
}

// PlanSmart decides the member order. sticky is the session's current model
// ("" when none), decision is nil when the router was not consulted or gave no
// answer. chosen is the picked model, "" when the declared order is used.
func PlanSmart(members []string, sticky string, decision *SmartDecision, p SmartPolicy) (order []string, chosen string) {
	usable := decision != nil && slices.Contains(members, decision.Choice)
	if sticky != "" {
		if usable && decision.Choice != sticky && decision.Confidence != nil && *decision.Confidence >= p.Threshold {
			return decision.order(members), decision.Choice
		}
		return OrderByChoice(members, sticky), sticky
	}
	if usable && (decision.Confidence == nil || *decision.Confidence >= p.Threshold) {
		return decision.order(members), decision.Choice
	}
	return slices.Clone(members), ""
}

// NeedsRouter reports whether the router model must be consulted.
func (p SmartPolicy) NeedsRouter(sticky string) bool {
	return p.Mode != SmartStrict || sticky == ""
}

// StickySessions remembers which combo member serves a session.
type StickySessions struct {
	mu  sync.Mutex
	ttl time.Duration
	m   map[string]stickyEntry
}

type stickyEntry struct {
	model string
	until time.Time
}

func NewStickySessions(ttl time.Duration) *StickySessions {
	return &StickySessions{ttl: ttl, m: map[string]stickyEntry{}}
}

// Get returns the session's model while it is still a member, and keeps the
// session alive for another ttl.
func (s *StickySessions) Get(combo, session string, members []string, now time.Time) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := combo + "\x00" + session
	e, ok := s.m[k]
	if !ok {
		return ""
	}
	if now.After(e.until) || !slices.Contains(members, e.model) {
		delete(s.m, k)
		return ""
	}
	s.m[k] = stickyEntry{model: e.model, until: now.Add(s.ttl)}
	return e.model
}

func (s *StickySessions) Set(combo, session, model string, now time.Time) {
	if session == "" || model == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.m) > 10000 { // bound memory: drop expired entries
		for k, e := range s.m {
			if now.After(e.until) {
				delete(s.m, k)
			}
		}
	}
	s.m[combo+"\x00"+session] = stickyEntry{model: model, until: now.Add(s.ttl)}
}

// Clear removes every session of combo (or all when combo is empty).
func (s *StickySessions) Clear(combo string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k := range s.m {
		if combo == "" || strings.HasPrefix(k, combo+"\x00") {
			delete(s.m, k)
		}
	}
}

// Forget removes one session's sticky model.
func (s *StickySessions) Forget(combo, session string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.m, combo+"\x00"+session)
}
