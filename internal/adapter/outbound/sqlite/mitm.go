package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
)

// MITMAliasRepo stores the MITM model map per tool as raw JSON, keeping the
// key order (9router kv scope "mitmAlias").
type MITMAliasRepo struct{ DB *sql.DB }

func (r *MITMAliasRepo) MITMAliases(ctx context.Context) (map[string]json.RawMessage, error) {
	rows, err := r.DB.QueryContext(ctx, `SELECT tool, mappings FROM mitm_aliases`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]json.RawMessage{}
	for rows.Next() {
		var tool, mappings string
		if err := rows.Scan(&tool, &mappings); err != nil {
			return nil, err
		}
		if json.Valid([]byte(mappings)) {
			out[tool] = json.RawMessage(mappings)
		}
	}
	return out, rows.Err()
}

func (r *MITMAliasRepo) SetMITMAliases(ctx context.Context, tool string, mappings json.RawMessage) error {
	_, err := r.DB.ExecContext(ctx, `INSERT INTO mitm_aliases (tool, mappings) VALUES (?, ?)
ON CONFLICT(tool) DO UPDATE SET mappings = excluded.mappings`, tool, string(mappings))
	return err
}
