//go:build !windows

package main

import (
	"os"
	"path/filepath"
	"syscall"
)

// reexec replaces this process with the (updated) executable.
func reexec() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if exe, err = filepath.EvalSymlinks(exe); err != nil {
		return err
	}
	return syscall.Exec(exe, os.Args, os.Environ())
}
