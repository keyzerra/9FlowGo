package routing

import "sync"

// ComboStrategy orders combo members.
type ComboStrategy string

const (
	ComboFallback   ComboStrategy = "fallback"    // always in the declared order
	ComboRoundRobin ComboStrategy = "round-robin" // rotate the starting member
	ComboSmart      ComboStrategy = "smart"       // a router model picks the best member
	ComboFusion     ComboStrategy = "fusion"      // panel answers in parallel, a judge fuses them
	ComboFastest    ComboStrategy = "fastest"     // the member that answered fastest lately (9FlowGo only)
)

// Valid reports whether s is a known combo strategy (empty = inherit).
func (s ComboStrategy) Valid() bool {
	switch s {
	case "", ComboFallback, ComboRoundRobin, ComboSmart, ComboFusion, ComboFastest:
		return true
	}
	return false
}

// OrderByChoice moves choice to the front, keeping the rest in order.
func OrderByChoice(members []string, choice string) []string {
	out := make([]string, 0, len(members))
	found := false
	for _, m := range members {
		if m == choice {
			found = true
			continue
		}
		out = append(out, m)
	}
	if !found {
		return append([]string(nil), members...)
	}
	return append([]string{choice}, out...)
}

// ComboPlanner orders combo members. It owns the in-memory rotation state that
// the JS version kept in a module-level Map.
type ComboPlanner struct {
	mu    sync.Mutex
	state map[string]rotation
}

type rotation struct {
	index int
	count int
}

// NewComboPlanner returns a planner with empty rotation state.
func NewComboPlanner() *ComboPlanner { return &ComboPlanner{state: map[string]rotation{}} }

// Order returns the members in the order they should be tried.
// With round-robin, the same starting member is used for stickyLimit requests
// before moving to the next one.
func (p *ComboPlanner) Order(comboName string, members []string, strategy ComboStrategy, stickyLimit int) []string {
	if len(members) <= 1 || strategy != ComboRoundRobin {
		return append([]string(nil), members...)
	}
	if stickyLimit < 1 {
		stickyLimit = 1
	}
	p.mu.Lock()
	defer p.mu.Unlock()

	st := p.state[comboName]
	idx := st.index % len(members)
	out := make([]string, 0, len(members))
	out = append(out, members[idx:]...)
	out = append(out, members[:idx]...)

	if st.count+1 >= stickyLimit {
		p.state[comboName] = rotation{index: (idx + 1) % len(members)}
	} else {
		p.state[comboName] = rotation{index: idx, count: st.count + 1}
	}
	return out
}

// Reset clears rotation state for one combo (or all when name is empty).
func (p *ComboPlanner) Reset(comboName string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if comboName == "" {
		p.state = map[string]rotation{}
		return
	}
	delete(p.state, comboName)
}
