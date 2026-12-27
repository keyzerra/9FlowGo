// Package sqlite implements the repository ports on SQLite (modernc.org/sqlite,
// pure Go, no CGO).
package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"time"

	_ "modernc.org/sqlite"
)

const schema = `
CREATE TABLE IF NOT EXISTS connections (
  id TEXT PRIMARY KEY,
  provider TEXT NOT NULL,
  name TEXT NOT NULL DEFAULT '',
  auth_type TEXT NOT NULL,
  priority INTEGER NOT NULL DEFAULT 1,
  active INTEGER NOT NULL DEFAULT 1,
  api_key TEXT NOT NULL DEFAULT '',
  access_token TEXT NOT NULL DEFAULT '',
  refresh_token TEXT NOT NULL DEFAULT '',
  expires_at TEXT,
  status TEXT NOT NULL DEFAULT 'active',
  last_error TEXT NOT NULL DEFAULT '',
  last_error_status INTEGER NOT NULL DEFAULT 0,
  backoff_level INTEGER NOT NULL DEFAULT 0,
  last_used_at TEXT,
  consecutive_use_count INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_conn_provider ON connections(provider, active, priority);

CREATE TABLE IF NOT EXISTS connection_model_locks (
  connection_id TEXT NOT NULL REFERENCES connections(id) ON DELETE CASCADE,
  model TEXT NOT NULL,
  until TEXT NOT NULL,
  PRIMARY KEY (connection_id, model)
);

CREATE TABLE IF NOT EXISTS combos (
  id TEXT PRIMARY KEY,
  name TEXT NOT NULL UNIQUE,
  models TEXT NOT NULL,
  strategy TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS model_aliases (
  alias TEXT PRIMARY KEY,
  target TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS mitm_aliases (
  tool TEXT PRIMARY KEY,
  mappings TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS api_keys (
  id TEXT PRIMARY KEY,
  key TEXT NOT NULL UNIQUE,
  name TEXT NOT NULL DEFAULT '',
  machine_id TEXT NOT NULL DEFAULT '',
  active INTEGER NOT NULL DEFAULT 1,
  restricted INTEGER NOT NULL DEFAULT 0,
  allow TEXT NOT NULL DEFAULT '[]',
  expires_at TEXT,
  created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS provider_nodes (
  id TEXT PRIMARY KEY,
  prefix TEXT NOT NULL UNIQUE,
  name TEXT NOT NULL,
  format TEXT NOT NULL,
  base_url TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS proxy_pools (
  id TEXT PRIMARY KEY,
  name TEXT NOT NULL,
  proxy_url TEXT NOT NULL,
  no_proxy TEXT NOT NULL DEFAULT '',
  active INTEGER NOT NULL DEFAULT 1,
  strict INTEGER NOT NULL DEFAULT 0,
  type TEXT NOT NULL DEFAULT 'http',
  relay_secret TEXT NOT NULL DEFAULT '',
  test_status TEXT NOT NULL DEFAULT 'unknown',
  last_error TEXT NOT NULL DEFAULT '',
  last_tested_at TEXT,
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS auth_config (
  id INTEGER PRIMARY KEY CHECK (id = 1),
  data TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS settings (
  id INTEGER PRIMARY KEY CHECK (id = 1),
  data TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS usage_history (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  ts TEXT NOT NULL,
  provider TEXT NOT NULL,
  model TEXT NOT NULL,
  connection_id TEXT NOT NULL DEFAULT '',
  api_key_id TEXT NOT NULL DEFAULT '',
  endpoint TEXT NOT NULL DEFAULT '',
  status INTEGER NOT NULL DEFAULT 0,
  prompt_tokens INTEGER NOT NULL DEFAULT 0,
  completion_tokens INTEGER NOT NULL DEFAULT 0,
  cache_read_tokens INTEGER NOT NULL DEFAULT 0,
  cache_write_tokens INTEGER NOT NULL DEFAULT 0,
  cost REAL NOT NULL DEFAULT 0,
  latency_ms INTEGER NOT NULL DEFAULT 0,
  stream INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_usage_ts ON usage_history(ts DESC);
CREATE INDEX IF NOT EXISTS idx_usage_key_ts ON usage_history(api_key_id, ts);

-- Sums of usage_history up to usage_folded.upto: see usage_hours.go.
CREATE TABLE IF NOT EXISTS usage_hours (
  hour TEXT NOT NULL,
  provider TEXT NOT NULL,
  model TEXT NOT NULL,
  connection_id TEXT NOT NULL,
  api_key_id TEXT NOT NULL,
  endpoint TEXT NOT NULL,
  requests INTEGER NOT NULL,
  prompt_tokens INTEGER NOT NULL,
  completion_tokens INTEGER NOT NULL,
  cache_read_tokens INTEGER NOT NULL,
  cache_write_tokens INTEGER NOT NULL,
  cost REAL NOT NULL,
  last_ts TEXT NOT NULL,
  PRIMARY KEY (hour, provider, model, connection_id, api_key_id, endpoint)
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS idx_usage_hours_key ON usage_hours(api_key_id, hour);
CREATE TABLE IF NOT EXISTS usage_folded (
  id INTEGER PRIMARY KEY CHECK (id = 1),
  upto INTEGER NOT NULL
);
INSERT OR IGNORE INTO usage_folded VALUES (1, 0);

CREATE TABLE IF NOT EXISTS request_details (
  id TEXT PRIMARY KEY,
  ts TEXT NOT NULL,
  provider TEXT NOT NULL,
  model TEXT NOT NULL,
  connection_id TEXT NOT NULL DEFAULT '',
  endpoint TEXT NOT NULL DEFAULT '',
  status INTEGER NOT NULL DEFAULT 0,
  stream INTEGER NOT NULL DEFAULT 0,
  prompt_tokens INTEGER NOT NULL DEFAULT 0,
  completion_tokens INTEGER NOT NULL DEFAULT 0,
  cache_read_tokens INTEGER NOT NULL DEFAULT 0,
  cache_write_tokens INTEGER NOT NULL DEFAULT 0,
  ttft_ms INTEGER NOT NULL DEFAULT 0,
  latency_ms INTEGER NOT NULL DEFAULT 0,
  pxpipe TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_details_ts ON request_details(ts DESC);

CREATE TABLE IF NOT EXISTS provider_images (
  id TEXT PRIMARY KEY,
  data TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS prompt_injections (
  id TEXT PRIMARY KEY,
  name TEXT NOT NULL,
  model TEXT NOT NULL DEFAULT '',
  prompt TEXT NOT NULL,
  enabled INTEGER NOT NULL DEFAULT 1,
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS arena_benchmarks (
  model TEXT PRIMARY KEY,
  ts TEXT NOT NULL,
  suite TEXT NOT NULL,
  tasks TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS arena_battles (
  id TEXT PRIMARY KEY,
  ts TEXT NOT NULL,
  model_a TEXT NOT NULL,
  model_b TEXT NOT NULL,
  outcome TEXT NOT NULL,
  blind INTEGER NOT NULL DEFAULT 1,
  ms_a INTEGER NOT NULL DEFAULT 0,
  ms_b INTEGER NOT NULL DEFAULT 0,
  ttft_a INTEGER NOT NULL DEFAULT 0,
  ttft_b INTEGER NOT NULL DEFAULT 0,
  tokens_a INTEGER NOT NULL DEFAULT 0,
  tokens_b INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS disabled_models (
  provider TEXT NOT NULL,
  model TEXT NOT NULL,
  PRIMARY KEY (provider, model)
);

CREATE TABLE IF NOT EXISTS custom_models (
  provider TEXT NOT NULL,
  id TEXT NOT NULL,
  type TEXT NOT NULL DEFAULT 'llm',
  data TEXT NOT NULL,
  PRIMARY KEY (provider, id, type)
);

CREATE TABLE IF NOT EXISTS pricing (
  provider TEXT NOT NULL,
  model TEXT NOT NULL,
  input REAL NOT NULL DEFAULT 0,
  output REAL NOT NULL DEFAULT 0,
  cache_read REAL NOT NULL DEFAULT 0,
  cache_write REAL NOT NULL DEFAULT 0,
  PRIMARY KEY (provider, model)
);
`

