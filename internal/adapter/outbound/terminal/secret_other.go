//go:build !linux && !darwin

package terminal

// ReadsSecret is unknown here.
func (s *Session) ReadsSecret() bool { return false }
