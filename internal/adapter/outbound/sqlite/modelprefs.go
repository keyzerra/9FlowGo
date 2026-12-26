package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
)

// ModelPrefsRepo stores disabled models and custom models.
type ModelPrefsRepo struct{ DB *sql.DB }

var _ port.ModelPrefsRepository = (*ModelPrefsRepo)(nil)

func (r *ModelPrefsRepo) Disabled(ctx context.Context) (map[string][]string, error) {
	rows, err := r.DB.QueryContext(ctx, `SELECT provider, model FROM disabled_models ORDER BY provider, model`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]string{}
	for rows.Next() {
		var p, m string
		if err := rows.Scan(&p, &m); err != nil {
			return nil, err
		}
		out[p] = append(out[p], m)
	}
	return out, rows.Err()
}

func (r *ModelPrefsRepo) Disable(ctx context.Context, provider string, ids []string) error {
	tx, err := r.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, id := range ids {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO disabled_models (provider, model) VALUES (?, ?)`, provider, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (r *ModelPrefsRepo) Enable(ctx context.Context, provider string, ids []string) error {
	if len(ids) == 0 {
		_, err := r.DB.ExecContext(ctx, `DELETE FROM disabled_models WHERE provider = ?`, provider)
		return err
	}
	tx, err := r.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, id := range ids {
		if _, err := tx.ExecContext(ctx, `DELETE FROM disabled_models WHERE provider = ? AND model = ?`, provider, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (r *ModelPrefsRepo) CustomModels(ctx context.Context) ([]catalog.CustomModel, error) {
	rows, err := r.DB.QueryContext(ctx, `SELECT data FROM custom_models ORDER BY provider, type, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []catalog.CustomModel{}
	for rows.Next() {
		var data string
		if err := rows.Scan(&data); err != nil {
			return nil, err
		}
		var m catalog.CustomModel
		if json.Unmarshal([]byte(data), &m) == nil {
			out = append(out, m)
		}
	}
	return out, rows.Err()
}

func (r *ModelPrefsRepo) AddCustom(ctx context.Context, m catalog.CustomModel) (bool, error) {
	b, err := json.Marshal(m)
	if err != nil {
		return false, err
	}
	var n int
	if err := r.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM custom_models WHERE provider = ? AND id = ? AND type = ?`, m.Provider, m.ID, m.Type).Scan(&n); err != nil {
		return false, err
	}
	_, err = r.DB.ExecContext(ctx, `INSERT INTO custom_models (provider, id, type, data) VALUES (?,?,?,?)
ON CONFLICT(provider, id, type) DO UPDATE SET data = excluded.data`, m.Provider, m.ID, m.Type, string(b))
	return n == 0, err
}

func (r *ModelPrefsRepo) DeleteCustom(ctx context.Context, provider, id, typ string) error {
	_, err := r.DB.ExecContext(ctx, `DELETE FROM custom_models WHERE provider = ? AND id = ? AND type = ?`, provider, id, typ)
	return err
}
