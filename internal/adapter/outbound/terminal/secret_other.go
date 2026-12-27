//go:build !linux && !darwin && !windows

package terminal

// readsSecret is unknown here.
func (s *unixShell) readsSecret() bool { return false }
