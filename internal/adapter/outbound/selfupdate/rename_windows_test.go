package selfupdate

import (
	"io"
	"os"
	"os/exec"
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

// The version before the last update may still run under the ".old" name.
func TestMoveAsideOldRuns(t *testing.T) {
	if os.Getenv("STAY") != "" {
		time.Sleep(time.Minute)
		return
	}
	dir := t.TempDir()
	exe := filepath.Join(dir, "app.exe")
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	from, err := os.Open(self)
	if err != nil {
		t.Fatal(err)
	}
	defer from.Close()
	to, err := os.Create(exe + ".old")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(to, from); err != nil {
		t.Fatal(err)
	}
	to.Close()
	c := exec.Command(exe+".old", "-test.run", "TestMoveAsideOldRuns")
	c.Env = append(os.Environ(), "STAY=1")
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Process.Kill(); _ = c.Wait() }()
	if err := os.WriteFile(exe, []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(exe, exe+".old"); err == nil || !busy(err) {
		t.Fatalf("a running .old should refuse to be replaced: %v", err)
	} else {
		t.Log(err)
	}
	began := time.Now()
	got, err := MoveAside(exe)
	if err != nil || got == exe+".old" {
		t.Fatalf("%q %v", got, err)
	}
	if d := time.Since(began); d > 5*time.Second {
		t.Fatalf("took %v", d)
	}
}
