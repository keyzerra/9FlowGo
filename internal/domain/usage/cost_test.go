package usage

import (
	"math"
	"testing"
)

func TestCostOfHourLongCacheWrites(t *testing.T) {
	p := Pricing{Input: 5, Output: 25, CacheRead: 0.5, CacheWrite: 6.25}
	// 400 five-minute writes at 6.25, 600 one-hour writes at twice the input price.
	got := p.Cost(TokenUsage{CacheWrite: 1000, CacheWrite1h: 600})
	if want := (400*6.25 + 600*10) / 1e6; math.Abs(got-want) > 1e-12 {
		t.Fatalf("cost = %v, want %v", got, want)
	}
}
