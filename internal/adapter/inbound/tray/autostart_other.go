//go:build !windows

package tray

import "errors"

// Only Windows has a registry.

func runEntry() bool           { return false }
func setRunEntry(string) error { return errors.ErrUnsupported }
func removeRunEntry() error    { return errors.ErrUnsupported }
