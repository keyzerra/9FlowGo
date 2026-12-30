package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
)

// OpenReadOnly opens an existing database without touching it: nothing is
// created and nothing is migrated, so one of another version may lack columns.
func OpenReadOnly(path string) (*DB, error) {
	q := url.Values{"mode": {"ro"}, "_pragma": {"busy_timeout(3000)", "query_only(1)"}}
	// While nobody has it open, SQLite would leave two files beside it.
	if _, err := os.Stat(path + "-wal"); os.IsNotExist(err) {
		q.Set("immutable", "1")
	}
	db, err := sql.Open("sqlite", "file:"+path+"?"+q.Encode())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	return newDB(db), nil
}

// Check reports damage to the file.
func (d *DB) Check(ctx context.Context) error {
	var answer string
	if err := d.DB.QueryRowContext(ctx, "PRAGMA quick_check(1)").Scan(&answer); err != nil {
		return err
	}
	if answer != "ok" {
		return fmt.Errorf("damaged: %s", answer)
	}
	return nil
}
