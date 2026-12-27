package selfupdate

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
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
// while it runs, and returns the name it got. An ".old" from before can still
// be running, or be kept by a scanner, and then neither goes away nor lets
// itself be replaced: the program gets another name starting with it.
func MoveAside(exe string) (string, error) {
	old, to := exe+".old", ""
	err := whileBusy(func() error {
		left, _ := filepath.Glob(globQuote(old) + "*")
		for _, f := range left {
			_ = os.Remove(f)
		}
		to = old
		if _, err := os.Lstat(old); !errors.Is(err, fs.ErrNotExist) {
			to += "-" + strconv.FormatInt(time.Now().UnixNano(), 36)
		}
		return os.Rename(exe, to)
	}, busy, renamePause)
	return to, err
}

// globQuote keeps a folder with a bracket in its name from being a pattern.
// Windows has no escape character for it, but a "?" fits any.
func globQuote(path string) string {
	return strings.NewReplacer("[", "?", "*", "?").Replace(path)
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
