package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/access"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/combo"
	"github.com/keyzerra/9FlowGo/internal/domain/connection"
	"github.com/keyzerra/9FlowGo/internal/domain/routing"
	"github.com/keyzerra/9FlowGo/internal/domain/settings"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
	"github.com/keyzerra/9FlowGo/internal/domain/usage"
)

func notFound(what, id string) error { return fmt.Errorf("%w: %s %q", shared.ErrNotFound, what, id) }

func mapConstraint(err error) error {
	if err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed") {
		return fmt.Errorf("%w: %v", shared.ErrConflict, err)
	}
	return err
}

// ===================== Connections =====================

type ConnectionRepo struct{ DB *DB }

var _ port.ConnectionRepository = (*ConnectionRepo)(nil)

const connCols = `id, provider, name, auth_type, priority, active, api_key, access_token, refresh_token,
 expires_at, status, last_error, last_error_status, backoff_level, last_used_at, consecutive_use_count,
 created_at, updated_at, options`

func (r *ConnectionRepo) scan(rows interface{ Scan(...any) error }) (*connection.Connection, error) {
	var c connection.Connection
	var expires, lastUsed sql.NullString
	var active int
	var created, updated, options string
	if err := rows.Scan(&c.ID, &c.Provider, &c.Name, &c.AuthType, &c.Priority, &active, &c.APIKey, &c.AccessToken,
		&c.RefreshToken, &expires, &c.Status, &c.LastError, &c.LastErrorStatus, &c.BackoffLevel, &lastUsed,
		&c.ConsecutiveUseCount, &created, &updated, &options); err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(options), &c.Options)
	c.Active = active == 1
	c.ExpiresAt, c.LastUsedAt = parseTimePtr(expires), parseTimePtr(lastUsed)
	c.CreatedAt, c.UpdatedAt = parseTime(created), parseTime(updated)
	c.Locks = map[string]time.Time{}
	return &c, nil
}

func (r *ConnectionRepo) query(ctx context.Context, where string, args ...any) ([]*connection.Connection, error) {
	rows, err := r.DB.QueryContext(ctx, `SELECT `+connCols+` FROM connections `+where, args...)
	if err != nil {
		return nil, err
	}
	var out []*connection.Connection
	byID := map[string]*connection.Connection{}
	for rows.Next() {
		c, err := r.scan(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, c)
		byID[c.ID] = c
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return out, nil
	}
	// Load locks for the selected connections.
	ids := make([]string, 0, len(out))
	ph := make([]string, 0, len(out))
	for _, c := range out {
		ids = append(ids, c.ID)
		ph = append(ph, "?")
	}
	largs := make([]any, len(ids))
	for i, id := range ids {
		largs[i] = id
	}
	lrows, err := r.DB.QueryContext(ctx, `SELECT connection_id, model, until FROM connection_model_locks WHERE connection_id IN (`+
		strings.Join(ph, ",")+`)`, largs...)
	if err != nil {
		return nil, err
	}
	defer lrows.Close()
	for lrows.Next() {
		var id, model, until string
		if err := lrows.Scan(&id, &model, &until); err != nil {
			return nil, err
		}
		if c := byID[id]; c != nil {
			c.Locks[model] = parseTime(until)
		}
	}
	return out, lrows.Err()
}

func (r *ConnectionRepo) List(ctx context.Context) ([]*connection.Connection, error) {
	return r.query(ctx, `ORDER BY provider, priority, created_at`)
}

func (r *ConnectionRepo) ListByProvider(ctx context.Context, provider string) ([]*connection.Connection, error) {
	return r.query(ctx, `WHERE provider = ? ORDER BY priority, created_at`, provider)
}

func (r *ConnectionRepo) Get(ctx context.Context, id string) (*connection.Connection, error) {
	cs, err := r.query(ctx, `WHERE id = ?`, id)
	if err != nil {
		return nil, err
	}
	if len(cs) == 0 {
		return nil, notFound("connection", id)
	}
	return cs[0], nil
}

