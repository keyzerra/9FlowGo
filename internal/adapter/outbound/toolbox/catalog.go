// Package toolbox installs, updates and removes the coding tools of the CLI
// Tools page. Every tool gets a folder of its own under Root and a small
// starter in BinDir, so nothing needs administrator rights and removing a tool
// leaves nothing behind. A tool the user installed is never touched.
package toolbox

import (
	"slices"
	"strings"
)

// spec says where a tool comes from. Exactly one source is set.
type spec struct {
	npm string // package on registry.npmjs.org, run with our own Node.js
	// oneBuild lists the systems where the package's own script fetches the one
	// build that runs here. npm would bring the builds for every kind of processor
	// and C library, four on Linux, so there they are left out.
	oneBuild []string
	github   *release
	devin    bool   // Cognition's manifest with checksums
	hermes   bool   // the project's own installer
	vscode   string // extension id
	page     string // a desktop app: only its download page
	retired  bool   // its makers no longer offer it
	note     string // shown before installing
	// leftovers are programs the tool fetched itself, below the home folder
	// (Hermes: below its own). Uninstalling removes them; never list a folder
	// that can hold the user's settings, conversations or files.
	leftovers []string
	bins      []string
	env       []string // set by the starter
}

// release is a GitHub release whose checksums are in the file sums, or, where
// that is "", only in GitHub's own list.
type release struct {
	repo, sums string
	// asset is "" where there is no build; {v} in it is the version.
	asset func(goos, goarch string) string
}

// specs by the tool's id on the page. The npm packages are those the projects
// name themselves; "oh-my-pi", "smelt" and "jcode" on npm belong to others.
var specs = map[string]spec{
	// Its own updater would install a second copy with the system's npm.
	"claude": {npm: "@anthropic-ai/claude-code", bins: []string{"claude"}, env: []string{"DISABLE_AUTOUPDATER=1"}},
	"codex":  {npm: "@openai/codex", bins: []string{"codex"}},
	// Version 2 moved here from "opencode-ai", which stays at 1.x.
	"opencode": {npm: "@opencode/cli", oneBuild: []string{"linux", "darwin", "windows"}, bins: []string{"opencode"}},
	"openclaw": {npm: "openclaw", bins: []string{"openclaw"}},
	"droid":    {npm: "droid", bins: []string{"droid"}},
	"cline":    {npm: "cline", bins: []string{"cline"}},
	// On Windows its script fetches nothing.
	"kilo":       {npm: "@kilocode/cli", oneBuild: []string{"linux", "darwin"}, bins: []string{"kilo", "kilocode"}, leftovers: []string{".cache/kilo/bin"}},
	"amp":        {npm: "@ampcode/cli", bins: []string{"amp"}},
	"qwen":       {npm: "@qwen-code/qwen-code", bins: []string{"qwen"}},
	"grok-build": {npm: "@xai-official/grok", bins: []string{"grok"}},
	"pi":         {npm: "@earendil-works/pi-coding-agent", bins: []string{"pi"}},
	"crush":      {github: &release{"charmbracelet/crush", "checksums.txt", crushAsset}, bins: []string{"crush"}},
	// Its npm package holds the programs of all systems, 400 MB.
	"forge": {github: &release{"tailcallhq/forgecode", "", forgeAsset}, bins: []string{"forge"}},
	// Its npm package only fetches these, and hides it when that fails.
	"codewhale":    {github: &release{"codewhale-hq/Codewhale", "codewhale-bundles-sha256.txt", codewhaleAsset}, bins: []string{"codewhale", "codew"}},
	"deepseek-tui": {retired: true, page: "https://github.com/codewhale-hq/Codewhale"},
	"jcode":        {github: &release{"1jehuang/jcode", "SHA256SUMS", jcodeAsset}, bins: []string{"jcode"}},
	"smelt":        {github: &release{"leonardcser/smelt", "SHA256SUMS", smeltAsset}, bins: []string{"smelt"}, leftovers: []string{".local/share/smelt/builtins"}},
	"omp":          {github: &release{"can1357/oh-my-pi", "SHA256SUMS.txt", ompAsset}, bins: []string{"omp"}, leftovers: []string{".omp/natives"}},
	"devin":        {devin: true, bins: []string{"devin"}},
	"hermes": {hermes: true, bins: []string{"hermes"}, note: "It takes about 3 GB and several minutes.",
		leftovers: []string{"tools", "installs", "cache/pnpm", "cache/uv", ".disk_reserve"}},
	"copilot":     {vscode: "hotrungnhan.9router-for-github-copilot"},
	"continue":    {vscode: "Continue.continue"},
	"roo":         {retired: true},
	"cursor":      {page: "https://cursor.com/download"},
	"cowork":      {page: "https://claude.com/download"},
	"antigravity": {page: "https://antigravity.google/download"},
	"kiro":        {page: "https://kiro.dev/downloads"},
}

