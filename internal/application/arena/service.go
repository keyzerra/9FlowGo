// Package arena records model battles and serves their leaderboard.
package arena

import (
	"context"
	"slices"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/arena"
)

// recent is how many battles the history shows.
const recent = 50

// Service is the arena use case.
type Service struct {
	Repo  port.BattleRepository
	Bench port.BenchmarkRepository
	Clock port.Clock
	NewID func() string
	// Canonical names a model the same way however it was picked ("cc/x" and
	// "claude/x" are one model).
	Canonical func(ctx context.Context, model string) (string, error)
}

// Board is the leaderboard with the latest battles, newest first.
type Board struct {
	Standings []arena.Standing `json:"standings"`
	Battles   []arena.Battle   `json:"battles"`
	Total     int              `json:"total"`
}

// Board returns the current standings.
func (s *Service) Board(ctx context.Context) (Board, error) {
	all, err := s.Repo.List(ctx)
	if err != nil {
		return Board{}, err
	}
	b := Board{Standings: arena.Leaderboard(all), Total: len(all)}
	b.Battles = slices.Clone(all[max(0, len(all)-recent):])
	slices.Reverse(b.Battles)
	if b.Battles == nil {
		b.Battles = []arena.Battle{}
	}
	return b, nil
}

// Vote stores a battle and returns it as stored.
func (s *Service) Vote(ctx context.Context, b arena.Battle) (arena.Battle, error) {
	for _, m := range []*string{&b.ModelA, &b.ModelB} {
		if *m == "" {
			continue // Validate reports it
		}
		name, err := s.Canonical(ctx, *m)
		if err != nil {
			return b, err
		}
		*m = name
	}
	b.ID, b.At = s.NewID(), s.Clock.Now()
	if err := b.Validate(); err != nil {
		return b, err
	}
	return b, s.Repo.Add(ctx, b)
}

// Delete removes one battle, or all of them when id is "".
func (s *Service) Delete(ctx context.Context, id string) error { return s.Repo.Delete(ctx, id) }

// Benchmarks returns the latest benchmark of every model, newest first.
func (s *Service) Benchmarks(ctx context.Context) ([]arena.Benchmark, error) {
	return s.Bench.ListBenchmarks(ctx)
}

// SaveBenchmark stores a finished run in place of the model's last one.
func (s *Service) SaveBenchmark(ctx context.Context, b arena.Benchmark) error {
	b.At = s.Clock.Now()
	if err := b.Validate(); err != nil {
		return err
	}
	name, err := s.Canonical(ctx, b.Model)
	if err != nil {
		return err
	}
	b.Model = name
	return s.Bench.SaveBenchmark(ctx, b)
}

// ClearBenchmarks forgets them all.
func (s *Service) ClearBenchmarks(ctx context.Context) error { return s.Bench.ClearBenchmarks(ctx) }
