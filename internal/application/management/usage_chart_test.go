package management_test

import (
	"context"
	"math/rand"
	"path/filepath"
	"testing"
	"time"

	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/sqlite"
	"github.com/keyzerra/9FlowGo/internal/application/management"
	"github.com/keyzerra/9FlowGo/internal/domain/usage"
)

type clock time.Time

func (c clock) Now() time.Time { return time.Time(c) }

// Every request must land on its local day, also where days do not start on a
// full hour of UTC and where the clocks change.
func TestChartDays(t *testing.T) {
	ctx := context.Background()
	defer func(l *time.Location) { time.Local = l }(time.Local)
	for _, zone := range []string{"UTC", "Asia/Jakarta", "Asia/Kolkata", "America/New_York", "Australia/Lord_Howe", "Asia/Kathmandu"} {
		loc, err := time.LoadLocation(zone)
		if err != nil {
			t.Skip(err)
		}
		time.Local = loc
		db, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "router.db"))
		if err != nil {
			t.Fatal(err)
		}
		repo := &sqlite.UsageRepo{DB: db}
		now := time.Date(2026, 4, 20, 13, 20, 0, 0, loc)
		rnd := rand.New(rand.NewSource(2))
		days := map[string]int{}
		var recs []usage.Imported
		for range 1500 {
			at := now.Add(-time.Duration(rnd.Int63n(int64(90 * 24 * time.Hour))))
			recs = append(recs, usage.Imported{Record: usage.Record{Timestamp: at, Provider: "p", Model: "m", Status: 200, Tokens: usage.TokenUsage{Prompt: 1}}})
			days[at.Format("Jan 2")]++
		}
		if _, err := repo.Import(ctx, recs); err != nil {
			t.Fatal(err)
		}
		s := &management.UsageService{Repo: repo, Clock: clock(now)}
		for period, n := range map[string]int{"7d": 7, "30d": 30, "60d": 60, "all": 0} {
			chart, err := s.Chart(ctx, period)
			if err != nil || n > 0 && len(chart) != n {
				t.Fatalf("%s %s: %d bars, %v", zone, period, len(chart), err)
			}
			total := 0
			for _, b := range chart {
				total += b.Requests
				if b.Requests != days[b.Label] || b.PromptTokens != int64(days[b.Label]) {
					t.Errorf("%s %s %s: %d requests, want %d", zone, period, b.Label, b.Requests, days[b.Label])
				}
			}
			if period == "all" && total != len(recs) {
				t.Errorf("%s: %d of %d requests in the chart", zone, total, len(recs))
			}
		}
		db.Close()
	}
}
