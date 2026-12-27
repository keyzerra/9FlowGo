package sqlite

import (
	"context"
	"fmt"
	"math"
	"math/rand"
	"path/filepath"
	"testing"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/usage"
)

func near(a, b float64) bool { return math.Abs(a-b) < 1e-6 }

// The sums must say what the requests themselves say, whoever wrote them and
// however many of them are folded already.
func TestUsageSums(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "router.db")
	db, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { db.Close() }()
	r := &UsageRepo{DB: db}
	rnd := rand.New(rand.NewSource(1))
	now := time.Date(2026, 3, 10, 14, 37, 12, 345678901, time.UTC)
	var all []usage.Record
	record := func() usage.Record {
		age := time.Duration(rnd.Int63n(int64(4 * 24 * time.Hour)))
		if rnd.Intn(6) == 0 {
			age = time.Duration(rnd.Int63n(int64(12 * time.Minute)))
		} else if rnd.Intn(4) == 0 { // often on the edge of an hour
			age = age.Truncate(time.Hour) + now.Sub(now.Truncate(time.Hour))
		}
		u := usage.Record{Timestamp: now.Add(-age), Provider: fmt.Sprint("p", rnd.Intn(3)), Model: fmt.Sprint("m", rnd.Intn(3)),
			ConnectionID: []string{"", "c1", "c2"}[rnd.Intn(3)], APIKeyID: []string{"", "k1", "k2"}[rnd.Intn(3)], Endpoint: "/v1/x",
			Status: 200, Cost: rnd.Float64()}
		u.Tokens = usage.TokenUsage{Prompt: rnd.Int63n(1000), Completion: rnd.Int63n(1000), CacheRead: rnd.Int63n(50), CacheWrite: rnd.Int63n(50)}
		all = append(all, u)
		return u
	}
	check := func(f port.UsageFilter) {
		t.Helper()
		type sum struct {
			n              int
			in, out, cache int64
			cost           float64
			last           time.Time
		}
		want, hours := map[string]sum{}, map[string]sum{}
		hourSince := f.Since.UTC().Truncate(time.Hour)
		var cost float64
		var tokens int64
		add := func(m map[string]sum, k string, u usage.Record) {
			s := m[k]
			s.n, s.in, s.out, s.cache, s.cost = s.n+1, s.in+u.Tokens.Input(), s.out+u.Tokens.Completion, s.cache+u.Tokens.CacheRead, s.cost+u.Cost
			if u.Timestamp.After(s.last) {
				s.last = u.Timestamp
			}
			m[k] = s
		}
		for _, u := range all {
			if f.APIKeyID != "" && u.APIKeyID != f.APIKeyID || f.Provider != "" && u.Provider != f.Provider {
				continue
			}
			if f.Since.IsZero() || !u.Timestamp.Before(hourSince) {
				add(hours, u.Timestamp.UTC().Truncate(time.Hour).String(), u)
			}
			if f.Since.IsZero() || !u.Timestamp.Before(f.Since) {
				add(want, u.Provider+"|"+u.Model+"|"+u.ConnectionID+"|"+u.APIKeyID+"|"+u.Endpoint, u)
				cost += u.Cost
				tokens += u.Tokens.Input() + u.Tokens.Completion
			}
		}
		if f.Provider == "" && f.APIKeyID != "" { // before Totals folds the rest
			c, n, err := r.KeyTotals(ctx, f.APIKeyID, f.Since)
			if err != nil || n != tokens || !near(c, cost) {
				t.Fatalf("KeyTotals %+v = %v %v %v, want %v %v", f, c, n, err, cost, tokens)
			}
		}
		got, err := r.Totals(ctx, f)
		if err != nil || len(got) != len(want) {
			t.Fatalf("Totals %+v: %d groups, want %d (%v)", f, len(got), len(want), err)
		}
		for _, g := range got {
			w := want[g.Provider+"|"+g.Model+"|"+g.ConnectionID+"|"+g.APIKeyID+"|"+g.Endpoint]
			if g.Requests != w.n || g.Tokens.Input() != w.in || g.Tokens.Completion != w.out || g.Tokens.CacheRead != w.cache || !near(g.Cost, w.cost) || !g.LastUsed.Equal(w.last) {
				t.Fatalf("Totals %+v: %+v, want %+v", f, g, w)
			}
		}
		hs, err := r.Hours(ctx, f)
		if err != nil || len(hs) != len(hours) {
			t.Fatalf("Hours %+v: %d, want %d (%v)", f, len(hs), len(hours), err)
		}
		for i, h := range hs {
			w := hours[h.Start.String()]
			if h.Requests != w.n || h.Tokens.Input() != w.in || h.Tokens.Completion != w.out || !near(h.Cost, w.cost) || i > 0 && !h.Start.Before(hs[i-1].Start) {
				t.Fatalf("Hours %+v: %+v, want %+v", f, h, w)
			}
		}
	}
	checkAll := func() {
		t.Helper()
		since, minutes := now.Truncate(time.Minute).Add(-9*time.Minute), map[time.Time]int{}
		for _, u := range all {
			if !u.Timestamp.Before(since) {
				minutes[u.Timestamp.Truncate(time.Minute)]++
			}
		}
		ms, err := r.Minutes(ctx, port.UsageFilter{Since: since})
		if err != nil || len(ms) != len(minutes) {
			t.Fatalf("Minutes: %d, want %d (%v)", len(ms), len(minutes), err)
		}
		for _, m := range ms {
			if m.Requests != minutes[m.Start] {
				t.Fatalf("minute %v: %d requests, want %d", m.Start, m.Requests, minutes[m.Start])
			}
		}
		for _, since := range []time.Time{{}, now.Add(-24 * time.Hour), now.Truncate(24 * time.Hour), now.Truncate(time.Hour).Add(-30 * time.Hour),
			now.Add(-10 * time.Minute), now.Add(time.Hour), now.In(time.FixedZone("x", 19800)).Add(-50 * time.Hour)} {
			for _, f := range []port.UsageFilter{{}, {APIKeyID: "k1"}, {Provider: "p1"}, {APIKeyID: "k2", Provider: "p2"}} {
				f.Since = since
				check(f)
			}
		}
	}
	checkAll() // nothing stored yet
	for round := range 6 {
		for range 10 + rnd.Intn(150)*round {
			if err := r.Append(ctx, record()); err != nil {
				t.Fatal(err)
			}
		}
		checkAll()
		var imp []usage.Imported
		for i := range 90 * round {
			imp = append(imp, usage.Imported{Record: record(), ImportKey: fmt.Sprint(round, "-", i)})
		}
		for range 2 { // the second time nothing is new
			if _, err := r.Import(ctx, imp); err != nil {
				t.Fatal(err)
			}
		}
		checkAll()
		db.Close()
		if db, err = Open(ctx, path); err != nil {
			t.Fatal(err)
		}
		r.DB = db
	}
	var folded, sums int
	if err := db.QueryRowContext(ctx, `SELECT upto, (SELECT COUNT(*) FROM usage_hours) FROM usage_folded`).Scan(&folded, &sums); err != nil || folded == 0 || sums == 0 {
		t.Fatalf("nothing was folded: %d %d %v", folded, sums, err)
	}
	if _, err := r.Totals(ctx, port.UsageFilter{Outcome: "error"}); err == nil {
		t.Fatal("a filter the sums cannot answer must fail")
	}
}
