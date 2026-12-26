package tokensaver

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Filter names (parity with the original RTK port).
const (
	FilterGitDiff       = "git-diff"
	FilterGitStatus     = "git-status"
	FilterGitLog        = "git-log"
	FilterGrep          = "grep"
	FilterFind          = "find"
	FilterLs            = "ls"
	FilterTree          = "tree"
	FilterDedupLog      = "dedup-log"
	FilterSmartTruncate = "smart-truncate"
	FilterReadNumbered  = "read-numbered"
	FilterSearchList    = "search-list"
	FilterBuildOutput   = "build-output"
	FilterPytest        = "pytest"
	FilterGoTest        = "go-test"
)

// disabledFilters are lossy: when detected, the text is left untouched (no
// fall-through to another filter), exactly like the original.
var disabledFilters = map[string]bool{
	FilterGitLog: true, FilterGitDiff: true, FilterGrep: true, FilterReadNumbered: true, FilterSmartTruncate: true,
}

const (
	findPerDirMax         = 10
	findTotalDirMax       = 20
	searchListPerDirMax   = 10
	searchListTotalDirMax = 20
	lsExtSummaryTop       = 5
	deprecationKeep       = 3
	npmWarnKeep           = 5
)

var lsNoiseDirs = map[string]bool{}

func init() {
	for _, d := range []string{"node_modules", ".git", "target", "__pycache__", ".next", "dist", "build", ".cache",
		".turbo", ".vercel", ".pytest_cache", ".mypy_cache", ".tox", ".venv", "venv", "env", "coverage",
		".nyc_output", ".DS_Store", "Thumbs.db", ".idea", ".vscode", ".vs", "*.egg-info", ".eggs"} {
		lsNoiseDirs[d] = true
	}
}

type filterFunc func(string) string

func trimTrailingNewlines(s string) string { return strings.TrimRight(s, "\n") }

// ---------------- git status ----------------

var (
	reLongBranch   = regexp.MustCompile(`^On branch ([^` + jsSpaceClass + `]+)`)
	rePorcelainRow = regexp.MustCompile(`^[ MADRCU?!][ MADRCU?!] `)
	reLongStatus   = regexp.MustCompile(`^[` + jsSpaceClass + `]*(modified|new file|deleted|renamed|both modified):[` + jsSpaceClass + `]+([^\r\x{2028}\x{2029}]+)$`)
	reNothingToCom = regexp.MustCompile(`(?i)nothing to commit`)
)

func gitStatus(input string) string {
	lines := strings.Split(input, "\n")
	if len(lines) == 1 && jsTrim(lines[0]) == "" {
		return "Clean working tree"
	}
	var branch string
	var staged, modified, untracked, conflicts []string
	inUntracked := false
	for _, raw := range lines {
		if jsTrim(raw) == "" {
			inUntracked = false
			continue
		}
		if m := reLongBranch.FindStringSubmatch(raw); m != nil {
			branch = m[1]
			continue
		}
		if strings.HasPrefix(raw, "##") {
			branch = strings.TrimLeftFunc(strings.TrimPrefix(raw, "##"), jsSpace)
			continue
		}
		if strings.HasPrefix(raw, "Untracked files:") {
			inUntracked = true
			continue
		}
		if inUntracked {
			if p := jsTrim(raw); !strings.HasPrefix(p, "(") {
				untracked = append(untracked, p)
			}
			continue
		}
		if len(raw) >= 3 && rePorcelainRow.MatchString(raw) {
			x, y, file := raw[0], raw[1], raw[3:]
			if raw[:2] == "??" {
				untracked = append(untracked, file)
				continue
			}
			if strings.IndexByte("MADRC", x) >= 0 {
				staged = append(staged, file)
			} else if x == 'U' {
				conflicts = append(conflicts, file)
			}
			if y == 'M' || y == 'D' {
				modified = append(modified, file)
			}
			continue
		}
		if m := reLongStatus.FindStringSubmatch(raw); m != nil {
			p := jsTrim(m[2])
			switch m[1] {
			case "both modified":
				conflicts = append(conflicts, p)
			case "modified", "deleted":
				modified = append(modified, p)
			default:
				staged = append(staged, p)
			}
		}
	}
	total := len(staged) + len(modified) + len(untracked) + len(conflicts)
	if total == 0 && branch == "" && !reNothingToCom.MatchString(input) {
		return input
	}
	var b strings.Builder
	if branch != "" {
		fmt.Fprintf(&b, "* %s\n", branch)
	}
	section := func(label string, files []string) {
		if len(files) == 0 {
			return
		}
		fmt.Fprintf(&b, "%s: %d files\n", label, len(files))
		for _, f := range files {
			fmt.Fprintf(&b, "   %s\n", f)
		}
	}
	section("+ Staged", staged)
	section("~ Modified", modified)
	section("? Untracked", untracked)
	section("conflicts", conflicts)
	if total == 0 {
		b.WriteString("clean — nothing to commit\n")
	}
	return trimTrailingNewlines(b.String())
}

