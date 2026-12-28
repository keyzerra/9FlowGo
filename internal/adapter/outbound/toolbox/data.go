package toolbox

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// userData are the folders and files with the settings, sign-ins and
// conversations of a tool. A name starts at the home folder, or at the base
// before its colon. Only names that belong to the tool alone may be here:
// ForgeCode also reads ~/forge, but that may as well be somebody's project.
var userData = map[string][]string{
	"claude":     {".claude", ".claude.json", ".claude.json.backup", ".claude.json.9flow-go.bak"},
	"codex":      {".codex"},
	"opencode":   {"config:opencode", "data:opencode", "state:opencode", "cache:opencode"},
	"openclaw":   {".openclaw"},
	"droid":      {".factory"},
	"cline":      {".cline"},
	"kilo":       {"config:kilo", "data:kilo", "state:kilo", "cache:kilo"},
	"amp":        {"config:amp", "data:amp", "state:amp", "cache:amp"},
	"qwen":       {".qwen"},
	"grok-build": {".grok"},
	"pi":         {".pi"},
	"omp":        {".omp"},
	"crush":      {"config:crush", "data:crush", "cache:crush", "local:crush"},
	"forge":      {".forge"},
	"codewhale":  {".codewhale"},
	"jcode":      {".jcode", "config:jcode", "support:jcode", "roaming:jcode"},
	"smelt":      {"config:smelt", "data:smelt", "state:smelt", "cache:smelt", "roaming:smelt", "local:smelt"},
	"devin":      {"config:devin", "data:devin", "state:devin", "cache:devin", "roaming:devin", "local:devin"},
	"hermes":     {"hermes:"},
}

// sharedWith names other apps that use the same data.
var sharedWith = map[string]string{
	"claude":   "Claude Code in VS Code and in the Claude app",
	"codex":    "the Codex app and Codex in VS Code",
	"opencode": "the OpenCode desktop app",
	"cline":    "Cline in VS Code",
	"kilo":     "Kilo Code in VS Code",
	"hermes":   "Hermes Desktop",
}

// Folder is a place with a tool's data.
type Folder struct {
	Path string `json:"path"`
	Size int64  `json:"size"`
}

func (m *Manager) base(name string) string {
	env := func(key string, otherwise ...string) string {
		if v := os.Getenv(key); filepath.IsAbs(v) {
			return v
		}
		return filepath.Join(append([]string{m.Home}, otherwise...)...)
	}
	switch name {
	case "config":
		return env("XDG_CONFIG_HOME", ".config")
	case "data":
		return env("XDG_DATA_HOME", ".local", "share")
	case "state":
		return env("XDG_STATE_HOME", ".local", "state")
	case "cache":
		return env("XDG_CACHE_HOME", ".cache")
	case "support":
		if m.GOOS == "darwin" {
			return filepath.Join(m.Home, "Library", "Application Support")
		}
	case "roaming":
		if m.windows() {
			return env("APPDATA", "AppData", "Roaming")
		}
	case "local":
		if m.windows() {
			return env("LOCALAPPDATA", "AppData", "Local")
		}
	}
	return ""
}

// dataPaths are the places of a tool's data that exist.
func (m *Manager) dataPaths(id string) []string {
	var out []string
	for _, name := range userData[id] {
		at := ""
		switch from, rest, ok := strings.Cut(name, ":"); {
		case from == "hermes" && ok:
			// A folder the user chose may hold other things as well.
			if at = m.hermesHome(); at != m.hermesDefault() {
				continue
			}
		case !ok:
			at = filepath.Join(m.Home, name)
		case m.base(from) != "":
			at = filepath.Join(m.base(from), rest)
		default:
			continue
		}
		if _, err := os.Lstat(at); err == nil {
			out = append(out, at)
		}
	}
	return out
}

// Data lists a tool's data with its size.
func (m *Manager) Data(id string) []Folder {
	out := []Folder{}
	for _, p := range m.dataPaths(id) {
		out = append(out, Folder{Path: p, Size: Size(p)})
	}
	return out
}

func (m *Manager) removeData(id string) error {
	var errs []error
	for _, p := range m.dataPaths(id) {
		if err := removeAll(p); err != nil {
			errs = append(errs, err)
		}
	}
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("the program is gone, but not all of its data. Close whatever still uses it and delete the rest yourself: %w", err)
	}
	return nil
}

// removeAll also removes folders without write permission, which some tools
// make. A link is removed, never what it points to.
func removeAll(path string) error {
	if os.RemoveAll(path) == nil {
		return nil
	}
	_ = filepath.WalkDir(path, func(p string, d fs.DirEntry, err error) error {
		if d != nil && d.IsDir() {
			_ = os.Chmod(p, 0o700)
		}
		return nil
	})
	return os.RemoveAll(path)
}
