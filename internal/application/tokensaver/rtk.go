package tokensaver

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// RTK limits (parity with the original).
const (
	rawCap            = 10 << 20 // skip blobs above 10 MiB
	minCompressSize   = 500      // skip tiny blobs
	normalizeMinChars = 400
	detectWindow      = 1024
	smartTruncMinLine = 250
	readNumberedRatio = 0.7
)

var readToolNames = map[string]bool{"read": true, "read_file": true, "readfile": true, "read_file_v2": true,
	"view": true, "view_file": true}

var (
	reGitDiff      = regexp.MustCompile(`(?m)^diff --git `)
	reGitDiffHunk  = regexp.MustCompile(`(?m)^@@ `)
	reGitStatus    = regexp.MustCompile(`(?m)^On branch |^nothing to commit|^Changes (not |to be )|^Untracked files:`)
	reGitLog       = regexp.MustCompile(`(?m)^[*|/\\ ]*commit [0-9a-f]{7,40}$`)
	rePorcelain    = regexp.MustCompile(`^[ MADRCU?!][ MADRCU?!] [^` + jsSpaceClass + `]`)
	reBuildOutput  = regexp.MustCompile(`(?im)^(npm (warn|error|ERR!)|yarn (warn|error)|[` + jsSpaceClass + `]*Compiling[` + jsSpaceClass + `]+[^` + jsSpaceClass + `]+|[` + jsSpaceClass + `]*Downloading[` + jsSpaceClass + `]+[^` + jsSpaceClass + `]+|added \d+ package|\[ERROR\]|BUILD (SUCCESS|FAILED)|[` + jsSpaceClass + `]*Finished[` + jsSpaceClass + `]+|Successfully (installed|built)|ERROR:)`)
	reTreeGlyph    = regexp.MustCompile(`[├└]──|│  `)
	reLsRow        = regexp.MustCompile(`(?m)^[-dlbcps][rwx-]{9}`)
	reLsTotal      = regexp.MustCompile(`(?m)^total \d+$`)
	rePytest       = regexp.MustCompile(`=== test session starts`)
	reNumberedLine = regexp.MustCompile(`^[` + jsSpaceClass + `]*\d+\|`)
	reDriveLetter  = regexp.MustCompile(`^[A-Za-z]:[\\/]`)
	reDigits       = regexp.MustCompile(`^\d+$`)
)

type detected struct {
	name string
	fn   filterFunc
}

// detectFilter mirrors the original detection order: git-log, git-diff,
// git-status, pytest, go-test, build-output, porcelain, grep, find, tree, ls,
// search-list, read-numbered, dedup-log, smart-truncate.
func detectFilter(text string) *detected {
	h := jsHead(text, detectWindow)
	m := lineBreaks.Replace(h) // for the (?m) patterns
	switch {
	case reGitLog.MatchString(m):
		return &detected{FilterGitLog, nil}
	case reGitDiff.MatchString(m) || reGitDiffHunk.MatchString(m):
		return &detected{FilterGitDiff, nil}
	case reGitStatus.MatchString(m):
		return &detected{FilterGitStatus, gitStatus}
	case rePytest.MatchString(h):
		return &detected{FilterPytest, pytest}
	case isGoTestJSON(h):
		return &detected{FilterGoTest, goTest}
	case reBuildOutput.MatchString(m):
		return &detected{FilterBuildOutput, buildOutput}
	case isMostlyPorcelain(h):
		return &detected{FilterGitStatus, gitStatus}
	}
	lines := strings.Split(h, "\n")
	var nonEmpty []string
	for _, l := range lines {
		if jsTrim(l) != "" {
			nonEmpty = append(nonEmpty, l)
		}
	}
	for i, l := range nonEmpty {
		if i >= 5 {
			break
		}
		if isGrepLine(l) {
			return &detected{FilterGrep, nil}
		}
	}
	if len(nonEmpty) >= 3 && allPathLike(nonEmpty) {
		return &detected{FilterFind, find}
	}
	if reTreeGlyph.MatchString(h) {
		return &detected{FilterTree, tree}
	}
	if reLsTotal.MatchString(m) || len(reLsRow.FindAllStringIndex(m, -1)) >= 3 {
		return &detected{FilterLs, ls}
	}
	if reSearchListHeader.MatchString(h) {
		return &detected{FilterSearchList, searchList}
	}
	if len(lines) >= smartTruncMinLine && isLineNumbered(lines) {
		return &detected{FilterReadNumbered, nil}
	}
	if len(nonEmpty) >= 5 {
		return &detected{FilterDedupLog, dedupLog}
	}
	if strings.Count(text, "\n")+1 >= smartTruncMinLine {
		return &detected{FilterSmartTruncate, nil}
	}
	return nil
}

