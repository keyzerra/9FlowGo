package autoping

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// slotGrace is how late a slot may still fire (the process was down or busy).
const slotGrace = 30 * time.Minute

// schedule fires pings at fixed local times: the anchor, then every window
// (9router quotaPingSchedule.js).
type schedule struct {
	hour, minute int
	loc          *time.Location
	window       time.Duration
	slots        int
}

var anchorRe = regexp.MustCompile(`^(\d{1,2}):(\d{2})$`)

// number accepts a JSON number or numeric string within [lo, hi].
func number(v any, def, lo, hi float64) float64 {
	n, ok := v.(float64)
	if s, isStr := v.(string); isStr {
		var err error
		n, err = strconv.ParseFloat(strings.TrimSpace(s), 64)
		ok = err == nil
	}
	if !ok || math.IsNaN(n) {
		return def
	}
	return math.Min(hi, math.Max(lo, n))
}

// parseSchedule returns nil for an absent, disabled or malformed schedule.
func parseSchedule(raw json.RawMessage) *schedule {
	var in struct {
		Enabled  bool   `json:"enabled"`
		Anchor   string `json:"anchor"`
		Timezone string `json:"timezone"`
		Window   any    `json:"windowHours"`
		Slots    any    `json:"slotsPerDay"`
	}
	if len(raw) == 0 || json.Unmarshal(raw, &in) != nil || !in.Enabled {
		return nil
	}
	s := &schedule{hour: 9, minute: 30, loc: time.Local}
	if m := anchorRe.FindStringSubmatch(strings.TrimSpace(in.Anchor)); m != nil {
		h, _ := strconv.Atoi(m[1])
		mi, _ := strconv.Atoi(m[2])
		if h <= 23 && mi <= 59 {
			s.hour, s.minute = h, mi
		}
	}
	if in.Timezone != "" {
		if loc, err := time.LoadLocation(in.Timezone); err == nil {
			s.loc = loc
		}
	}
	hours := number(in.Window, 5, 0.5, 24)
	s.window = time.Duration(hours * float64(time.Hour))
	s.slots = int(math.Round(number(in.Slots, 3, 1, math.Max(1, math.Floor(24/hours)))))
	return s
}

// dueSlot is the key of the latest slot that is due and not stale, or "".
func (s *schedule) dueSlot(now time.Time) string {
	key, latest := "", time.Time{}
	local := now.In(s.loc)
	for day := -1; day <= 0; day++ {
		first := time.Date(local.Year(), local.Month(), local.Day()+day, s.hour, s.minute, 0, 0, s.loc)
		for i := 0; i < s.slots; i++ {
			at := first.Add(time.Duration(i) * s.window)
			if !at.After(now) && now.Sub(at) <= slotGrace && !at.Before(latest) {
				key, latest = fmt.Sprintf("%s#%d", first.Format("2006-01-02"), i), at
			}
		}
	}
	return key
}
