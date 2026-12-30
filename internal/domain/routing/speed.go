package routing

import (
	"cmp"
	"slices"
	"sync"
	"time"
)

const (
	speedAnswer    = 300              // tokens of the answer that speeds are compared by
	speedMinTokens = 50               // a shorter answer says nothing about the writing speed
	speedWeight    = 0.3              // of the newest measurement
	speedFresh     = time.Hour        // an older measurement is worth another try
	speedRest      = time.Minute      // a model that failed waits behind the others
	speedMinGap    = 2 * time.Second  // a conversation does not move for less
	speedPerToken  = time.Second / 80 // assumed until measured
)

// Speeds remembers how fast models answered, for the "fastest" combo strategy.
// It lives in memory: after a restart the models are measured again.
type Speeds struct {
	mu sync.Mutex
	m  map[string]*speed
}

type speed struct {
	first, perToken   float64 // moving averages, in nanoseconds; 0 = not measured
	streamed          bool    // measured on streams, which show both parts
	at, tried, failed time.Time
}

// SpeedSample is one finished answer.
type SpeedSample struct {
	First  time.Duration // until the first text; 0 when the answer came in one piece
	Total  time.Duration
	Tokens int64
}

func NewSpeeds() *Speeds { return &Speeds{m: map[string]*speed{}} }

func (s *Speeds) of(key string) *speed {
	v := s.m[key]
	if v == nil {
		v = &speed{}
		s.m[key] = v
	}
	return v
}

func average(old float64, v time.Duration) float64 {
	n := max(float64(v), 1)
	if old == 0 {
		return n
	}
	return old + speedWeight*(n-old)
}

// Add records an answer of the model key.
func (s *Speeds) Add(key string, x SpeedSample, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v := s.of(key)
	long := x.Tokens >= speedMinTokens
	if x.First > 0 && !v.streamed {
		v.first, v.perToken, v.streamed = 0, 0, true // better than what one-piece answers told
	}
	switch {
	case x.First > 0:
		v.first = average(v.first, x.First)
		if long {
			v.perToken = average(v.perToken, (x.Total-x.First)/time.Duration(x.Tokens))
		}
	case v.streamed: // in one piece: says less than the streams did
	case long: // the start is not visible, so it counts as writing
		v.perToken = average(v.perToken, x.Total/time.Duration(x.Tokens))
	default:
		v.first = average(v.first, x.Total)
	}
	v.at, v.failed = now, time.Time{}
}

// Failed puts the model behind the others for a moment.
func (s *Speeds) Failed(key string, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.of(key).failed = now
}

func (v *speed) time() (time.Duration, bool) {
	if v == nil || v.at.IsZero() {
		return 0, false
	}
	per := v.perToken
	if per == 0 {
		per = float64(speedPerToken)
	}
	return time.Duration(v.first + speedAnswer*per), true
}

func (v *speed) resting(now time.Time) bool {
	return v != nil && !v.failed.IsZero() && now.Sub(v.failed) < speedRest
}

// Time estimates how long the model takes for an ordinary answer.
func (s *Speeds) Time(key string) (time.Duration, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.m[key].time()
}

// Order puts the fastest member first; members not measured yet follow in the
// declared order, and those that just failed come last. keys are the members'
// models. current is the conversation's member ("" when none): it stays, which
// keeps the prompt cache, unless another takes less than half its time. With
// try, a member without a recent measurement may go first to get one.
func (s *Speeds) Order(members, keys []string, current string, try bool, now time.Time) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	type seat struct {
		member, key string
		group       int
		time        time.Duration
	}
	seats := make([]seat, len(members))
	for i, m := range members {
		v := s.m[keys[i]]
		t, known := v.time()
		seats[i] = seat{member: m, key: keys[i], time: t}
		switch {
		case v.resting(now):
			seats[i].group = 2
		case !known:
			seats[i].group = 1
		}
	}
	first := ""
	if i := slices.Index(members, current); i >= 0 && seats[i].group < 2 {
		first = current
		for _, o := range seats {
			if seats[i].group == 0 && o.group == 0 && o.time*2 < seats[i].time && seats[i].time-o.time >= speedMinGap {
				first = "" // the fastest one takes over
			}
		}
	} else if try && len(members) > 1 {
		for _, o := range seats {
			v := s.of(o.key)
			if o.group < 2 && now.Sub(v.at) >= speedFresh && now.Sub(v.tried) >= speedFresh {
				v.tried, first = now, o.member
				break
			}
		}
	}
	slices.SortStableFunc(seats, func(a, b seat) int {
		return cmp.Or(cmp.Compare(a.group, b.group), cmp.Compare(a.time, b.time))
	})
	out := make([]string, len(seats))
	for i, o := range seats {
		out[i] = o.member
	}
	if first != "" {
		return OrderByChoice(out, first)
	}
	return out
}