// autoDetect returns the filter to run, or nil (no match, or a disabled
// lossy filter matched: leave the text alone).
func autoDetect(text string) *detected {
	d := detectFilter(text)
	if d == nil || disabledFilters[d.name] {
		return nil
	}
	return d
}

func isGrepLine(l string) bool {
	first := strings.IndexByte(l, ':')
	if first < 0 {
		return false
	}
	second := strings.IndexByte(l[first+1:], ':')
	if second < 0 {
		return false
	}
	return reDigits.MatchString(l[first+1 : first+1+second])
}

func allPathLike(lines []string) bool {
	for _, l := range lines {
		t := jsTrim(l)
		if t == "" {
			return false
		}
		if reDriveLetter.MatchString(t) {
			continue
		}
		if strings.Contains(t, ":") || !(strings.HasPrefix(t, ".") || strings.HasPrefix(t, "/") || strings.Contains(t, "/")) {
			return false
		}
	}
	return true
}

func isMostlyPorcelain(h string) bool {
	var lines []string
	for _, l := range strings.Split(h, "\n") {
		if jsTrim(l) != "" {
			lines = append(lines, l)
		}
	}
	if len(lines) < 3 {
		return false
	}
	num, hits := 0, 0
	for _, l := range lines {
		if reNumberedLine.MatchString(l) {
			num++
		}
		if rePorcelain.MatchString(l) {
			hits++
		}
	}
	if float64(num)/float64(len(lines)) >= 0.6 {
		return false
	}
	return float64(hits)/float64(len(lines)) >= 0.6
}

func isLineNumbered(lines []string) bool {
	hits, nonEmpty := 0, 0
	for i, l := range lines {
		if i >= 100 {
			break
		}
		if l == "" {
			continue
		}
		nonEmpty++
		if reNumberedLine.MatchString(l) {
			hits++
		}
	}
	return nonEmpty >= 5 && float64(hits)/float64(nonEmpty) >= readNumberedRatio
}

// normalize removes bytes that were never displayed: ANSI styling, \r
// progress redraws, trailing blanks.
func normalize(text string) string {
	if jsLen(text) < normalizeMinChars {
		return text
	}
	out := text
	if strings.Contains(out, "\x1b") {
		out = reANSICSI.ReplaceAllString(reANSIOSC.ReplaceAllString(out, ""), "")
	}
	lines := strings.Split(out, "\n")
	for i, l := range lines {
		l = strings.TrimSuffix(l, "\r")
		if j := strings.LastIndexByte(l, '\r'); j >= 0 {
			l = l[j+1:]
		}
		lines[i] = jsTrimRight(l)
	}
	out = strings.Join(lines, "\n")
	if len(out) < len(text) {
		return out
	}
	return text
}

// Hit is one compressed tool output.
type Hit struct {
	Shape  string
	Filter string
	Saved  int
}

// RTKStats summarises one request.
type RTKStats struct {
	BytesBefore, BytesAfter int
	Hits                    []Hit
}

func (st *RTKStats) String() string {
	saved := st.BytesBefore - st.BytesAfter
	var filters []string
	for _, h := range st.Hits {
		if !slices.Contains(filters, h.Filter) {
			filters = append(filters, h.Filter)
		}
	}
	return fmt.Sprintf("saved %dB / %dB (%.1f%%) via [%s] hits=%d", saved, st.BytesBefore,
		float64(saved)/float64(max(1, st.BytesBefore))*100, strings.Join(filters, ","), len(st.Hits))
}

func (st *RTKStats) compress(text, shape, tool string) string {
	n := jsLen(text)
	st.BytesBefore += n
	keep := func() string { st.BytesAfter += n; return text }
	if n < minCompressSize || n > rawCap || readToolNames[strings.ToLower(tool)] {
		return keep()
	}
	// Normalise only when the tool is known (an unknown tool could be a reader).
	base := text
	if tool != "" {
		base = normalize(text)
	}
	out := base
	d := autoDetect(base)
	if d != nil {
		out = safeApply(d.fn, base)
	}
	if out == "" || jsLen(out) >= n {
		out = base
	}
	if out == "" || jsLen(out) >= n {
		return keep()
	}
	st.BytesAfter += jsLen(out)
	name := "normalize"
	if d != nil && out != base {
		name = d.name
	}
	st.Hits = append(st.Hits, Hit{Shape: shape, Filter: name, Saved: n - jsLen(out)})
	return out
}

// safeApply runs a filter; a panic passes the text through unchanged.
func safeApply(fn filterFunc, text string) (out string) {
	defer func() {
		if recover() != nil {
			out = text
		}
	}()
	return fn(text)
}

