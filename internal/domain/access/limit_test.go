package access

import (
	"testing"
	"time"
)

func TestLimitPeriod(t *testing.T) {
	sunday := time.Date(2026, 3, 1, 23, 0, 0, 0, time.UTC)
	for reset, want := range map[string][2]string{
		"daily": {"2026-03-01", "2026-03-02"}, "weekly": {"2026-02-23", "2026-03-02"}, "monthly": {"2026-03-01", "2026-04-01"},
	} {
		a, b := Limit{Reset: reset}.Period(sunday)
		if a.Format("2006-01-02") != want[0] || b.Format("2006-01-02") != want[1] {
			t.Errorf("%s: %s – %s, want %v", reset, a, b, want)
		}
	}
	if a, _ := (Limit{Reset: "never"}).Period(sunday); !a.IsZero() {
		t.Error("never has no start")
	}
}
