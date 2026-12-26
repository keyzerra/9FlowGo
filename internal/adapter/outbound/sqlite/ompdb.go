package sqlite

import (
	"database/sql"
	"net/url"
	"time"
)

// UpsertOMPCredential replaces the provider's API-key credential in an Oh My
// Pi agent.db (9router omp-settings route: best-effort, models.yml stays the
// primary config). The database must already exist; it is never created.
func UpsertOMPCredential(path, provider string, data []byte, now time.Time) error {
	db, err := sql.Open("sqlite", "file:"+(&url.URL{Path: path}).EscapedPath()+"?mode=rw&_pragma=busy_timeout(3000)")
	if err != nil {
		return err
	}
	defer db.Close()
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec("DELETE FROM auth_credentials WHERE provider = ?", provider); err != nil {
		return err
	}
	ts := now.Unix()
	if _, err := tx.Exec("INSERT INTO auth_credentials (provider, credential_type, data, disabled_cause, identity_key, created_at, updated_at) VALUES (?, ?, ?, NULL, NULL, ?, ?)",
		provider, "api_key", string(data), ts, ts); err != nil {
		return err
	}
	return tx.Commit()
}
