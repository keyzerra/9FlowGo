package sqlite

import (
	"context"
	"database/sql"
	"sync"
)

// DB is the database of the application. It prepares each query once and keeps
// it: SQLite spends more time on reading a short query than on answering it.
// Queries inside a transaction go to *sql.Tx as before.
type DB struct {
	*sql.DB

	mu    sync.RWMutex
	stmts map[string]*sql.Stmt
}

// maxStmts bounds the queries that are put together at run time. Beyond it
// they run unprepared.
const maxStmts = 256

func newDB(db *sql.DB) *DB { return &DB{DB: db, stmts: map[string]*sql.Stmt{}} }

// stmt returns the prepared query, or nil to run it as it is.
func (d *DB) stmt(ctx context.Context, query string) *sql.Stmt {
	d.mu.RLock()
	s, full := d.stmts[query], len(d.stmts) >= maxStmts
	d.mu.RUnlock()
	if s != nil || full {
		return s
	}
	// Not under the lock: preparing waits for the one connection, and whoever
	// has it may want another query.
	s, err := d.DB.PrepareContext(ctx, query)
	if err != nil {
		return nil // running it reports the error
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if have := d.stmts[query]; have != nil || d.stmts == nil || len(d.stmts) >= maxStmts {
		_ = s.Close()
		return have
	}
	d.stmts[query] = s
	return s
}

func (d *DB) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	if s := d.stmt(ctx, query); s != nil {
		return s.ExecContext(ctx, args...)
	}
	return d.DB.ExecContext(ctx, query, args...)
}

func (d *DB) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	if s := d.stmt(ctx, query); s != nil {
		return s.QueryContext(ctx, args...)
	}
	return d.DB.QueryContext(ctx, query, args...)
}

func (d *DB) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	if s := d.stmt(ctx, query); s != nil {
		return s.QueryRowContext(ctx, args...)
	}
	return d.DB.QueryRowContext(ctx, query, args...)
}

// Close also ends the prepared queries.
func (d *DB) Close() error {
	d.mu.Lock()
	stmts := d.stmts
	d.stmts = nil
	d.mu.Unlock()
	for _, s := range stmts {
		_ = s.Close()
	}
	return d.DB.Close()
}