// ---------------- pytest ----------------

var (
	reANSICSI        = regexp.MustCompile("\x1b\\[[0-?]*[ -/]*[@-~]")
	reANSIOSC        = regexp.MustCompile("\x1b\\][\\s\\S]*?(?:\x07|\x1b\\\\)")
	reFailureHeader  = regexp.MustCompile(`^=+ (FAILURES|ERRORS) =+$`)
	reNpmDeprecated  = regexp.MustCompile(`(?i)^npm warn deprecated`)
	reNpmWarn        = regexp.MustCompile(`(?i)^(npm|yarn) warn`)
	reProgressCompil = regexp.MustCompile(`(?i)^Compiling[` + jsSpaceClass + `]+[^` + jsSpaceClass + `]+`)
	reProgressDownl  = regexp.MustCompile(`(?i)^(Downloading|Downloaded)[` + jsSpaceClass + `]+[^` + jsSpaceClass + `]+|^Fetching[` + jsSpaceClass + `]+`)
	reProgressPip    = regexp.MustCompile(`(?i)^(Collecting[` + jsSpaceClass + `]+[^` + jsSpaceClass + `]+|Using cached[` + jsSpaceClass + `]+[^` + jsSpaceClass + `]+|Requirement already satisfied:)`)
)

func pytest(input string) string {
	text := input
	if strings.Contains(text, "\x1b") {
		text = reANSICSI.ReplaceAllString(text, "")
	}
	lines := strings.Split(text, "\n")
	for i, l := range lines {
		if reFailureHeader.MatchString(jsTrim(l)) {
			return trimTrailingNewlines(strings.Join(lines[i:], "\n"))
		}
	}
	return text
}

// ---------------- go test -json ----------------

var goTestActions = map[string]bool{"run": true, "pause": true, "cont": true, "pass": true, "bench": true,
	"fail": true, "output": true, "skip": true, "start": true, "build-output": true, "build-fail": true}

type goTestEvent struct {
	Action      string   `json:"Action"`
	Package     string   `json:"Package"`
	Test        string   `json:"Test"`
	Output      *string  `json:"Output"`
	Elapsed     *float64 `json:"Elapsed"`
	ImportPath  string   `json:"ImportPath"`
	FailedBuild string   `json:"FailedBuild"`
}

func parseGoTestEvent(line string) *goTestEvent {
	t := strings.TrimPrefix(jsTrim(line), "\ufeff")
	if !strings.HasPrefix(t, "{") {
		return nil
	}
	var ev goTestEvent
	if err := json.Unmarshal([]byte(t), &ev); err != nil || ev.Action == "" {
		return nil
	}
	return &ev
}

func isGoTestJSON(text string) bool {
	for _, raw := range strings.Split(text, "\n") {
		t := jsTrim(raw)
		if t == "" || strings.HasPrefix(t, "go: downloading ") {
			continue
		}
		ev := parseGoTestEvent(t)
		if ev == nil || !goTestActions[ev.Action] {
			return false
		}
		if ev.Package != "" || ev.Test != "" || ev.Output != nil || ev.Elapsed != nil {
			return true
		}
	}
	return false
}

type goPkg struct {
	pass, fail, skip                    int
	failedTests, pkgOutput, buildErrors []string
	buildFailed, pkgFailed              bool
	buildImport                         string
}

func compactPackage(name string) string {
	if name == "" {
		return "unknown"
	}
	if i := strings.LastIndexByte(name, '/'); i >= 0 {
		return name[i+1:]
	}
	return name
}