// Open opens (and migrates) the database at path. Use ":memory:" for tests.
func Open(ctx context.Context, path string) (*DB, error) {
	q := url.Values{}
	for _, p := range []string{"journal_mode(WAL)", "busy_timeout(5000)", "foreign_keys(1)", "synchronous(NORMAL)"} {
		q.Add("_pragma", p)
	}
	dsn := "file:" + path + "?" + q.Encode()
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	// One writer at a time keeps SQLite happy; operations are short.
	db.SetMaxOpenConns(1)
	if _, err := db.ExecContext(ctx, schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate: %w", err)
	}
	if err := addColumns(ctx, db); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate columns: %w", err)
	}
	// Names the source row of imported usage, so importing again adds nothing.
	if _, err := db.ExecContext(ctx, `CREATE UNIQUE INDEX IF NOT EXISTS idx_usage_import ON usage_history(import_key) WHERE import_key != ''`); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate usage: %w", err)
	}
	// Ollama Cloud was once stored under another id than the dashboard's.
	if _, err := db.ExecContext(ctx, `UPDATE connections SET provider = 'ollama' WHERE provider = 'ollama-cloud'`); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate providers: %w", err)
	}
	// Node ids once left out their type, so changing it changed the id the
	// dashboard knew the node by.
	if _, err := db.ExecContext(ctx, `UPDATE provider_nodes SET id = CASE format
		WHEN 'claude' THEN 'anthropic-compatible-' WHEN 'openai-responses' THEN 'openai-compatible-responses-'
		ELSE 'openai-compatible-chat-' END || id
		WHERE id NOT LIKE 'openai-compatible-%' AND id NOT LIKE 'anthropic-compatible-%' AND id NOT LIKE 'custom-embedding-%'`); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate provider nodes: %w", err)
	}
	return newDB(db), nil
}

