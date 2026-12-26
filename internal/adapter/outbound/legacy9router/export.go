package legacy9router

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// exportSchema is the part of 9router's src/lib/db/schema.js the reader uses.
const exportSchema = `
CREATE TABLE settings (id INTEGER PRIMARY KEY, data TEXT NOT NULL);
CREATE TABLE providerConnections (id TEXT PRIMARY KEY, provider TEXT NOT NULL, authType TEXT NOT NULL, name TEXT,
  email TEXT, priority INTEGER, isActive INTEGER DEFAULT 1, data TEXT NOT NULL, createdAt TEXT NOT NULL, updatedAt TEXT NOT NULL);
CREATE TABLE providerNodes (id TEXT PRIMARY KEY, type TEXT, name TEXT, data TEXT NOT NULL, createdAt TEXT NOT NULL, updatedAt TEXT NOT NULL);
CREATE TABLE proxyPools (id TEXT PRIMARY KEY, isActive INTEGER DEFAULT 1, testStatus TEXT, data TEXT NOT NULL, createdAt TEXT NOT NULL, updatedAt TEXT NOT NULL);
CREATE TABLE apiKeys (id TEXT PRIMARY KEY, key TEXT UNIQUE NOT NULL, name TEXT, note TEXT, machineId TEXT, isActive INTEGER DEFAULT 1,
  createdAt TEXT NOT NULL, accessRestricted INTEGER DEFAULT 0, accessAllow TEXT, expiresAt TEXT);
CREATE TABLE combos (id TEXT PRIMARY KEY, name TEXT UNIQUE NOT NULL, kind TEXT, models TEXT NOT NULL, createdAt TEXT NOT NULL, updatedAt TEXT NOT NULL);
CREATE TABLE kv (scope TEXT NOT NULL, key TEXT NOT NULL, value TEXT NOT NULL, PRIMARY KEY (scope, key));
`

// exportKeys are the parts of a 9router backup file (lib/db/index.js exportDb).
var exportKeys = []string{"settings", "providerConnections", "providerNodes", "proxyPools", "apiKeys", "combos",
	"modelAliases", "customModels", "mitmAlias", "pricing"}

// IsExport reports whether payload is a backup file made by 9router.
func IsExport(payload map[string]any) bool {
	if payload["format"] != nil {
		return false
	}
	for _, k := range exportKeys {
		if payload[k] != nil {
			return true
		}
	}
	return false
}

// OpenExport writes a 9router backup file into a temporary 9router database
// under dir, for Reader. remove deletes it.
func OpenExport(ctx context.Context, dir string, payload map[string]any) (path string, remove func(), err error) {
	tmp, err := os.MkdirTemp(dir, "import-") // 0700: it holds credentials
	if err != nil {
		return "", nil, err
	}
	drop := func() { _ = os.RemoveAll(tmp) }
	defer func() {
		if err != nil {
			drop()
		}
	}()
	path = filepath.Join(tmp, "data.sqlite")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		return "", nil, err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err = db.ExecContext(ctx, exportSchema); err != nil {
		return "", nil, err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return "", nil, err
	}
	defer tx.Rollback()
	if err = writeExport(ctx, tx, payload); err != nil {
		return "", nil, err
	}
	if err = tx.Commit(); err != nil {
		return "", nil, err
	}
	return path, drop, nil
}

func writeExport(ctx context.Context, tx *sql.Tx, payload map[string]any) error {
	text := func(v any) string { b, _ := json.Marshal(v); return string(b) }
	now := time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
	// row takes the columns out of an entry; what is left is its data.
	insert := func(table string, entry map[string]any, columns []string, def map[string]any, withData bool) error {
		cols, marks, args := "", "", []any{}
		add := func(c string, v any) {
			if cols != "" {
				cols, marks = cols+",", marks+","
			}
			cols, marks, args = cols+c, marks+"?", append(args, v)
		}
		for _, c := range columns {
			v := entry[c]
			delete(entry, c)
			if v == nil || v == "" {
				if v = def[c]; v == nil && (c == "createdAt" || c == "updatedAt") {
					v = now
				}
			}
			switch x := v.(type) {
			case bool:
				v = 0
				if x {
					v = 1
				}
			case nil, string, float64, int:
			default:
				return fmt.Errorf("%s: bad %s", table, c)
			}
			add(c, v)
		}
		if withData {
			add("data", text(entry))
		}
		_, err := tx.ExecContext(ctx, "INSERT OR REPLACE INTO "+table+" ("+cols+") VALUES ("+marks+")", args...)
		return err
	}
	list := func(key string, f func(map[string]any) error) error {
		if payload[key] == nil {
			return nil
		}
		items, ok := payload[key].([]any)
		if !ok {
			return fmt.Errorf("%s must be a list", key)
		}
		for _, it := range items {
			m, ok := it.(map[string]any)
			if !ok {
				return fmt.Errorf("%s: bad entry", key)
			}
			if err := f(m); err != nil {
				return err
			}
		}
		return nil
	}
	kv := func(scope, key string, v any) error {
		_, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO kv (scope, key, value) VALUES (?, ?, ?)`, scope, key, text(v))
		return err
	}
	if s, ok := payload["settings"].(map[string]any); ok {
		if _, err := tx.ExecContext(ctx, `INSERT INTO settings (id, data) VALUES (1, ?)`, text(s)); err != nil {
			return err
		}
	}
	on := map[string]any{"isActive": 1}
	err := errors.Join(
		list("providerConnections", func(m map[string]any) error {
			return insert("providerConnections", m, []string{"id", "provider", "authType", "name", "email", "priority", "isActive", "createdAt", "updatedAt"},
				map[string]any{"isActive": 1, "authType": "oauth"}, true)
		}),
		list("providerNodes", func(m map[string]any) error {
			return insert("providerNodes", m, []string{"id", "type", "name", "createdAt", "updatedAt"}, nil, true)
		}),
		list("proxyPools", func(m map[string]any) error {
			return insert("proxyPools", m, []string{"id", "isActive", "testStatus", "createdAt", "updatedAt"}, on, true)
		}),
		list("apiKeys", func(m map[string]any) error {
			m["accessRestricted"], m["accessAllow"] = false, "[]"
			if m["access"] != nil {
				access, _ := m["access"].(map[string]any)
				restricted, ok := access["restricted"].(bool)
				allow, isList := access["allow"].([]any)
				if !ok || access["allow"] != nil && !isList {
					return fmt.Errorf("apiKeys %v: bad access", m["id"])
				}
				if restricted {
					m["accessRestricted"], m["accessAllow"] = true, text(allow)
				}
			}
			return insert("apiKeys", m, []string{"id", "key", "name", "note", "machineId", "isActive", "createdAt", "accessRestricted", "accessAllow", "expiresAt"}, on, false)
		}),
		list("combos", func(m map[string]any) error {
			models := m["models"]
			if models == nil {
				models = []any{}
			}
			m["models"] = text(models)
			return insert("combos", m, []string{"id", "name", "kind", "models", "createdAt", "updatedAt"}, nil, false)
		}),
		list("customModels", func(m map[string]any) error {
			typ, _ := m["type"].(string)
			if typ == "" {
				typ = "llm"
			}
			return kv("customModels", fmt.Sprintf("%v|%v|%s", m["providerAlias"], m["id"], typ), m)
		}),
	)
	for key, scope := range map[string]string{"modelAliases": "modelAliases", "mitmAlias": "mitmAlias", "pricing": "pricing"} {
		m, _ := payload[key].(map[string]any)
		for k, v := range m {
			err = errors.Join(err, kv(scope, k, v))
		}
	}
	return err
}