func goTest(input string) string {
	if !isGoTestJSON(input) {
		return input
	}
	var order []string
	pkgs := map[string]*goPkg{}
	pkgFor := func(n string) *goPkg {
		if n == "" {
			n = "unknown"
		}
		p, ok := pkgs[n]
		if !ok {
			p = &goPkg{}
			pkgs[n] = p
			order = append(order, n)
		}
		return p
	}
	buildByImport := map[string][]string{}
	outputs := map[string][]string{}
	var residual []string
	for _, raw := range strings.Split(input, "\n") {
		ev := parseGoTestEvent(raw)
		if ev == nil || !goTestActions[ev.Action] {
			if jsTrim(raw) != "" {
				residual = append(residual, raw)
			}
			continue
		}
		switch ev.Action {
		case "build-output":
			if ev.ImportPath != "" && ev.Output != nil {
				buildByImport[ev.ImportPath] = append(buildByImport[ev.ImportPath], jsTrimRight(*ev.Output))
			}
			continue
		case "build-fail":
			continue
		}
		p := pkgFor(ev.Package)
		switch ev.Action {
		case "output":
			if ev.Output == nil {
				continue
			}
			out := jsTrimRight(*ev.Output)
			if ev.Test != "" {
				pkgName := ev.Package
				if pkgName == "" {
					pkgName = "unknown"
				}
				k := pkgName + "\x00" + ev.Test
				outputs[k] = append(outputs[k], out)
			} else if jsTrim(*ev.Output) != "" {
				p.pkgOutput = append(p.pkgOutput, out)
			}
		case "pass":
			if ev.Test != "" {
				p.pass++
			}
		case "skip":
			if ev.Test != "" {
				p.skip++
			}
		case "fail":
			switch {
			case ev.Test != "":
				p.fail++
				p.failedTests = append(p.failedTests, ev.Test)
			case ev.FailedBuild != "":
				p.buildFailed, p.buildImport = true, ev.FailedBuild
			default:
				p.pkgFailed = true
			}
		}
	}
	var totPass, totFail, totSkip, totBuild, totPkg int
	for _, n := range order {
		p := pkgs[n]
		totPass, totFail, totSkip = totPass+p.pass, totFail+p.fail, totSkip+p.skip
		if p.buildFailed {
			p.buildErrors = buildByImport[p.buildImport]
			totBuild++
		}
		if p.pkgFailed && p.fail == 0 && !p.buildFailed {
			totPkg++
		}
	}
	if totPass == 0 && totFail == 0 && totBuild == 0 && totPkg == 0 {
		return input
	}
	var out []string
	header := fmt.Sprintf("Go test: %d passed, %d failed", totPass, totFail+totBuild+totPkg)
	if totSkip > 0 {
		header += fmt.Sprintf(", %d skipped", totSkip)
	}
	out = append(out, fmt.Sprintf("%s in %d packages", header, len(order)))
	for _, n := range order {
		p := pkgs[n]
		if !p.pkgFailed || p.fail > 0 || p.buildFailed {
			continue
		}
		out = append(out, "\n"+compactPackage(n)+" [FAIL]")
		for _, l := range p.pkgOutput {
			out = append(out, "  "+jsTrim(l))
		}
	}
	for _, n := range order {
		p := pkgs[n]
		if !p.buildFailed {
			continue
		}
		out = append(out, "\n"+compactPackage(n)+" [build failed]")
		for _, l := range p.buildErrors {
			if t := jsTrim(l); t != "" && !strings.HasPrefix(t, "#") {
				out = append(out, "  "+t)
			}
		}
	}
	for _, n := range order {
		p := pkgs[n]
		if p.fail == 0 {
			continue
		}
		out = append(out, fmt.Sprintf("\n%s (%d passed, %d failed)", compactPackage(n), p.pass, p.fail))
		for _, tname := range p.failedTests {
			out = append(out, "  [FAIL] "+tname)
			for _, l := range outputs[n+"\x00"+tname] {
				out = append(out, "     "+jsTrim(l))
			}
		}
	}
	if res := trimTrailingNewlines(strings.Join(residual, "\n")); jsTrim(res) != "" {
		out = append(out, "\n"+res)
	}
	return trimTrailingNewlines(strings.Join(out, "\n"))
}

// ---------------- build output ----------------

type progressKind struct {
	re      *regexp.Regexp
	summary string
}

var progressKinds = []*progressKind{
	{reProgressCompil, "Compiled %d packages"},
	{reProgressDownl, "Downloaded %d packages"},
	{reProgressPip, "Resolved %d pip requirement lines"},
}

