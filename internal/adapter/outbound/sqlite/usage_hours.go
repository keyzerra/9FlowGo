package sqlite

import (
	"context"
	"strings"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/usage"
)

// Sums of the usage history, so that totals need not read every request.
//
// usage_hours holds the requests up to the id in usage_folded, one row per hour
// (UTC) and group. Later requests are not in it yet: a query adds them itself,
// in the same statement, so a total is exact at any time. They are folded in
// when somebody asks for totals and enough have gathered; writing a request
// costs nothing extra. Another version of 9FlowGo may write to the same
// database meanwhile: whatever it adds has a higher id.

const (
	foldFrom  = 256    // unfolded requests worth folding
	foldChunk = 20_000 // ids per transaction, so that others get their turn
)

const usageGroup = `provider, model, connection_id, api_key_id, endpoint`

// hourOf is the start of t's hour as usage_hours stores it.
func hourOf(t time.Time) string { return fmtTime(t)[:len("2006-01-02T15")] }

// fold adds up to chunks portions of the unfolded requests to usage_hours
// (0 = all of them).
func (r *UsageRepo) fold(ctx context.Context, chunks int) error {
	for n := 0; chunks == 0 || n < chunks; n++ {
		var upto, last int64
		if err := r.DB.QueryRowContext(ctx, `SELECT upto, (SELECT COALESCE(MAX(id), 0) FROM usage_history) FROM usage_folded`).Scan(&upto, &last); err != nil {
			return err
		}
		if last-upto < foldFrom {
			return nil
		}
		if err := r.foldOnce(ctx); err != nil {
			return err
		}
	}
	return nil
}

func (r *UsageRepo) foldOnce(ctx context.Context) error {
	tx, err := r.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var from, to int64 // read again: somebody else may have been faster
	if err := tx.QueryRowContext(ctx, `SELECT upto, MIN(upto + ?, (SELECT COALESCE(MAX(id), 0) FROM usage_history)) FROM usage_folded`, foldChunk).Scan(&from, &to); err != nil {
		return err
	}
	if to <= from {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO usage_hours (hour, `+usageGroup+`, requests, prompt_tokens, completion_tokens, cache_read_tokens,
 cache_write_tokens, cost, last_ts)
 SELECT substr(ts, 1, 13), `+usageGroup+`, COUNT(*), SUM(prompt_tokens), SUM(completion_tokens), SUM(cache_read_tokens),
 SUM(cache_write_tokens), SUM(cost), MAX(ts) FROM usage_history WHERE id > ? AND id <= ? GROUP BY 1, `+usageGroup+`
 ON CONFLICT DO UPDATE SET requests = requests + excluded.requests, prompt_tokens = prompt_tokens + excluded.prompt_tokens,
 completion_tokens = completion_tokens + excluded.completion_tokens, cache_read_tokens = cache_read_tokens + excluded.cache_read_tokens,
 cache_write_tokens = cache_write_tokens + excluded.cache_write_tokens, cost = cost + excluded.cost, last_ts = MAX(last_ts, excluded.last_ts)`, from, to); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE usage_folded SET upto = ?`, to); err != nil {
		return err
	}
	return tx.Commit()
}

// summed is a subquery with the requests of f as sums: columns hour, the group,
// requests, tokens, cost and last_ts. ok is false for a filter it cannot answer.
func summed(f port.UsageFilter) (sql string, args []any, ok bool) {
	if f.Outcome != "" || !f.Until.IsZero() || f.Limit != 0 {
		return "", nil, false
	}
	// The "+" keeps SQLite from an index that finds more than the id does.
	var folded, raw strings.Builder
	var eq []any
	for _, c := range []struct{ col, val string }{{"provider", f.Provider}, {"model", f.Model}, {"api_key_id", f.APIKeyID}, {"connection_id", f.ConnectionID}} {
		if c.val != "" {
			folded.WriteString(" AND " + c.col + " = ?")
			raw.WriteString(" AND +" + c.col + " = ?")
			eq = append(eq, c.val)
		}
	}
	one := `SELECT substr(ts, 1, 13) AS hour, ` + usageGroup + `, 1 AS requests, prompt_tokens, completion_tokens, cache_read_tokens, cache_write_tokens, cost, ts AS last_ts FROM usage_history WHERE `
	unfolded := one + `id > (SELECT upto FROM usage_folded)` + raw.String()
	sums := `SELECT hour, ` + usageGroup + `, requests, prompt_tokens, completion_tokens, cache_read_tokens, cache_write_tokens, cost, last_ts FROM usage_hours WHERE `
	if f.Since.IsZero() {
		args = append(append(args, eq...), eq...)
		return sums + "1" + folded.String() + " UNION ALL " + unfolded, args, true
	}
	// Whole hours from the sums; the part of an hour before them one by one.
	since, first := fmtTime(f.Since), f.Since.UTC().Truncate(time.Hour)
	if first.Before(f.Since) {
		first = first.Add(time.Hour)
	}
	args = append(append(args, hourOf(first)), eq...)
	args = append(append(args, fmtTime(first)), eq...)
	sql = sums + "hour >= ?" + folded.String() + " UNION ALL " + unfoldedFrom(unfolded)
	if first.After(f.Since) {
		sql += " UNION ALL " + one + "ts >= ? AND ts < ?" + folded.String()
		args = append(append(args, since, fmtTime(first)), eq...)
	}
	return sql, args, true
}

// unfoldedFrom adds the lower bound right after the id, before the filters.
func unfoldedFrom(q string) string {
	const id = `id > (SELECT upto FROM usage_folded)`
	return strings.Replace(q, id, id+` AND +ts >= ?`, 1)
}

const sumColumns = `SUM(requests), SUM(prompt_tokens), SUM(completion_tokens), SUM(cache_read_tokens), SUM(cache_write_tokens), SUM(cost)`

// Hours sums the records matching f by hour, newest first. Since counts from
// the start of its hour.
func (r *UsageRepo) Hours(ctx context.Context, f port.UsageFilter) ([]usage.Hour, error) {
	if err := r.fold(ctx, 0); err != nil {
		return nil, err
	}
	if !f.Since.IsZero() {
		f.Since = f.Since.UTC().Truncate(time.Hour)
	}
	q, args, ok := summed(f)
	if !ok {
		return nil, errUnsummed
	}
	return r.series(ctx, ":00:00Z", `SELECT hour, `+sumColumns+` FROM (`+q+`) GROUP BY hour ORDER BY hour DESC`, args...)
}

func (r *UsageRepo) Minutes(ctx context.Context, f port.UsageFilter) ([]usage.Hour, error) {
	w, args := usageWhere(f)
	return r.series(ctx, ":00Z", `SELECT substr(ts, 1, 16), COUNT(*), SUM(prompt_tokens), SUM(completion_tokens), SUM(cache_read_tokens),
 SUM(cache_write_tokens), SUM(cost) FROM usage_history`+w+` GROUP BY 1 ORDER BY 1 DESC`, args...)
}

// series reads sums over time; rest completes their time as the query cut it.
func (r *UsageRepo) series(ctx context.Context, rest, query string, args ...any) ([]usage.Hour, error) {
	rows, err := r.DB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []usage.Hour
	for rows.Next() {
		var h usage.Hour
		var start string
		if err := rows.Scan(&start, &h.Requests, &h.Tokens.Prompt, &h.Tokens.Completion, &h.Tokens.CacheRead, &h.Tokens.CacheWrite, &h.Cost); err != nil {
			return nil, err
		}
		h.Start = parseTime(start + rest)
		out = append(out, h)
	}
	return out, rows.Err()
}
