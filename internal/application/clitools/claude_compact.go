package clitools

import (
	"regexp"
	"strings"
)

// A separate model for Claude Code's conversation compaction (9router
// shared/constants/cliTools.js). Claude Code sends the choice as a custom
// header; the gateway uses it for compaction requests only.

// CompactHeader carries the compact model.
const CompactHeader = "x-9flowgo-compact-model"

// OldCompactHeader is its name in settings written by 9router.
const OldCompactHeader = "x-9router-compact-model"

const (
	compactRestore       = "_9flowgoCompactRestore"
	legacyCompactRestore = "_9routerCompactRestore"
)

var printable = regexp.MustCompile(`^[\x20-\x7E]+$`)

// ValidCompactModel accepts a model name that fits in one header line.
func ValidCompactModel(m string) bool {
	return len(m) <= 512 && printable.MatchString(m) && !strings.Contains(m, ",") &&
		strings.TrimSpace(strings.TrimSuffix(strings.ToLower(strings.TrimSpace(m)), "[1m]")) != ""
}

// compactHeaders splits ANTHROPIC_CUSTOM_HEADERS into our model and the rest.
func compactHeaders(custom string) (model, other string) {
	var rest []string
	for _, line := range strings.Split(strings.ReplaceAll(custom, "\r\n", "\n"), "\n") {
		k, v, ok := strings.Cut(line, ":")
		if k = strings.TrimSpace(k); ok && (strings.EqualFold(k, CompactHeader) || strings.EqualFold(k, OldCompactHeader)) {
			model = strings.TrimSpace(v)
			continue
		}
		if line != "" {
			rest = append(rest, line)
		}
	}
	return model, strings.Join(rest, "\n")
}

// setCompactModel turns the compact model on, or off with "" (restoring the
// preferences it had changed).
func setCompactModel(o *object, model string) {
	env := o.child("env", true)
	current, other := compactHeaders(env.str("ANTHROPIC_CUSTOM_HEADERS"))
	prev := o.child(compactRestore, false)
	if model != "" {
		if prev == nil {
			prev = o.child(compactRestore, true)
			if v, ok := env.get("CLAUDE_CODE_GATEWAY_HINT_HEADERS"); ok {
				prev.set("hints", v)
			}
			if v, ok := o.get("precomputeCompactionEnabled"); ok {
				prev.set("precompute", v)
			}
		}
		o.set("precomputeCompactionEnabled", false)
		env.set("CLAUDE_CODE_GATEWAY_HINT_HEADERS", "1")
		env.set("ANTHROPIC_CUSTOM_HEADERS", strings.TrimPrefix(other+"\n"+CompactHeader+": "+model, "\n"))
		return
	}
	if current == "" && prev == nil {
		return
	}
	if other != "" {
		env.set("ANTHROPIC_CUSTOM_HEADERS", other)
	} else {
		env.del("ANTHROPIC_CUSTOM_HEADERS")
	}
	if prev == nil {
		return
	}
	restore := func(from *object, key, saved string, ours any) {
		if v, _ := from.get(key); v != ours {
			return // changed by the user since
		}
		if v, ok := prev.get(saved); ok {
			from.set(key, v)
		} else {
			from.del(key)
		}
	}
	restore(env, "CLAUDE_CODE_GATEWAY_HINT_HEADERS", "hints", "1")
	restore(o, "precomputeCompactionEnabled", "precompute", false)
	o.del(compactRestore)
}