func pick(key string, names map[string]string) string { return names[key] }

func jcodeAsset(goos, arch string) string {
	return pick(goos+"/"+arch, map[string]string{
		"linux/amd64": "jcode-linux-x86_64.tar.gz", "linux/arm64": "jcode-linux-aarch64.tar.gz",
		"darwin/amd64": "jcode-macos-x86_64.tar.gz", "darwin/arm64": "jcode-macos-aarch64.tar.gz",
		"windows/amd64": "jcode-windows-x86_64.tar.gz", "windows/arm64": "jcode-windows-aarch64.tar.gz"})
}

func smeltAsset(goos, arch string) string {
	return pick(goos+"/"+arch, map[string]string{
		"linux/amd64": "smelt-x86_64-unknown-linux-musl.tar.gz", "linux/arm64": "smelt-aarch64-unknown-linux-musl.tar.gz",
		"darwin/amd64": "smelt-x86_64-apple-darwin.tar.gz", "darwin/arm64": "smelt-aarch64-apple-darwin.tar.gz",
		"windows/amd64": "smelt-x86_64-pc-windows-msvc.tar.gz"})
}

func ompAsset(goos, arch string) string {
	return pick(goos+"/"+arch, map[string]string{
		"linux/amd64": "omp-linux-x64", "linux/arm64": "omp-linux-arm64",
		"darwin/amd64": "omp-darwin-x64", "darwin/arm64": "omp-darwin-arm64",
		"windows/amd64": "omp-windows-x64.exe", "windows/arm64": "omp-windows-arm64.exe"})
}

func crushAsset(goos, arch string) string {
	return pick(goos+"/"+arch, map[string]string{
		"linux/amd64": "crush_{v}_Linux_x86_64.tar.gz", "linux/arm64": "crush_{v}_Linux_arm64.tar.gz",
		"darwin/amd64": "crush_{v}_Darwin_x86_64.tar.gz", "darwin/arm64": "crush_{v}_Darwin_arm64.tar.gz",
		"windows/amd64": "crush_{v}_Windows_x86_64.zip", "windows/arm64": "crush_{v}_Windows_arm64.zip"})
}

func codewhaleAsset(goos, arch string) string {
	return pick(goos+"/"+arch, map[string]string{
		"linux/amd64": "codewhale-linux-x64.tar.gz", "linux/arm64": "codewhale-linux-arm64.tar.gz",
		"darwin/amd64": "codewhale-macos-x64.tar.gz", "darwin/arm64": "codewhale-macos-arm64.tar.gz",
		"windows/amd64": "codewhale-windows-x64-portable.zip", "windows/arm64": "codewhale-windows-arm64-portable.zip"})
}

func forgeAsset(goos, arch string) string {
	return pick(goos+"/"+arch, map[string]string{
		"linux/amd64": "forge-x86_64-unknown-linux-musl", "linux/arm64": "forge-aarch64-unknown-linux-musl",
		"darwin/amd64": "forge-x86_64-apple-darwin", "darwin/arm64": "forge-aarch64-apple-darwin",
		"windows/amd64": "forge-x86_64-pc-windows-msvc.exe", "windows/arm64": "forge-aarch64-pc-windows-msvc.exe"})
}

func devinTarget(goos, arch string) string {
	return pick(goos+"/"+arch, map[string]string{
		"linux/amd64": "x86_64-unknown-linux", "linux/arm64": "aarch64-unknown-linux",
		"darwin/amd64": "x86_64-apple-darwin", "darwin/arm64": "aarch64-apple-darwin",
		"windows/amd64": "x86_64-pc-windows", "windows/arm64": "aarch64-pc-windows"})
}

// names are what the makers call them.
var names = map[string]string{
	"claude": "Claude Code", "codex": "OpenAI Codex CLI", "opencode": "OpenCode", "openclaw": "OpenClaw", "droid": "Factory Droid",
	"cline": "Cline", "kilo": "Kilo Code", "amp": "Amp CLI", "qwen": "Qwen Code", "grok-build": "Grok Build", "pi": "Pi", "crush": "Crush",
	"forge": "ForgeCode", "codewhale": "CodeWhale", "jcode": "jcode", "smelt": "Smelt", "omp": "Oh My Pi", "devin": "Devin CLI",
	"hermes": "Hermes Agent", "copilot": "GitHub Copilot (VS Code)", "continue": "Continue (VS Code)",
}

// Name is that of a tool that can be installed.
func Name(id string) string { return names[id] }

// Find gives the id of a tool from its id, name or command, or "".
func Find(what string) string {
	if names[what] != "" {
		return what
	}
	for _, id := range IDs() {
		if strings.EqualFold(what, id) || strings.EqualFold(what, names[id]) || slices.Contains(specs[id].bins, what) {
			return id
		}
	}
	return ""
}
