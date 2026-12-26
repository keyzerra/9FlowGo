package sqlite

import (
	"context"
	"database/sql"
	"errors"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/proxypool"
)

// ProxyPoolRepo implements port.ProxyPoolRepository.
type ProxyPoolRepo struct{ DB *sql.DB }

var _ port.ProxyPoolRepository = (*ProxyPoolRepo)(nil)

const poolCols = `id, name, proxy_url, no_proxy, active, strict, test_status, last_error, last_tested_at, created_at, updated_at, type, relay_secret`

func (r *ProxyPoolRepo) scan(row interface{ Scan(...any) error }) (*proxypool.Pool, error) {
	var p proxypool.Pool
	var active, strict int
	var tested sql.NullString
	var created, updated string
	if err := row.Scan(&p.ID, &p.Name, &p.ProxyURL, &p.NoProxy, &active, &strict, &p.TestStatus, &p.LastError,
		&tested, &created, &updated, &p.Type, &p.RelaySecret); err != nil {
		return nil, err
	}
	p.Active, p.Strict = active == 1, strict == 1
	p.LastTestedAt, p.CreatedAt, p.UpdatedAt = parseTimePtr(tested), parseTime(created), parseTime(updated)
	return &p, nil
}

func (r *ProxyPoolRepo) Get(ctx context.Context, id string) (*proxypool.Pool, error) {
	p, err := r.scan(r.DB.QueryRowContext(ctx, `SELECT `+poolCols+` FROM proxy_pools WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, notFound("proxy pool", id)
	}
	return p, err
}

func (r *ProxyPoolRepo) List(ctx context.Context) ([]*proxypool.Pool, error) {
	rows, err := r.DB.QueryContext(ctx, `SELECT `+poolCols+` FROM proxy_pools ORDER BY updated_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*proxypool.Pool
	for rows.Next() {
		p, err := r.scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (r *ProxyPoolRepo) Save(ctx context.Context, p *proxypool.Pool) error {
	_, err := r.DB.ExecContext(ctx, `INSERT INTO proxy_pools (`+poolCols+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)
ON CONFLICT(id) DO UPDATE SET name=excluded.name, proxy_url=excluded.proxy_url, no_proxy=excluded.no_proxy,
 active=excluded.active, strict=excluded.strict, test_status=excluded.test_status, last_error=excluded.last_error,
 last_tested_at=excluded.last_tested_at, updated_at=excluded.updated_at, type=excluded.type,
 relay_secret=excluded.relay_secret`,
		p.ID, p.Name, p.ProxyURL, p.NoProxy, boolInt(p.Active), boolInt(p.Strict), p.TestStatus, p.LastError,
		fmtTimePtr(p.LastTestedAt), fmtTime(p.CreatedAt), fmtTime(p.UpdatedAt), p.Type, p.RelaySecret)
	return mapConstraint(err)
}

func (r *ProxyPoolRepo) Delete(ctx context.Context, id string) error {
	res, err := r.DB.ExecContext(ctx, `DELETE FROM proxy_pools WHERE id = ?`, id)
	return affected(res, err, "proxy pool", id)
}
