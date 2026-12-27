package selfupdate

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// A scanner that holds the file for a second must not stop the rename.
func TestMoveAsideWaits(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "app.exe")
	if err := os.WriteFile(exe, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	name, _ := syscall.UTF16PtrFromString(exe)
	h, err := syscall.CreateFile(name, syscall.GENERIC_READ, syscall.FILE_SHARE_READ, nil, syscall.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(exe, exe+".old"); err == nil || !busy(err) {
		t.Fatalf("a held file should be busy: %v", err)
	}
	go func() { time.Sleep(time.Second); syscall.CloseHandle(h) }()
	if _, err := MoveAside(exe); err != nil {
		t.Fatal(err)
	}
}
