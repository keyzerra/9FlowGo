package sqlite

import (
	"context"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/keyzerra/9FlowGo/internal/domain/connection"
)

func TestPreparedQueries(t *testing.T) {
	ctx := context.Background()
	db, err := Open(ctx, filepath.Join(t.TempDir(), "router.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `CREATE TABLE t (a INTEGER)`); err != nil {
		t.Fatal(err)
	}
	count := func() (n int) {
		if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM t`).Scan(&n); err != nil {
			t.Error(err)
		}
		return n
	}
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range 100 {
				if _, err := db.ExecContext(ctx, `INSERT INTO t VALUES (?)`, j); err != nil {
					t.Error(err)
				}
				// More different queries than are kept, some of them cancelled.
				c, cancel := context.WithCancel(ctx)
				if j%5 == 0 {
					cancel()
				}
				rows, err := db.QueryContext(c, fmt.Sprintf(`SELECT a FROM t WHERE a = ? LIMIT %d`, 1+i*100+j), j)
				if err == nil {
					rows.Next()
					rows.Close()
				} else if c.Err() == nil {
					t.Error(err)
				}
				cancel()
				count()
			}
		}()
	}
	wg.Wait()
	if n := count(); n != 800 {
		t.Fatalf("rows = %d", n)
	}
	if len(db.stmts) > maxStmts {
		t.Fatalf("%d queries kept", len(db.stmts))
	}
	// A table that changes under a prepared query.
	if _, err := db.ExecContext(ctx, `DROP TABLE t`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `CREATE TABLE t (b TEXT, a INTEGER)`); err != nil {
		t.Fatal(err)
	}
	if n := count(); n != 0 {
		t.Fatalf("rows = %d", n)
	}
	if _, err := db.ExecContext(ctx, `SELECT nonsense FROM nowhere`); err == nil {
		t.Fatal("a wrong query must fail")
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO t VALUES (1, 2)`); err == nil {
		t.Fatal("closed")
	}
}

// Untroubled must agree with connection.MarkSuccess.
func TestUntroubled(t *testing.T) {
	ctx := context.Background()
	db, err := Open(ctx, filepath.Join(t.TempDir(), "router.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	r := &ConnectionRepo{DB: db}
	now := time.Now()
	for i, change := range []func(*connection.Connection){
		func(*connection.Connection) {},
		func(c *connection.Connection) { c.Locks["m"] = now.Add(time.Hour) },
		func(c *connection.Connection) { c.Locks[connection.AllModels] = now.Add(time.Hour) },
		func(c *connection.Connection) { c.Locks["other"] = now.Add(-time.Hour) },
		func(c *connection.Connection) { c.LastError = "x" },
		func(c *connection.Connection) { c.BackoffLevel = 2 },
		func(c *connection.Connection) { c.Status = "error" },
	} {
		c := &connection.Connection{ID: fmt.Sprint(i), Provider: "p", AuthType: connection.AuthAPIKey, Status: connection.StatusActive,
			Active: true, Locks: map[string]time.Time{}}
		change(c)
		if err := r.Save(ctx, c); err != nil {
			t.Fatal(err)
		}
		ok, err := r.Untroubled(ctx, c.ID)
		if err != nil || ok == c.MarkSuccess("m", now) {
			t.Errorf("case %d: untroubled = %v, %v", i, ok, err)
		}
	}
	if _, err := r.Untroubled(ctx, "gone"); err == nil {
		t.Error("a missing account must be an error")
	}
}