func buildOutput(input string) string {
	var out []string
	var runKind *progressKind
	var runLines []string
	flush := func() {
		if runKind == nil {
			return
		}
		if len(runLines) > 1 {
			out = append(out, fmt.Sprintf(runKind.summary, len(runLines)))
		} else {
			out = append(out, runLines...)
		}
		runKind, runLines = nil, nil
	}
	deprecations, deprecationSlot := 0, -1
	npmWarnings, npmWarnSlot := 0, -1
	prevBlank := false
	for _, line := range strings.Split(input, "\n") {
		t := jsTrim(line)
		var kind *progressKind
		if t != "" {
			for _, k := range progressKinds {
				if k.re.MatchString(t) {
					kind = k
					break
				}
			}
		}
		if kind != nil {
			if runKind != kind {
				flush()
			}
			runKind = kind
			runLines = append(runLines, line)
			prevBlank = false
			continue
		}
		flush()
		if t == "" {
			if !prevBlank {
				out = append(out, line)
			}
			prevBlank = true
			continue
		}
		prevBlank = false
		if reNpmDeprecated.MatchString(t) {
			deprecations++
			if deprecations <= deprecationKeep {
				out = append(out, line)
			} else if deprecationSlot == -1 {
				out = append(out, "")
				deprecationSlot = len(out) - 1
			}
			continue
		}
		if reNpmWarn.MatchString(t) {
			npmWarnings++
			if npmWarnings <= npmWarnKeep {
				out = append(out, line)
			} else if npmWarnSlot == -1 {
				out = append(out, "")
				npmWarnSlot = len(out) - 1
			}
			continue
		}
		out = append(out, line)
	}
	flush()
	if deprecationSlot != -1 {
		out[deprecationSlot] = fmt.Sprintf("... +%d more deprecated packages", deprecations-deprecationKeep)
	}
	if npmWarnSlot != -1 {
		out[npmWarnSlot] = fmt.Sprintf("... +%d more warnings", npmWarnings-npmWarnKeep)
	}
	if res := trimTrailingNewlines(strings.Join(out, "\n")); res != "" {
		return res
	}
	return input
}

// ---------------- find / search list ----------------

func groupByDir(paths []string, windows bool) (map[string][]string, []string) {
	byDir := map[string][]string{}
	for _, p := range paths {
		sep := strings.LastIndexByte(p, '/')
		if windows {
			if i := strings.LastIndexByte(p, '\\'); i > sep {
				sep = i
			}
		}
		dir, base := ".", p
		if sep >= 0 {
			dir, base = p[:sep], p[sep+1:]
			if dir == "" {
				dir = "/"
			}
		}
		byDir[dir] = append(byDir[dir], base)
	}
	dirs := make([]string, 0, len(byDir))
	for d := range byDir {
		dirs = append(dirs, d)
	}
	sort.Strings(dirs)
	return byDir, dirs
}

func find(input string) string {
	var lines []string
	for _, l := range strings.Split(input, "\n") {
		if jsTrim(l) != "" {
			lines = append(lines, l)
		}
	}
	if len(lines) == 0 {
		return input
	}
	byDir, dirs := groupByDir(lines, true)
	var b strings.Builder
	fmt.Fprintf(&b, "%d files in %d dirs:\n\n", len(lines), len(dirs))
	for i, d := range dirs {
		if i >= findTotalDirMax {
			break
		}
		files := byDir[d]
		fmt.Fprintf(&b, "%s/  (%d)\n", strings.ReplaceAll(d, "\\", "/"), len(files))
		for j, f := range files {
			if j >= findPerDirMax {
				break
			}
			fmt.Fprintf(&b, "  %s\n", f)
		}
		if len(files) > findPerDirMax {
			fmt.Fprintf(&b, "  +%d\n", len(files)-findPerDirMax)
		}
	}
	if len(dirs) > findTotalDirMax {
		fmt.Fprintf(&b, "\n+%d more dirs\n", len(dirs)-findTotalDirMax)
	}
	return b.String()
}

var reSearchListHeader = regexp.MustCompile(`^Result of search in '[^']*' \(total (\d+) files?\):`)

func searchList(input string) string {
	lines := strings.Split(input, "\n")
	header := lines[0]
	var paths []string
	for _, raw := range lines[1:] {
		if t := jsTrim(raw); strings.HasPrefix(t, "- ") {
			paths = append(paths, t[2:])
		}
	}
	if len(paths) == 0 {
		return input
	}
	byDir, dirs := groupByDir(paths, false)
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n%d files in %d dirs:\n\n", header, len(paths), len(dirs))
	for i, d := range dirs {
		if i >= searchListTotalDirMax {
			break
		}
		names := byDir[d]
		fmt.Fprintf(&b, "%s/ (%d):\n", d, len(names))
		for j, n := range names {
			if j >= searchListPerDirMax {
				break
			}
			fmt.Fprintf(&b, "  %s\n", n)
		}
		if len(names) > searchListPerDirMax {
			fmt.Fprintf(&b, "  +%d\n", len(names)-searchListPerDirMax)
		}
		b.WriteString("\n")
	}
	if len(dirs) > searchListTotalDirMax {
		fmt.Fprintf(&b, "+%d more dirs\n", len(dirs)-searchListTotalDirMax)
	}
	return trimTrailingNewlines(b.String())
}

