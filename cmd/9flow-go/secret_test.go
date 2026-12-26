package main

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// The first run makes the secret, later runs find the same one.
func TestSavedSecret(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	first, err := savedSecret(dir, "api-key-secret")
	if err != nil || len(first) != 64 {
		t.Fatalf("first run: %q %v", first, err)
	}
	if again, err := savedSecret(dir, "api-key-secret"); err != nil || again != first {
		t.Errorf("second run: %q %v, want the first secret", again, err)
	}
	if other, _ := savedSecret(dir, "jwt-secret"); other == first {
		t.Error("two secrets are the same")
	}
	path := filepath.Join(dir, "api-key-secret")
	if info, err := os.Stat(path); err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Errorf("file mode: %v %v", info.Mode(), err)
	}
	// Written by hand, with a line break at the end.
	own := "my-own-secret-that-is-long-enough-to-keep"
	if err := os.WriteFile(path, []byte(own+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, _ := savedSecret(dir, "api-key-secret"); got != own {
		t.Errorf("own secret: %q", got)
	}
	// Something that cannot be read is reported, never replaced.
	if err := os.Mkdir(filepath.Join(dir, "broken"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := savedSecret(dir, "broken"); err == nil {
		t.Error("unreadable secret: no error")
	}
}
