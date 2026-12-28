package configfs

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestWriteBackupModeAndSymlink(t *testing.T) {
	dir := t.TempDir()
	var f Files

	// New file: created 0600 with parent dirs.
	p := filepath.Join(dir, "a", "b", "cfg.json")
	if err := f.Write(p, []byte("one")); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(p); runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Fatalf("new config must be 0600, got %v", fi.Mode().Perm())
	}
	if _, err := os.Stat(p + BackupSuffix); !os.IsNotExist(err) {
		t.Fatal("no backup for a file that did not exist")
	}

	// Existing file: original backed up once, mode kept.
	_ = os.Chmod(p, 0o640)
	_ = f.Write(p, []byte("two"))
	_ = f.Write(p, []byte("three"))
	if b, _ := os.ReadFile(p + BackupSuffix); string(b) != "one" {
		t.Fatalf("backup must hold the original, got %q", b)
	}
	if fi, _ := os.Stat(p); runtime.GOOS != "windows" && fi.Mode().Perm() != 0o640 {
		t.Fatalf("mode must be kept, got %v", fi.Mode().Perm())
	}

	// Symlinked dotfile: the link stays, its target is updated.
	real := filepath.Join(dir, "dotfiles", "settings.json")
	_ = os.MkdirAll(filepath.Dir(real), 0o700)
	_ = os.WriteFile(real, []byte("orig"), 0o600)
	link := filepath.Join(dir, "settings.json")
	_ = os.Symlink(real, link)
	if err := f.Write(link, []byte("new")); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Lstat(link); fi.Mode()&os.ModeSymlink == 0 {
		t.Fatal("symlink must be preserved")
	}
	if b, _ := os.ReadFile(real); string(b) != "new" {
		t.Fatalf("symlink target not updated: %q", b)
	}
	b, ok, err := f.Read(filepath.Join(dir, "missing"))
	if b != nil || ok || err != nil {
		t.Fatal("missing file must read as not existing")
	}
}

// A backup from before the rename is still the user's original: no second one,
// which would hold a file the program had already changed.
func TestOldBackupNameCounts(t *testing.T) {
	p := filepath.Join(t.TempDir(), "c.json")
	for name, text := range map[string]string{p: "changed earlier", p + oldBackupSuffix: "original"} {
		if err := os.WriteFile(name, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := (Files{}).Write(p, []byte("new")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(p + BackupSuffix); !os.IsNotExist(err) {
		t.Errorf("a second backup was made: %v", err)
	}
	if b, _ := os.ReadFile(p + oldBackupSuffix); string(b) != "original" {
		t.Errorf("old backup = %q", b)
	}
}

func TestNoBackupOfOurOwnFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "crush.json")
	for _, s := range []string{`{"9flowgo":{"api_key":"sk-1"}}`, `{}`} { // Apply makes it, Reset empties it
		if err := (Files{}).Write(path, []byte(s)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(path + BackupSuffix); err == nil {
		t.Error("the key is still in a backup")
	}
}
