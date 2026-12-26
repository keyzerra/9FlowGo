// Package arena ranks models by battles: two models answer the same prompt and
// the user says which answer is better.
package arena

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"time"

	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// Outcome of a battle.
type Outcome string

const (
	WinA    Outcome = "a"
	WinB    Outcome = "b"
	Tie     Outcome = "tie"
	BothBad Outcome = "bad" // counts as a battle, moves no rating
)

// Elo parameters.
const (
	StartRating = 1000.0
	kFactor     = 32.0
)

// Answer is what was measured of one side. The text itself is not kept.
type Answer struct {
	Ms     int64 `json:"ms"`     // until the answer was complete
	TTFTMs int64 `json:"ttftMs"` // until its first word
	Tokens int64 `json:"tokens"`
}

// Battle is one vote.
type Battle struct {
	ID      string    `json:"id"`
	At      time.Time `json:"at"`
	ModelA  string    `json:"modelA"`
	ModelB  string    `json:"modelB"`
	Outcome Outcome   `json:"outcome"`
	Blind   bool      `json:"blind"` // the names were hidden until the vote
	A       Answer    `json:"a"`
	B       Answer    `json:"b"`
}

// Validate checks a vote before it is stored.
func (b Battle) Validate() error {
	switch {
	case b.ModelA == "" || b.ModelB == "":
		return fmt.Errorf("%w: both models are required", shared.ErrInvalid)
	case b.ModelA == b.ModelB:
		return fmt.Errorf("%w: a model cannot battle itself", shared.ErrInvalid)
	}
	switch b.Outcome {
	case WinA, WinB, Tie, BothBad:
	default:
		return fmt.Errorf("%w: unknown outcome %q", shared.ErrInvalid, b.Outcome)
	}
	for _, a := range []Answer{b.A, b.B} {
		if a.Ms < 0 || a.TTFTMs < 0 || a.Tokens < 0 {
			return fmt.Errorf("%w: measurements cannot be negative", shared.ErrInvalid)
		}
	}
	return nil
}

// Standing is one row of the leaderboard.
type Standing struct {
	Model   string `json:"model"`
	Rating  int    `json:"rating"`
	Battles int    `json:"battles"`
	Wins    int    `json:"wins"`
	Losses  int    `json:"losses"`
	Ties    int    `json:"ties"`
	AvgMs   int64  `json:"avgMs"`
}

// Leaderboard replays battles, oldest first, and ranks the models by rating.
func Leaderboard(battles []Battle) []Standing {
	type tally struct {
		Standing
		rating    float64
		ms, timed int64
	}
	all := map[string]*tally{}
	get := func(model string) *tally {
		t := all[model]
		if t == nil {
			t = &tally{Standing: Standing{Model: model}, rating: StartRating}
			all[model] = t
		}
		return t
	}
	for _, b := range battles {
		x, y := get(b.ModelA), get(b.ModelB)
		score := 0.5
		switch b.Outcome {
		case WinA:
			score = 1
			x.Wins, y.Losses = x.Wins+1, y.Losses+1
		case WinB:
			score = 0
			x.Losses, y.Wins = x.Losses+1, y.Wins+1
		case Tie:
			x.Ties, y.Ties = x.Ties+1, y.Ties+1
		}
		x.Battles, y.Battles = x.Battles+1, y.Battles+1
		if b.Outcome != BothBad {
			expected := 1 / (1 + math.Pow(10, (y.rating-x.rating)/400))
			move := kFactor * (score - expected)
			x.rating, y.rating = x.rating+move, y.rating-move
		}
		for t, ms := range map[*tally]int64{x: b.A.Ms, y: b.B.Ms} {
			if ms > 0 {
				t.ms, t.timed = t.ms+ms, t.timed+1
			}
		}
	}
	out := make([]Standing, 0, len(all))
	for _, t := range all {
		t.Rating = int(math.Round(t.rating))
		if t.timed > 0 {
			t.AvgMs = t.ms / t.timed
		}
		out = append(out, t.Standing)
	}
	slices.SortFunc(out, func(a, b Standing) int {
		return cmp.Or(cmp.Compare(b.Rating, a.Rating), cmp.Compare(b.Battles, a.Battles), cmp.Compare(a.Model, b.Model))
	})
	return out
}