// CompressToolOutputs runs RTK over the tool outputs of an OpenAI, Claude,
// Responses or Kiro body, in place. Errors are never returned: RTK fails open.
func CompressToolOutputs(body map[string]any) *RTKStats {
	if state, ok := body["conversationState"].(map[string]any); ok {
		return compressKiro(state)
	}
	items, _ := body["messages"].([]any)
	if items == nil {
		items, _ = body["input"].([]any)
	}
	if items == nil {
		return nil
	}
	names := toolNames(items)
	st := &RTKStats{}
	for _, it := range items {
		msg, ok := it.(map[string]any)
		if !ok {
			continue
		}
		if msg["type"] == "function_call_output" {
			tool := names[str(msg["call_id"])]
			switch out := msg["output"].(type) {
			case string:
				msg["output"] = st.compress(out, "openai-responses-string", tool)
			case []any:
				for _, p := range out {
					if part, ok := p.(map[string]any); ok && part["type"] == "input_text" {
						if t, ok := part["text"].(string); ok {
							part["text"] = st.compress(t, "openai-responses-array", tool)
						}
					}
				}
			}
			continue
		}
		if msg["role"] == "tool" {
			tool := names[str(msg["tool_call_id"])]
			switch c := msg["content"].(type) {
			case string:
				msg["content"] = st.compress(c, "openai-tool", tool)
			case []any:
				for _, p := range c {
					if part, ok := p.(map[string]any); ok && part["type"] == "text" {
						if t, ok := part["text"].(string); ok {
							part["text"] = st.compress(t, "openai-tool-array", tool)
						}
					}
				}
			}
			continue
		}
		blocks, _ := msg["content"].([]any)
		for _, b := range blocks {
			block, ok := b.(map[string]any)
			if !ok || block["type"] != "tool_result" || block["is_error"] == true {
				continue
			}
			tool := names[str(block["tool_use_id"])]
			switch c := block["content"].(type) {
			case string:
				block["content"] = st.compress(c, "claude-string", tool)
			case []any:
				for _, p := range c {
					if part, ok := p.(map[string]any); ok && part["type"] == "text" {
						if t, ok := part["text"].(string); ok {
							part["text"] = st.compress(t, "claude-array", tool)
						}
					}
				}
			}
		}
	}
	return st
}

// compressKiro is RTK for Kiro's conversationState.
func compressKiro(state map[string]any) *RTKStats {
	turns, _ := state["history"].([]any)
	turns = append(slices.Clone(turns), state["currentMessage"])
	field := func(v any, keys ...string) any {
		for _, k := range keys {
			m, _ := v.(map[string]any)
			v = m[k]
		}
		return v
	}
	names := map[string]string{}
	for _, turn := range turns {
		uses, _ := field(turn, "assistantResponseMessage", "toolUses").([]any)
		for _, u := range uses {
			if id, name := str(field(u, "toolUseId")), str(field(u, "name")); id != "" && name != "" {
				names[id] = name
			}
		}
	}
	st := &RTKStats{}
	for _, turn := range turns {
		results, _ := field(turn, "userInputMessage", "userInputMessageContext", "toolResults").([]any)
		for _, r := range results {
			if field(r, "status") == "error" {
				continue
			}
			parts, _ := field(r, "content").([]any)
			for _, p := range parts {
				if t, ok := field(p, "text").(string); ok {
					p.(map[string]any)["text"] = st.compress(t, "kiro-tool-result", names[str(field(r, "toolUseId"))])
				}
			}
		}
	}
	return st
}

// toolNames maps tool call ids to tool names so Read results are exempt.
func toolNames(items []any) map[string]string {
	m := map[string]string{}
	for _, it := range items {
		msg, ok := it.(map[string]any)
		if !ok {
			continue
		}
		if blocks, ok := msg["content"].([]any); ok {
			for _, b := range blocks {
				if block, ok := b.(map[string]any); ok && block["type"] == "tool_use" {
					if id, name := str(block["id"]), str(block["name"]); id != "" && name != "" {
						m[id] = name
					}
				}
			}
		}
		if calls, ok := msg["tool_calls"].([]any); ok {
			for _, c := range calls {
				if call, ok := c.(map[string]any); ok {
					fn, _ := call["function"].(map[string]any)
					if id, name := str(call["id"]), str(fn["name"]); id != "" && name != "" {
						m[id] = name
					}
				}
			}
		}
		if msg["type"] == "function_call" {
			if id, name := str(msg["call_id"]), str(msg["name"]); id != "" && name != "" {
				m[id] = name
			}
		}
	}
	return m
}

func str(v any) string { s, _ := v.(string); return s }
