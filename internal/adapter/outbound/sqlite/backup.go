package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"
)

// Backup exports and restores 9FlowGo's configuration tables as JSON
// (from 9router src/app/api/settings/database: exportDb/importDb). Usage
// history is not part of a backup. The dashboard login is, as in the original.
type Backup struct{ DB *sql.DB }

// BackupFormat names the payload format.
const BackupFormat = "9flow-go-backup"

// oldBackupFormat is still restored.
const oldBackupFormat = "router-go-backup"

// BackupTables are the tables a backup holds, in restore order.
var BackupTables = []string{"settings", "provider_nodes", "proxy_pools", "connections", "connection_model_locks",
	"combos", "model_aliases", "mitm_aliases", "api_keys", "disabled_models", "custom_models", "pricing", "auth_config", "prompt_injections", "provider_images"}

// Clear empties what a 9router backup file replaces.
func (b *Backup) Clear(ctx context.Context) error {
	empty := map[string]any{}
	for _, t := range []string{"settings", "provider_nodes", "proxy_pools", "connections", "connection_model_locks",
		"combos", "model_aliases", "mitm_aliases", "api_keys", "custom_models", "pricing"} {
		empty[t] = []any{}
	}
	_, err := b.Import(ctx, map[string]any{"format": BackupFormat, "tables": empty})
	return err
}

func (b *Backup) columns(ctx context.Context, q interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, table string) (map[string]bool, error) {
	rows, err := q.QueryContext(ctx, "PRAGMA table_info("+table+")")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols := map[string]bool{}
	for rows.Next() {
		var (
			cid     int
			name    string
			typ     string
			notnull int
			dflt    any
			pk      int
		)
		if err := rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk); err != nil {
			return nil, err
		}
		cols[name] = true
	}
	return cols, rows.Err()
}

// Export returns {format, version, exportedAt, tables:{name:[row...]}}.
func (b *Backup) Export(ctx context.Context) (map[string]any, error) {
	tables := map[string]any{}
	for _, t := range BackupTables {
		rows, err := b.DB.QueryContext(ctx, "SELECT * FROM "+t)
		if err != nil {
			return nil, err
		}
		cols, _ := rows.Columns()
		list := []map[string]any{}
		for rows.Next() {
			vals := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if err := rows.Scan(ptrs...); err != nil {
				rows.Close()
				return nil, err
			}
			row := map[string]any{}
			for i, c := range cols {
				if bs, ok := vals[i].([]byte); ok {
					row[c] = string(bs)
				} else {
					row[c] = vals[i]
				}
			}
			list = append(list, row)
		}
		rows.Close()
		tables[t] = list
	}
	return map[string]any{"format": BackupFormat, "version": 1, "exportedAt": time.Now().UTC().Format(time.RFC3339), "tables": tables}, nil
}

// Import replaces the backed-up tables with the payload's rows in one
// transaction. Unknown tables and columns are ignored.
func (b *Backup) Import(ctx context.Context, payload map[string]any) (map[string]int, error) {
	if f := payload["format"]; f != BackupFormat && f != oldBackupFormat {
		return nil, fmt.Errorf("Invalid database payload: not a backup of 9FlowGo or 9Router")
	}
	tables, ok := payload["tables"].(map[string]any)
	if !ok {
		return nil, fmt.Errorf("backup has no tables")
	}
	tx, err := b.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	counts := map[string]int{}
	for _, t := range BackupTables {
		raw, present := tables[t]
		if !present {
			continue
		}
		rows, ok := raw.([]any)
		if !ok {
			return nil, fmt.Errorf("table %s: rows must be an array", t)
		}
		cols, err := b.columns(ctx, tx, t)
		if err != nil {
			return nil, err
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM "+t); err != nil {
			return nil, err
		}
		for _, r := range rows {
			row, ok := r.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("table %s: bad row", t)
			}
			var names, marks []string
			var args []any
			for k, v := range row {
				if !cols[k] {
					continue
				}
				switch v.(type) {
				case nil, string, float64, bool:
				default:
					return nil, fmt.Errorf("table %s column %s: unsupported value", t, k)
				}
				if f, ok := v.(float64); ok && f == float64(int64(f)) {
					v = int64(f)
				}
				names, marks, args = append(names, `"`+k+`"`), append(marks, "?"), append(args, v)
			}
			if len(names) == 0 {
				continue
			}
			q := "INSERT INTO " + t + " (" + strings.Join(names, ",") + ") VALUES (" + strings.Join(marks, ",") + ")"
			if _, err := tx.ExecContext(ctx, q, args...); err != nil {
				return nil, fmt.Errorf("table %s: %v", t, err)
			}
			counts[t]++
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return counts, nil
}
