package sqlite

import (
	"context"
	"path/filepath"
	"testing"
)

// Nodes saved with a bare id get the id the dashboard already used for them.
func TestNodeIDMigration(t *testing.T) {
	ctx, path := context.Background(), filepath.Join(t.TempDir(), "r.db")
	db, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	for id, f := range map[string]string{"a": "openai", "b": "openai-responses", "c": "claude", "custom-embedding-d": "openai", "openai-compatible-chat-e": "openai"} {
		if _, err := db.Exec(`INSERT INTO provider_nodes (id, prefix, name, format, base_url) VALUES (?,?,?,?,'https://x')`, id, "p"+id, id, f); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()
	for range 2 { // the second start changes nothing
		if db, err = Open(ctx, path); err != nil {
			t.Fatal(err)
		}
		for _, id := range []string{"openai-compatible-chat-a", "openai-compatible-responses-b", "anthropic-compatible-c", "custom-embedding-d", "openai-compatible-chat-e"} {
			var n int
			if err := db.QueryRow(`SELECT COUNT(*) FROM provider_nodes WHERE id = ?`, id).Scan(&n); err != nil || n != 1 {
				t.Errorf("%s: %d rows, %v", id, n, err)
			}
		}
		db.Close()
	}
}
