// Package skills holds the agent skills. They live at the top of the repository
// so that `npx skills add keyzerra/9FlowGo` finds them.
package skills

import "embed"

// Files has one <id>/SKILL.md per skill.
//
//go:embed */SKILL.md
var Files embed.FS
