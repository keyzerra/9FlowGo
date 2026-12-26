package sqlite

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"
)

func TestUpsertOMPCredential(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent.db")
	if err := UpsertOMPCredential(path, "9router", []byte(`{}`), time.Now()); err == nil {
		t.Fatal("missing database must not be created")
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE auth_credentials (provider TEXT, credential_type TEXT, data TEXT, disabled_cause TEXT, identity_key TEXT, created_at INTEGER, updated_at INTEGER)`); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{`{"apiKey":"a"}`, `{"apiKey":"b"}`} {
		if err := UpsertOMPCredential(path, "9router", []byte(k), time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	var n int
	var data string
	if err := db.QueryRow(`SELECT COUNT(*), MAX(data) FROM auth_credentials WHERE provider='9router'`).Scan(&n, &data); err != nil {
		t.Fatal(err)
	}
	if n != 1 || data != `{"apiKey":"b"}` {
		t.Fatalf("rows=%d data=%s", n, data)
	}
}
