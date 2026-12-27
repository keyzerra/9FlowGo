package main

import (
	"context"
	"os"
	"testing"
)

// A new installation has seen its version; a data folder from before has not.
func TestSeenVersion(t *testing.T) {
	defer func(v string) { version = v }(version)
	version = "0.1.4"
	dir := t.TempDir()
	open := func() string {
		a, err := openApp(context.Background(), config{DataDir: dir})
		if err != nil {
			t.Fatal(err)
		}
		a.db.Close()
		return seenFile(dir).Load()
	}
	if got := open(); got != "0.1.4" {
		t.Fatalf("new: %q", got)
	}
	version = "0.1.5"
	if got := open(); got != "0.1.4" {
		t.Fatalf("updated: %q", got)
	}
	if err := os.Remove(seenFile(dir).path()); err != nil {
		t.Fatal(err)
	}
	if got := open(); got != "" {
		t.Fatalf("from before 0.1.4: %q", got)
	}
}
