// Package configfs implements clitools.Files on the local filesystem.
package configfs

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
)

// MaxConfigBytes bounds how much of a config file is read.
// ~/.claude.json holds the
// history of every project and grows to many megabytes.
const MaxConfigBytes = 256 << 20

// BackupSuffix is appended to the original file the first time it is changed.
const BackupSuffix = ".9flow-go.bak"

// oldBackupSuffix is what it was called before; such a backup is still the original.
const oldBackupSuffix = ".routergo.bak"

// Files writes atomically (temp file + rename in the target directory), keeps
// the file mode (new files are 0600: they hold an API key), follows symlinks
// so dotfile managers keep working, and keeps one backup of the original.
type Files struct{}

func (Files) Read(path string) ([]byte, bool, error) {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, MaxConfigBytes+1))
	if err != nil {
		return nil, true, err
	}
	if len(b) > MaxConfigBytes {
		return nil, true, fmt.Errorf("config file %s is too large", path)
	}
	return b, true, nil
}

func (Files) Write(path string, data []byte) error {
	target := path
	if real, err := filepath.EvalSymlinks(path); err == nil {
		target = real
	}
	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	mode := fs.FileMode(0o600)
	if fi, err := os.Stat(target); err == nil {
		if !fi.Mode().IsRegular() {
			return fmt.Errorf("%s is not a regular file", target)
		}
		mode = fi.Mode().Perm()
		if err := backupOnce(target); err != nil {
			return fmt.Errorf("backup: %w", err)
		}
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(target)+".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), target)
}

func backupOnce(target string) error {
	bak := target + BackupSuffix
	if _, err := os.Lstat(target + oldBackupSuffix); err == nil {
		return nil
	}
	if _, err := os.Lstat(bak); err == nil {
		return nil
	}
	src, err := os.ReadFile(target)
	if err != nil {
		return err
	}
	// A file 9FlowGo made has no original: a copy would only keep its key around
	// after a reset.
	if made := []byte("9flowgo"); bytes.Contains(bytes.ToLower(src), made) || bytes.Contains(bytes.ToLower([]byte(filepath.Base(target))), made) {
		return nil
	}
	// O_EXCL: never follow or clobber something planted at the backup path.
	f, err := os.OpenFile(bak, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(src); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func (Files) OnPath(binary string) bool {
	_, err := exec.LookPath(binary)
	return err == nil
}

// List implements clitools.DirFiles. A missing directory lists as empty.
func (Files) List(dir string) ([]string, map[string]bool, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	names := make([]string, 0, len(entries))
	dirs := map[string]bool{}
	for _, e := range entries {
		names = append(names, e.Name())
		if e.IsDir() {
			dirs[e.Name()] = true
		}
	}
	return names, dirs, nil
}

// Remove implements clitools.DirFiles (regular files only).
func (Files) Remove(path string) error {
	fi, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", path)
	}
	return os.Remove(path)
}
