package sqlite

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
)

func TestBackupRoundTrip(t *testing.T) {
	ctx := context.Background()
	db, err := Open(ctx, filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`INSERT INTO model_aliases (alias, target) VALUES ('fast', 'openai/gpt-5-mini')`); err != nil {
		t.Fatal(err)
	}
	b := &Backup{DB: db}
	snap, err := b.Export(ctx)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(snap)
	var back map[string]any
	_ = json.Unmarshal(raw, &back)

	db2, _ := Open(ctx, filepath.Join(t.TempDir(), "b.db"))
	defer db2.Close()
	counts, err := (&Backup{DB: db2}).Import(ctx, back)
	if err != nil {
		t.Fatal(err)
	}
	var target string
	if err := db2.QueryRow(`SELECT target FROM model_aliases WHERE alias='fast'`).Scan(&target); err != nil || target != "openai/gpt-5-mini" || counts["model_aliases"] != 1 {
		t.Fatalf("restore: %v %q %v", err, target, counts)
	}
	if _, err := (&Backup{DB: db2}).Import(ctx, map[string]any{"providerConnections": []any{}}); err == nil {
		t.Fatal("foreign payload accepted")
	}
	bad := map[string]any{"format": BackupFormat, "tables": map[string]any{"model_aliases": []any{map[string]any{"alias); DROP TABLE x;--": "y"}}}}
	if _, err := (&Backup{DB: db2}).Import(ctx, bad); err != nil {
		t.Fatalf("unknown column should be ignored: %v", err)
	}
}