// Untroubled asks for what connection.MarkSuccess would clear.
func (r *ConnectionRepo) Untroubled(ctx context.Context, id string) (bool, error) {
	var ok bool
	err := r.DB.QueryRowContext(ctx, `SELECT status = ? AND last_error = '' AND backoff_level = 0
 AND NOT EXISTS (SELECT 1 FROM connection_model_locks WHERE connection_id = connections.id) FROM connections WHERE id = ?`,
		string(connection.StatusActive), id).Scan(&ok)
	if errors.Is(err, sql.ErrNoRows) {
		return false, notFound("connection", id)
	}
	return ok, err
}

func (r *ConnectionRepo) Save(ctx context.Context, c *connection.Connection) error {
	tx, err := r.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx, `INSERT INTO connections (`+connCols+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
ON CONFLICT(id) DO UPDATE SET options=excluded.options, provider=excluded.provider, name=excluded.name, auth_type=excluded.auth_type,
 priority=excluded.priority, active=excluded.active, api_key=excluded.api_key, access_token=excluded.access_token,
 refresh_token=excluded.refresh_token, expires_at=excluded.expires_at, status=excluded.status,
 last_error=excluded.last_error, last_error_status=excluded.last_error_status, backoff_level=excluded.backoff_level,
 last_used_at=excluded.last_used_at, consecutive_use_count=excluded.consecutive_use_count, updated_at=excluded.updated_at`,
		c.ID, c.Provider, c.Name, string(c.AuthType), c.Priority, boolInt(c.Active), c.APIKey, c.AccessToken, c.RefreshToken,
		fmtTimePtr(c.ExpiresAt), string(c.Status), c.LastError, c.LastErrorStatus, c.BackoffLevel, fmtTimePtr(c.LastUsedAt),
		c.ConsecutiveUseCount, fmtTime(c.CreatedAt), fmtTime(c.UpdatedAt), jsonOrEmpty(c.Options))
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM connection_model_locks WHERE connection_id = ?`, c.ID); err != nil {
		return err
	}
	for model, until := range c.Locks {
		if _, err := tx.ExecContext(ctx, `INSERT INTO connection_model_locks (connection_id, model, until) VALUES (?,?,?)`,
			c.ID, model, fmtTime(until)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (r *ConnectionRepo) Delete(ctx context.Context, id string) error {
	res, err := r.DB.ExecContext(ctx, `DELETE FROM connections WHERE id = ?`, id)
	return affected(res, err, "connection", id)
}

func affected(res sql.Result, err error, what, id string) error {
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return notFound(what, id)
	}
	return nil
}

// ===================== Combos =====================

type ComboRepo struct{ DB *DB }

var _ port.ComboRepository = (*ComboRepo)(nil)

func (r *ComboRepo) scan(row interface{ Scan(...any) error }) (*combo.Combo, error) {
	var c combo.Combo
	var models, strategy, created, updated, cfg string
	if err := row.Scan(&c.ID, &c.Name, &models, &strategy, &created, &updated, &cfg, &c.Kind); err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(cfg), &c.Config)
	_ = json.Unmarshal([]byte(models), &c.Models)
	c.Strategy = routing.ComboStrategy(strategy)
	c.CreatedAt, c.UpdatedAt = parseTime(created), parseTime(updated)
	return &c, nil
}

const comboCols = `id, name, models, strategy, created_at, updated_at, config, kind`

func (r *ComboRepo) one(ctx context.Context, where, arg string) (*combo.Combo, error) {
	c, err := r.scan(r.DB.QueryRowContext(ctx, `SELECT `+comboCols+` FROM combos WHERE `+where, arg))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, notFound("combo", arg)
	}
	return c, err
}

func (r *ComboRepo) Get(ctx context.Context, id string) (*combo.Combo, error) {
	return r.one(ctx, "id = ?", id)
}
func (r *ComboRepo) GetByName(ctx context.Context, name string) (*combo.Combo, error) {
	return r.one(ctx, "name = ?", name)
}

