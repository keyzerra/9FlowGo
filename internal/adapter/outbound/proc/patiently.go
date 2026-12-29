package proc

import (
	"errors"
	"io/fs"
	"runtime"
	"time"
)

// Patiently repeats for a while what Windows refuses as long as a program that
// has just ended, or a virus scanner looking at new files, still holds one.
func Patiently(limit time.Duration, do func() error) error {
	err := do()
	for end := time.Now().Add(limit); err != nil && runtime.GOOS == "windows" && !errors.Is(err, fs.ErrNotExist) && time.Now().Before(end); {
		time.Sleep(200 * time.Millisecond)
		err = do()
	}
	return err
}
