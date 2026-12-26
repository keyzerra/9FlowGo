package routing

import (
	"sort"
	"time"

	"github.com/keyzerra/9FlowGo/internal/domain/connection"
)

// AccountStrategy picks among healthy connections of one provider.
type AccountStrategy string

const (
	FillFirst  AccountStrategy = "fill-first"  // lowest priority number first
	RoundRobin AccountStrategy = "round-robin" // rotate, staying on one account for StickyLimit uses
)

// Selection is the outcome of AccountSelector.Pick.
type Selection struct {
	Connection *connection.Connection
	// Sticky tells the caller whether RecordUse should increment (true) or reset (false).
	Sticky bool
	// Available is how many eligible connections remained.
	Available int

	// When Connection is nil:
	AllLocked  bool      // every candidate is in cooldown for this model
	RetryAfter time.Time // earliest unlock time (AllLocked only)
	LastError  string
	LastStatus int // status of that error
}

// AccountSelector chooses a connection for (provider, model).
type AccountSelector struct{}

// Pick selects a connection. excluded holds IDs already tried in this request.
func (AccountSelector) Pick(conns []*connection.Connection, model string, excluded map[string]bool,
	strategy AccountStrategy, stickyLimit int, now time.Time) Selection {

	var available, locked []*connection.Connection
	triedOpen := false // tried in this request, yet not in cooldown
	for _, c := range conns {
		if !c.Active {
			continue
		}
		if c.IsLockedFor(model, now) {
			locked = append(locked, c)
			continue
		}
		if excluded[c.ID] {
			triedOpen = true
			continue
		}
		available = append(available, c)
	}

	if len(available) == 0 {
		var earliest time.Time
		var lastErr string
		var lastStatus int
		for _, c := range locked {
			if until, ok := c.EarliestLockUntil(model, now); ok && (earliest.IsZero() || until.Before(earliest)) {
				earliest, lastErr, lastStatus = until, c.LastError, c.LastErrorStatus
			}
		}
		return Selection{AllLocked: !earliest.IsZero() && !triedOpen, RetryAfter: earliest, LastError: lastErr, LastStatus: lastStatus}
	}

	sort.SliceStable(available, func(i, j int) bool { return available[i].Priority < available[j].Priority })

	if strategy != RoundRobin {
		return Selection{Connection: available[0], Available: len(available)}
	}

	if stickyLimit <= 0 {
		stickyLimit = 3
	}
	// Current = most recently used account.
	var current *connection.Connection
	for _, c := range available {
		if c.LastUsedAt != nil && (current == nil || c.LastUsedAt.After(*current.LastUsedAt)) {
			current = c
		}
	}
	if current != nil && current.ConsecutiveUseCount < stickyLimit {
		return Selection{Connection: current, Sticky: true, Available: len(available)}
	}
	// Otherwise the least recently used; never-used accounts first (by priority).
	oldest := available[0]
	for _, c := range available[1:] {
		switch {
		case oldest.LastUsedAt == nil:
			// keep: never used beats used, priority order already applied
		case c.LastUsedAt == nil:
			oldest = c
		case c.LastUsedAt.Before(*oldest.LastUsedAt):
			oldest = c
		}
	}
	return Selection{Connection: oldest, Available: len(available)}
}
