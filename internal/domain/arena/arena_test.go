package arena

import (
	"errors"
	"testing"

	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

func fight(a, b string, o Outcome) Battle { return Battle{ModelA: a, ModelB: b, Outcome: o} }

func TestLeaderboard(t *testing.T) {
	first, second := fight("x", "y", WinA), fight("y", "x", Tie)
	first.A.Ms, second.B.Ms = 1000, 3000
	got := Leaderboard([]Battle{first, second, fight("x", "z", BothBad)})
	if len(got) != 3 || got[0].Model != "x" || got[1].Model != "z" || got[2].Model != "y" {
		t.Fatalf("order: %+v", got)
	}
	x := got[0]
	if x.Wins != 1 || x.Ties != 1 || x.Losses != 0 || x.Battles != 3 || x.AvgMs != 2000 {
		t.Errorf("x: %+v", x)
	}
	// 16 points for the first win; the tie gives a little back to the weaker side.
	if x.Rating != 1015 || got[2].Rating != 985 {
		t.Errorf("ratings: %d and %d", x.Rating, got[2].Rating)
	}
	if z := got[1]; z.Rating != 1000 || z.Battles != 1 || z.Losses != 0 {
		t.Errorf("both bad must move no rating: %+v", z)
	}
}

func TestValidate(t *testing.T) {
	if err := fight("x", "y", BothBad).Validate(); err != nil {
		t.Error(err)
	}
	negative := fight("x", "y", Tie)
	negative.B.Tokens = -1
	for _, b := range []Battle{fight("", "y", Tie), fight("x", "x", Tie), fight("x", "y", "c"), negative} {
		if err := b.Validate(); !errors.Is(err, shared.ErrInvalid) {
			t.Errorf("%+v: %v", b, err)
		}
	}
}