// additiveColumns are columns added after the first release. They are added to
// existing databases on boot (CREATE TABLE IF NOT EXISTS does not alter tables).
var additiveColumns = []struct{ table, column, def string }{
	{"connections", "options", "TEXT NOT NULL DEFAULT '{}'"},
	{"combos", "config", "TEXT NOT NULL DEFAULT '{}'"},
	{"combos", "kind", "TEXT NOT NULL DEFAULT ''"},
	{"proxy_pools", "type", "TEXT NOT NULL DEFAULT 'http'"},
	{"proxy_pools", "relay_secret", "TEXT NOT NULL DEFAULT ''"},
	{"provider_nodes", "created_at", "TEXT NOT NULL DEFAULT ''"},
	{"provider_nodes", "updated_at", "TEXT NOT NULL DEFAULT ''"},
	{"pricing", "reasoning", "REAL NOT NULL DEFAULT 0"},
	{"api_keys", "note", "TEXT NOT NULL DEFAULT ''"},
	{"api_keys", "usage_limit", "TEXT NOT NULL DEFAULT ''"},
	{"api_keys", "dashboard", "INTEGER NOT NULL DEFAULT 0"},
	{"usage_history", "import_key", "TEXT NOT NULL DEFAULT ''"},
}

func addColumns(ctx context.Context, db *sql.DB) error {
	for _, c := range additiveColumns {
		rows, err := db.QueryContext(ctx, "SELECT name FROM pragma_table_info(?)", c.table)
		if err != nil {
			return err
		}
		exists := false
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err != nil {
				rows.Close()
				return err
			}
			if name == c.column {
				exists = true
			}
		}
		rows.Close()
		if !exists {
			if _, err := db.ExecContext(ctx, fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s %s", c.table, c.column, c.def)); err != nil {
				return err
			}
		}
	}
	return nil
}

const timeFmt = "2006-01-02T15:04:05.000000000Z07:00" // fixed width: SQL sorts these as text

func fmtTime(t time.Time) string { return t.UTC().Format(timeFmt) }

func fmtTimePtr(t *time.Time) any {
	if t == nil {
		return nil
	}
	return fmtTime(*t)
}

func parseTime(s string) time.Time {
	t, _ := time.Parse(time.RFC3339Nano, s) // also reads older, shorter values
	return t
}

func parseTimePtr(ns sql.NullString) *time.Time {
	if !ns.Valid || ns.String == "" {
		return nil
	}
	t := parseTime(ns.String)
	return &t
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
