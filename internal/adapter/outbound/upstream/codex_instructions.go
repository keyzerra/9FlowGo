package upstream

import _ "embed"

// CodexDefaultInstructions is CODEX_DEFAULT_INSTRUCTIONS of 9router
// open-sse/config/codexInstructions.js, byte for byte.
//
//go:embed codex_instructions.md
var CodexDefaultInstructions string