// ---------------- tree ----------------

func tree(input string) string {
	var out []string
	for _, l := range strings.Split(input, "\n") {
		if strings.Contains(l, "director") && strings.Contains(l, "file") {
			continue
		}
		if jsTrim(l) == "" && len(out) == 0 {
			continue
		}
		out = append(out, l)
	}
	for len(out) > 0 && jsTrim(out[len(out)-1]) == "" {
		out = out[:len(out)-1]
	}
	return strings.Join(out, "\n")
}

// ---------------- ls -la ----------------

var reLsDate = regexp.MustCompile(`[` + jsSpaceClass + `]+(Jan|Feb|Mar|Apr|May|Jun|Jul|Aug|Sep|Oct|Nov|Dec)[` + jsSpaceClass + `]+\d{1,2}[` + jsSpaceClass + `]+(\d{4}|\d{2}:\d{2})[` + jsSpaceClass + `]+`)

func humanSize(n int) string {
	switch {
	case n >= 1048576:
		return fmt.Sprintf("%.1fM", float64(n)/1048576)
	case n >= 1024:
		return fmt.Sprintf("%.1fK", float64(n)/1024)
	}
	return fmt.Sprintf("%dB", n)
}

func ls(input string) string {
	var dirs []string
	type file struct{ name, size string }
	var files []file
	var extOrder []string
	byExt := map[string]int{}
	for _, line := range strings.Split(input, "\n") {
		if strings.HasPrefix(line, "total ") || line == "" {
			continue
		}
		loc := reLsDate.FindStringIndex(line)
		if loc == nil {
			continue
		}
		name := line[loc[1]:]
		before := strings.FieldsFunc(line[:loc[0]], jsSpace)
		if len(before) < 4 || name == "." || name == ".." {
			continue
		}
		fileType := before[0][0]
		size := 0
		for i := len(before) - 1; i >= 0; i-- {
			if n, err := strconv.Atoi(before[i]); err == nil && strconv.Itoa(n) == before[i] {
				size = n
				break
			}
		}
		if lsNoiseDirs[name] {
			dirs = append(dirs, name)
			continue
		}
		switch fileType {
		case 'd':
			dirs = append(dirs, name)
		case '-', 'l':
			ext := "no ext"
			if dot := strings.LastIndexByte(name, '.'); dot > 0 {
				ext = name[dot:]
			}
			if _, ok := byExt[ext]; !ok {
				extOrder = append(extOrder, ext)
			}
			byExt[ext]++
			files = append(files, file{name, humanSize(size)})
		}
	}
	if len(dirs) == 0 && len(files) == 0 {
		return input
	}
	var b strings.Builder
	for _, d := range dirs {
		b.WriteString(d + "/\n")
	}
	for _, f := range files {
		fmt.Fprintf(&b, "%s  %s\n", f.name, f.size)
	}
	fmt.Fprintf(&b, "\nSummary: %d files, %d dirs", len(files), len(dirs))
	if len(extOrder) > 0 {
		sort.SliceStable(extOrder, func(i, j int) bool { return byExt[extOrder[i]] > byExt[extOrder[j]] })
		var parts []string
		for i, e := range extOrder {
			if i >= lsExtSummaryTop {
				break
			}
			parts = append(parts, fmt.Sprintf("%d %s", byExt[e], e))
		}
		b.WriteString(" (" + strings.Join(parts, ", "))
		if len(extOrder) > lsExtSummaryTop {
			fmt.Fprintf(&b, ", +%d more", len(extOrder)-lsExtSummaryTop)
		}
		b.WriteString(")")
	}
	return b.String()
}

// ---------------- dedup log ----------------

func dedupLog(input string) string {
	var out []string
	prev, havePrev := "", false
	run, blanks := 0, 0
	flush := func() {
		if havePrev && run > 1 {
			out = append(out, fmt.Sprintf("  ... (%d duplicate lines)", run-1))
		}
	}
	for _, line := range strings.Split(input, "\n") {
		if jsTrim(line) == "" {
			if blanks < 1 {
				out = append(out, line)
			}
			blanks++
			flush()
			havePrev, run = false, 0
			continue
		}
		blanks = 0
		if havePrev && line == prev {
			run++
			continue
		}
		flush()
		out = append(out, line)
		prev, havePrev, run = line, true, 1
	}
	flush()
	return strings.Join(out, "\n")
}
