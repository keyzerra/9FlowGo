package tray

import _ "embed"

// Windows tray icons must be ICO.
//
//go:embed icon.ico
var icon []byte
