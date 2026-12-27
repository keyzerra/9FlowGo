package sqlite

import (
	"context"
	"database/sql"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/injection"
)

// InjectionRepo stores the instructions added to chat requests.
type InjectionRepo struct{ DB *sql.DB }

var _ port.InjectionRepository = (*InjectionRepo)(nil)

func (r *InjectionRepo) List(ctx context.Context) ([]injection.Injection, error) {
	rows, err := r.DB.QueryContext(ctx, `SELECT id, name, model, prompt, enabled, created_at, updated_at FROM prompt_injections ORDER BY created_at, rowid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []injection.Injection{}
	for rows.Next() {
		var i injection.Injection
		var created, updated string
		if err := rows.Scan(&i.ID, &i.Name, &i.Model, &i.Prompt, &i.Enabled, &created, &updated); err != nil {
			return nil, err
		}
		i.CreatedAt, i.UpdatedAt = parseTime(created), parseTime(updated)
		out = append(out, i)
	}
	return out, rows.Err()
}

func (r *InjectionRepo) Save(ctx context.Context, i injection.Injection) error {
	_, err := r.DB.ExecContext(ctx, `INSERT INTO prompt_injections (id, name, model, prompt, enabled, created_at, updated_at) VALUES (?,?,?,?,?,?,?)
 ON CONFLICT(id) DO UPDATE SET name = excluded.name, model = excluded.model, prompt = excluded.prompt, enabled = excluded.enabled, updated_at = excluded.updated_at`,
		i.ID, i.Name, i.Model, i.Prompt, boolInt(i.Enabled), fmtTime(i.CreatedAt), fmtTime(i.UpdatedAt))
	return err
}

func (r *InjectionRepo) Delete(ctx context.Context, id string) error {
	res, err := r.DB.ExecContext(ctx, `DELETE FROM prompt_injections WHERE id = ?`, id)
	return affected(res, err, "injection", id)
}
