package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/arena"
)

// BattleRepo stores the votes of the model arena.
type BattleRepo struct{ DB *sql.DB }

var (
	_ port.BattleRepository    = (*BattleRepo)(nil)
	_ port.BenchmarkRepository = (*BattleRepo)(nil)
)

func (r *BattleRepo) Add(ctx context.Context, b arena.Battle) error {
	_, err := r.DB.ExecContext(ctx, `INSERT INTO arena_battles (id, ts, model_a, model_b, outcome, blind, ms_a, ms_b, ttft_a, ttft_b, tokens_a, tokens_b)
 VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`, b.ID, fmtTime(b.At), b.ModelA, b.ModelB, string(b.Outcome), boolInt(b.Blind),
		b.A.Ms, b.B.Ms, b.A.TTFTMs, b.B.TTFTMs, b.A.Tokens, b.B.Tokens)
	return err
}

func (r *BattleRepo) List(ctx context.Context) ([]arena.Battle, error) {
	rows, err := r.DB.QueryContext(ctx, `SELECT id, ts, model_a, model_b, outcome, blind, ms_a, ms_b, ttft_a, ttft_b, tokens_a, tokens_b
 FROM arena_battles ORDER BY ts, rowid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []arena.Battle
	for rows.Next() {
		var b arena.Battle
		var ts string
		if err := rows.Scan(&b.ID, &ts, &b.ModelA, &b.ModelB, &b.Outcome, &b.Blind, &b.A.Ms, &b.B.Ms, &b.A.TTFTMs, &b.B.TTFTMs, &b.A.Tokens, &b.B.Tokens); err != nil {
			return nil, err
		}
		b.At = parseTime(ts)
		out = append(out, b)
	}
	return out, rows.Err()
}

func (r *BattleRepo) Delete(ctx context.Context, id string) error {
	if id == "" {
		_, err := r.DB.ExecContext(ctx, `DELETE FROM arena_battles`)
		return err
	}
	res, err := r.DB.ExecContext(ctx, `DELETE FROM arena_battles WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return notFound("battle", id)
	}
	return nil
}

func (r *BattleRepo) SaveBenchmark(ctx context.Context, b arena.Benchmark) error {
	tasks, err := json.Marshal(b.Tasks)
	if err != nil {
		return err
	}
	_, err = r.DB.ExecContext(ctx, `INSERT INTO arena_benchmarks (model, ts, suite, tasks) VALUES (?,?,?,?)
 ON CONFLICT(model) DO UPDATE SET ts = excluded.ts, suite = excluded.suite, tasks = excluded.tasks`, b.Model, fmtTime(b.At), b.Suite, string(tasks))
	return err
}

func (r *BattleRepo) ListBenchmarks(ctx context.Context) ([]arena.Benchmark, error) {
	rows, err := r.DB.QueryContext(ctx, `SELECT model, ts, suite, tasks FROM arena_benchmarks ORDER BY ts DESC, model`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []arena.Benchmark{}
	for rows.Next() {
		var b arena.Benchmark
		var ts, tasks string
		if err := rows.Scan(&b.Model, &ts, &b.Suite, &tasks); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(tasks), &b.Tasks); err != nil {
			return nil, err
		}
		b.At = parseTime(ts)
		out = append(out, b)
	}
	return out, rows.Err()
}

func (r *BattleRepo) ClearBenchmarks(ctx context.Context) error {
	_, err := r.DB.ExecContext(ctx, `DELETE FROM arena_benchmarks`)
	return err
}
