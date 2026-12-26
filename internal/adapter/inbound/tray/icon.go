//go:build (linux || (darwin && cgo)) && !windows

package tray

import _ "embed"

//go:embed icon.png
var icon []byte
