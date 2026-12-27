//go:build linux || darwin

package terminal

import "golang.org/x/sys/unix"

// readsSecret reports whether a program is asking for a password: it reads
// whole lines with the echo off. Shell prompts turn both off.
func (s *unixShell) readsSecret() bool {
	rc, err := s.tty.SyscallConn()
	if err != nil {
		return false
	}
	secret := false
	_ = rc.Control(func(fd uintptr) {
		t, err := unix.IoctlGetTermios(int(fd), getTermios)
		secret = err == nil && t.Lflag&unix.ICANON != 0 && t.Lflag&unix.ECHO == 0
	})
	return secret
}