func (r *ComboRepo) List(ctx context.Context) ([]*combo.Combo, error) {
	rows, err := r.DB.QueryContext(ctx, `SELECT `+comboCols+` FROM combos ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*combo.Combo
	for rows.Next() {
		c, err := r.scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (r *ComboRepo) Save(ctx context.Context, c *combo.Combo) error {
	models, _ := json.Marshal(c.Models)
	_, err := r.DB.ExecContext(ctx, `INSERT INTO combos (`+comboCols+`) VALUES (?,?,?,?,?,?,?,?)
ON CONFLICT(id) DO UPDATE SET name=excluded.name, models=excluded.models, strategy=excluded.strategy,
 updated_at=excluded.updated_at, config=excluded.config, kind=excluded.kind`,
		c.ID, c.Name, string(models), string(c.Strategy), fmtTime(c.CreatedAt), fmtTime(c.UpdatedAt), jsonOrEmpty(c.Config), c.Kind)
	return mapConstraint(err)
}

func (r *ComboRepo) Delete(ctx context.Context, id string) error {
	res, err := r.DB.ExecContext(ctx, `DELETE FROM combos WHERE id = ?`, id)
	return affected(res, err, "combo", id)
}

// ===================== Aliases =====================

type AliasRepo struct{ DB *DB }

var _ port.AliasRepository = (*AliasRepo)(nil)

func (r *AliasRepo) Get(ctx context.Context, alias string) (string, error) {
	var t string
	err := r.DB.QueryRowContext(ctx, `SELECT target FROM model_aliases WHERE alias = ?`, alias).Scan(&t)
	if errors.Is(err, sql.ErrNoRows) {
		return "", notFound("alias", alias)
	}
	return t, err
}

func (r *AliasRepo) List(ctx context.Context) (map[string]string, error) {
	rows, err := r.DB.QueryContext(ctx, `SELECT alias, target FROM model_aliases`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var a, t string
		if err := rows.Scan(&a, &t); err != nil {
			return nil, err
		}
		out[a] = t
	}
	return out, rows.Err()
}

func (r *AliasRepo) Set(ctx context.Context, alias, target string) error {
	_, err := r.DB.ExecContext(ctx, `INSERT INTO model_aliases (alias, target) VALUES (?,?)
ON CONFLICT(alias) DO UPDATE SET target=excluded.target`, alias, target)
	return err
}

func (r *AliasRepo) Delete(ctx context.Context, alias string) error {
	res, err := r.DB.ExecContext(ctx, `DELETE FROM model_aliases WHERE alias = ?`, alias)
	return affected(res, err, "alias", alias)
}

// ===================== API keys =====================

type APIKeyRepo struct{ DB *DB }

var _ port.APIKeyRepository = (*APIKeyRepo)(nil)

const keyCols = `id, key, name, machine_id, active, restricted, allow, expires_at, created_at, note, usage_limit, dashboard`

func (r *APIKeyRepo) scan(row interface{ Scan(...any) error }) (*access.APIKey, error) {
	var k access.APIKey
	var active, restricted, dashboard int
	var allow, created, limit string
	var expires sql.NullString
	if err := row.Scan(&k.ID, &k.Key, &k.Name, &k.MachineID, &active, &restricted, &allow, &expires, &created, &k.Note, &limit, &dashboard); err != nil {
		return nil, err
	}
	k.Active, k.Restricted, k.Dashboard = active == 1, restricted == 1, dashboard == 1
	_ = json.Unmarshal([]byte(allow), &k.Allow)
	if limit != "" {
		_ = json.Unmarshal([]byte(limit), &k.Limit)
	}
	k.ExpiresAt, k.CreatedAt = parseTimePtr(expires), parseTime(created)
	return &k, nil
}

func (r *APIKeyRepo) one(ctx context.Context, where, arg string) (*access.APIKey, error) {
	k, err := r.scan(r.DB.QueryRowContext(ctx, `SELECT `+keyCols+` FROM api_keys WHERE `+where, arg))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, notFound("api key", "")
	}
	return k, err
}

func (r *APIKeyRepo) Get(ctx context.Context, id string) (*access.APIKey, error) {
	return r.one(ctx, "id = ?", id)
}
func (r *APIKeyRepo) GetByKey(ctx context.Context, key string) (*access.APIKey, error) {
	return r.one(ctx, "key = ?", key)
}

func (r *APIKeyRepo) List(ctx context.Context) ([]*access.APIKey, error) {
	rows, err := r.DB.QueryContext(ctx, `SELECT `+keyCols+` FROM api_keys ORDER BY created_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*access.APIKey
	for rows.Next() {
		k, err := r.scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

func (r *APIKeyRepo) Save(ctx context.Context, k *access.APIKey) error {
	allow, _ := json.Marshal(k.Allow)
	if k.Allow == nil {
		allow = []byte("[]")
	}
	limit := ""
	if k.Limit != nil {
		b, _ := json.Marshal(k.Limit)
		limit = string(b)
	}
	_, err := r.DB.ExecContext(ctx, `INSERT INTO api_keys (`+keyCols+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?)
ON CONFLICT(id) DO UPDATE SET name=excluded.name, active=excluded.active, restricted=excluded.restricted,
 allow=excluded.allow, expires_at=excluded.expires_at, note=excluded.note, usage_limit=excluded.usage_limit, dashboard=excluded.dashboard`,
		k.ID, k.Key, k.Name, k.MachineID, boolInt(k.Active), boolInt(k.Restricted), string(allow),
		fmtTimePtr(k.ExpiresAt), fmtTime(k.CreatedAt), k.Note, limit, boolInt(k.Dashboard))
	return mapConstraint(err)
}

func (r *APIKeyRepo) Delete(ctx context.Context, id string) error {
	res, err := r.DB.ExecContext(ctx, `DELETE FROM api_keys WHERE id = ?`, id)
	return affected(res, err, "api key", id)
}

// ===================== Provider nodes =====================

type NodeRepo struct{ DB *DB }

var _ port.NodeRepository = (*NodeRepo)(nil)

func (r *NodeRepo) Get(ctx context.Context, id string) (catalog.ProviderNode, error) {
	var n catalog.ProviderNode
	var f, created, updated string
	err := r.DB.QueryRowContext(ctx, `SELECT id, prefix, name, format, base_url, created_at, updated_at FROM provider_nodes WHERE id = ?`, id).
		Scan(&n.ID, &n.Prefix, &n.Name, &f, &n.BaseURL, &created, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return n, notFound("provider node", id)
	}
	n.Format, n.CreatedAt, n.UpdatedAt = shared.Format(f), parseTime(created), parseTime(updated)
	return n, err
}

func (r *NodeRepo) List(ctx context.Context) ([]catalog.ProviderNode, error) {
	rows, err := r.DB.QueryContext(ctx, `SELECT id, prefix, name, format, base_url, created_at, updated_at FROM provider_nodes ORDER BY created_at, rowid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []catalog.ProviderNode
	for rows.Next() {
		var n catalog.ProviderNode
		var f, created, updated string
		if err := rows.Scan(&n.ID, &n.Prefix, &n.Name, &f, &n.BaseURL, &created, &updated); err != nil {
			return nil, err
		}
		n.Format, n.CreatedAt, n.UpdatedAt = shared.Format(f), parseTime(created), parseTime(updated)
		out = append(out, n)
	}
	return out, rows.Err()
}

func (r *NodeRepo) Save(ctx context.Context, n catalog.ProviderNode) error {
	now := fmtTime(time.Now())
	_, err := r.DB.ExecContext(ctx, `INSERT INTO provider_nodes (id, prefix, name, format, base_url, created_at, updated_at) VALUES (?,?,?,?,?,?,?)
ON CONFLICT(id) DO UPDATE SET prefix=excluded.prefix, name=excluded.name, format=excluded.format, base_url=excluded.base_url,
 updated_at=excluded.updated_at`,
		n.ID, n.Prefix, n.Name, string(n.Format), n.BaseURL, now, now)
	return mapConstraint(err)
}

func (r *NodeRepo) Delete(ctx context.Context, id string) error {
	res, err := r.DB.ExecContext(ctx, `DELETE FROM provider_nodes WHERE id = ?`, id)
	return affected(res, err, "provider node", id)
}

// ===================== Settings =====================

type SettingsRepo struct{ DB *DB }

var _ port.SettingsRepository = (*SettingsRepo)(nil)

func (r *SettingsRepo) Get(ctx context.Context) (settings.Settings, error) {
	var data string
	err := r.DB.QueryRowContext(ctx, `SELECT data FROM settings WHERE id = 1`).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return settings.Default(), nil
	}
	if err != nil {
		return settings.Settings{}, err
	}
	s := settings.Default()
	if err := json.Unmarshal([]byte(data), &s); err != nil {
		return settings.Settings{}, fmt.Errorf("corrupt settings: %w", err)
	}
	return s, nil
}

func (r *SettingsRepo) Save(ctx context.Context, s settings.Settings) error {
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	_, err = r.DB.ExecContext(ctx, `INSERT INTO settings (id, data) VALUES (1, ?) ON CONFLICT(id) DO UPDATE SET data=excluded.data`, string(b))
	return err
}

// ===================== Usage =====================

type UsageRepo struct{ DB *DB }

var _ port.UsageRepository = (*UsageRepo)(nil)

func (r *UsageRepo) Append(ctx context.Context, u usage.Record) error {
	_, err := r.DB.ExecContext(ctx, `INSERT INTO usage_history (ts, provider, model, connection_id, api_key_id, endpoint, status,
 prompt_tokens, completion_tokens, cache_read_tokens, cache_write_tokens, cost, latency_ms, stream)
 VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		fmtTime(u.Timestamp), u.Provider, u.Model, u.ConnectionID, u.APIKeyID, u.Endpoint, u.Status,
		u.Tokens.Prompt, u.Tokens.Completion, u.Tokens.CacheRead, u.Tokens.CacheWrite, u.Cost, u.LatencyMs, boolInt(u.Stream))
	return err
}

// Import adds records of another installation and returns how many were new.
// Records whose ImportKey is already stored are left alone.
func (r *UsageRepo) Import(ctx context.Context, recs []usage.Imported) (int, error) {
	tx, err := r.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO usage_history (ts, provider, model, connection_id, api_key_id, endpoint, status,
 prompt_tokens, completion_tokens, cache_read_tokens, cache_write_tokens, cost, import_key)
 VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT DO NOTHING`)
	if err != nil {
		return 0, err
	}
	defer stmt.Close()
	added := 0
	for _, u := range recs {
		res, err := stmt.ExecContext(ctx, fmtTime(u.Timestamp), u.Provider, u.Model, u.ConnectionID, u.APIKeyID, u.Endpoint, u.Status,
			u.Tokens.Prompt, u.Tokens.Completion, u.Tokens.CacheRead, u.Tokens.CacheWrite, u.Cost, u.ImportKey)
		if err != nil {
			return 0, err
		}
		n, _ := res.RowsAffected()
		added += int(n)
	}
	return added, tx.Commit()
}

func usageWhere(f port.UsageFilter) (string, []any) {
	var where []string
	var args []any
	add := func(cond string, v any) { where = append(where, cond); args = append(args, v) }
	if f.Provider != "" {
		add("provider = ?", f.Provider)
	}
	if f.Model != "" {
		add("model = ?", f.Model)
	}
	if f.APIKeyID != "" {
		add("api_key_id = ?", f.APIKeyID)
	}
	if f.ConnectionID != "" {
		add("connection_id = ?", f.ConnectionID)
	}
	switch f.Outcome {
	case "success":
		add("status < ?", 400)
	case "error":
		add("status >= ?", 400)
	}
	if !f.Since.IsZero() {
		add("ts >= ?", fmtTime(f.Since))
	}
	if !f.Until.IsZero() {
		add("ts <= ?", fmtTime(f.Until))
	}
	if len(where) == 0 {
		return "", nil
	}
	return " WHERE " + strings.Join(where, " AND "), args
}

var errUnsummed = errors.New("usage totals take no outcome, end or limit")

func (r *UsageRepo) Totals(ctx context.Context, f port.UsageFilter) ([]usage.Group, error) {
	if err := r.fold(ctx, 0); err != nil {
		return nil, err
	}
	q, args, ok := summed(f)
	if !ok {
		return nil, errUnsummed
	}
	rows, err := r.DB.QueryContext(ctx, `SELECT `+usageGroup+`, `+sumColumns+`, MAX(last_ts) FROM (`+q+`) GROUP BY `+usageGroup, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []usage.Group
	for rows.Next() {
		var g usage.Group
		var last string
		if err := rows.Scan(&g.Provider, &g.Model, &g.ConnectionID, &g.APIKeyID, &g.Endpoint, &g.Requests, &g.Tokens.Prompt,
			&g.Tokens.Completion, &g.Tokens.CacheRead, &g.Tokens.CacheWrite, &g.Cost, &last); err != nil {
			return nil, err
		}
		g.LastUsed = parseTime(last)
		out = append(out, g)
	}
	return out, rows.Err()
}

func (r *UsageRepo) SaveDetail(ctx context.Context, d usage.Detail, keep int) error {
	if _, err := r.DB.ExecContext(ctx, `INSERT INTO request_details (id, ts, provider, model, connection_id, endpoint, status, stream,
 prompt_tokens, completion_tokens, cache_read_tokens, cache_write_tokens, ttft_ms, latency_ms, pxpipe)
 VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, d.ID, fmtTime(d.Timestamp), d.Provider, d.Model, d.ConnectionID, d.Endpoint, d.Status,
		boolInt(d.Stream), d.Tokens.Prompt, d.Tokens.Completion, d.Tokens.CacheRead, d.Tokens.CacheWrite, d.TTFTMs, d.LatencyMs, d.Pxpipe); err != nil {
		return err
	}
	_, err := r.DB.ExecContext(ctx, `DELETE FROM request_details WHERE id IN (SELECT id FROM request_details ORDER BY ts DESC LIMIT -1 OFFSET ?)`, keep)
	return err
}

func (r *UsageRepo) Details(ctx context.Context, f port.UsageFilter) ([]usage.Detail, int, error) {
	w, args := usageWhere(f)
	var total int
	if err := r.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM request_details"+w, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := r.DB.QueryContext(ctx, `SELECT id, ts, provider, model, connection_id, endpoint, status, stream, prompt_tokens,
 completion_tokens, cache_read_tokens, cache_write_tokens, ttft_ms, latency_ms, pxpipe FROM request_details`+w+
		` ORDER BY ts DESC LIMIT ? OFFSET ?`, append(args, f.Limit, f.Offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []usage.Detail
	for rows.Next() {
		var d usage.Detail
		var ts string
		if err := rows.Scan(&d.ID, &ts, &d.Provider, &d.Model, &d.ConnectionID, &d.Endpoint, &d.Status, &d.Stream, &d.Tokens.Prompt,
			&d.Tokens.Completion, &d.Tokens.CacheRead, &d.Tokens.CacheWrite, &d.TTFTMs, &d.LatencyMs, &d.Pxpipe); err != nil {
			return nil, 0, err
		}
		d.Timestamp = parseTime(ts)
		out = append(out, d)
	}
	return out, total, rows.Err()
}

func (r *UsageRepo) DetailProviders(ctx context.Context) ([]string, error) {
	rows, err := r.DB.QueryContext(ctx, "SELECT DISTINCT provider FROM request_details WHERE provider != '' ORDER BY provider")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// KeyTotals sums an API key's spending since a time (zero = ever).
func (r *UsageRepo) KeyTotals(ctx context.Context, keyID string, since time.Time) (cost float64, tokens int64, err error) {
	if err := r.fold(ctx, 1); err != nil { // requests wait for this one
		return 0, 0, err
	}
	q, args, _ := summed(port.UsageFilter{APIKeyID: keyID, Since: since})
	err = r.DB.QueryRowContext(ctx, `SELECT COALESCE(SUM(cost), 0),
 COALESCE(SUM(prompt_tokens + cache_read_tokens + cache_write_tokens + completion_tokens), 0) FROM (`+q+`)`, args...).Scan(&cost, &tokens)
	return cost, tokens, err
}

func (r *UsageRepo) LastID(ctx context.Context) (int64, error) {
	var id sql.NullInt64
	err := r.DB.QueryRowContext(ctx, "SELECT MAX(id) FROM usage_history").Scan(&id)
	return id.Int64, err
}

func (r *UsageRepo) List(ctx context.Context, f port.UsageFilter) ([]usage.Record, error) {
	w, args := usageWhere(f)
	q := `SELECT id, ts, provider, model, connection_id, api_key_id, endpoint, status, prompt_tokens, completion_tokens,
 cache_read_tokens, cache_write_tokens, cost, latency_ms, stream FROM usage_history` + w
	q += " ORDER BY ts DESC, id DESC"
	if f.Limit > 0 {
		q += fmt.Sprintf(" LIMIT %d", f.Limit)
		if f.Offset > 0 {
			q += fmt.Sprintf(" OFFSET %d", f.Offset)
		}
	}
	rows, err := r.DB.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []usage.Record
	for rows.Next() {
		var u usage.Record
		var ts string
		var stream int
		if err := rows.Scan(&u.ID, &ts, &u.Provider, &u.Model, &u.ConnectionID, &u.APIKeyID, &u.Endpoint, &u.Status,
			&u.Tokens.Prompt, &u.Tokens.Completion, &u.Tokens.CacheRead, &u.Tokens.CacheWrite, &u.Cost, &u.LatencyMs, &stream); err != nil {
			return nil, err
		}
		u.Timestamp, u.Stream = parseTime(ts), stream == 1
		out = append(out, u)
	}
	return out, rows.Err()
}

// ===================== Pricing =====================

type PricingRepo struct{ DB *DB }

var _ port.PricingRepository = (*PricingRepo)(nil)

func (r *PricingRepo) Get(ctx context.Context, provider, model string) (usage.Pricing, bool, error) {
	var p usage.Pricing
	err := r.DB.QueryRowContext(ctx, `SELECT input, output, cache_read, cache_write, reasoning FROM pricing WHERE provider = ? AND model = ?`,
		provider, model).Scan(&p.Input, &p.Output, &p.CacheRead, &p.CacheWrite, &p.Reasoning)
	if errors.Is(err, sql.ErrNoRows) {
		return p, false, nil
	}
	return p, err == nil, err
}

func (r *PricingRepo) Set(ctx context.Context, provider, model string, p usage.Pricing) error {
	_, err := r.DB.ExecContext(ctx, `INSERT INTO pricing (provider, model, input, output, cache_read, cache_write, reasoning) VALUES (?,?,?,?,?,?,?)
ON CONFLICT(provider, model) DO UPDATE SET input=excluded.input, output=excluded.output, cache_read=excluded.cache_read, cache_write=excluded.cache_write, reasoning=excluded.reasoning`,
		provider, model, p.Input, p.Output, p.CacheRead, p.CacheWrite, p.Reasoning)
	return err
}

// Delete removes operator prices: one model, a whole provider (model "") or
// everything (provider "").
func (r *PricingRepo) Delete(ctx context.Context, provider, model string) error {
	_, err := r.DB.ExecContext(ctx, `DELETE FROM pricing WHERE (? = '' OR provider = ?) AND (? = '' OR model = ?)`, provider, provider, model, model)
	return err
}

func (r *PricingRepo) List(ctx context.Context) (map[string]usage.Pricing, error) {
	rows, err := r.DB.QueryContext(ctx, `SELECT provider, model, input, output, cache_read, cache_write, reasoning FROM pricing`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]usage.Pricing{}
	for rows.Next() {
		var prov, model string
		var p usage.Pricing
		if err := rows.Scan(&prov, &model, &p.Input, &p.Output, &p.CacheRead, &p.CacheWrite, &p.Reasoning); err != nil {
			return nil, err
		}
		out[prov+"/"+model] = p
	}
	return out, rows.Err()
}

func jsonOrEmpty(v any) string {
	b, err := json.Marshal(v)
	if err != nil || string(b) == "null" {
		return "{}"
	}
	return string(b)
}
