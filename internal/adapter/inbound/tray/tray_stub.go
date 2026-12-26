//go:build !(linux || windows || (darwin && cgo))

package tray

import (
	"context"
	"errors"
)

// Supported reports whether this build has a tray.
const Supported = false

// Run is unavailable on this platform/build.
func Run(string, func(ctx context.Context)) error {
	return errors.New("tray is not supported in this build (macOS needs cgo)")
}
