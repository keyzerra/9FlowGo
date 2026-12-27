package selfupdate

import (
	"errors"
	"os"
	"runtime"
	"syscall"
	"time"
)

// Windows refuses to rename a program while something has it open, and a virus
// scanner opens it for a moment after it was written or run.

const (
	renameTries = 40
	renamePause = 250 * time.Millisecond
)

// MoveAside renames the program to its ".old" name, which works on Windows
// while it runs, and returns that name.
func MoveAside(exe string) (string, error) {
	old := exe + ".old"
	return old, whileBusy(func() error {
		_ = os.Remove(old)
		return os.Rename(exe, old)
	}, busy, renamePause)
}

func rename(from, to string) error {
	return whileBusy(func() error { return os.Rename(from, to) }, busy, renamePause)
}

// whileBusy repeats do as long as it fails because the file is in use.
func whileBusy(do func() error, busy func(error) bool, pause time.Duration) error {
	err := do()
	for i := 1; i < renameTries && err != nil && busy(err); i++ {
		time.Sleep(pause)
		err = do()
	}
	return err
}

func busy(err error) bool {
	var code syscall.Errno
	if runtime.GOOS != "windows" || !errors.As(err, &code) {
		return false
	}
	// ERROR_ACCESS_DENIED, ERROR_SHARING_VIOLATION, ERROR_LOCK_VIOLATION
	return code == 5 || code == 32 || code == 33
}
