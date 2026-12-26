// Package mitm ports 9router src/mitm: a local HTTPS proxy that intercepts
// the chat requests of IDE tools (Antigravity, GitHub Copilot, Kiro) on this
// machine and routes the mapped models through the gateway.
//
// The proxy needs port 443, so it runs as a separate, elevated process: the
// same binary started as "9flow-go mitm-server" (RunServer). Manager, used by
// the dashboard API, creates the root CA, trusts it, edits the hosts file and
// starts and stops that process.
package mitm

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// DefaultRouterBase is where intercepted requests go when mitmRouterBaseUrl
// is not set.
const DefaultRouterBase = "http://localhost:20128"

// ServerCommand is the subcommand that runs the proxy process.
const ServerCommand = "mitm-server"

const defaultTargetHost = "daily-cloudcode-pa.googleapis.com"

// tools lists the tools in the original's order.
var tools = []string{"antigravity", "copilot", "kiro", "cursor"}

// ToolHosts are the hosts redirected to 127.0.0.1 per tool
// (src/shared/constants/mitmToolHosts.js).
var ToolHosts = map[string][]string{
	"antigravity": {"daily-cloudcode-pa.googleapis.com", "cloudcode-pa.googleapis.com"},
	"copilot":     {"api.individual.githubcopilot.com"},
	"kiro":        {"runtime.us-east-1.kiro.dev", "q.us-east-1.amazonaws.com", "codewhisperer.us-east-1.amazonaws.com"},
	"cursor":      {"api2.cursor.sh"},
}

func allToolHosts() []string {
	var out []string
	for _, t := range tools {
		out = append(out, ToolHosts[t]...)
	}
	return out
}

var urlPatterns = map[string][]string{
	"antigravity": {":generateContent", ":streamGenerateContent"},
	"copilot":     {"/chat/completions", "/v1/messages", "/responses"},
	"kiro":        {"/generateAssistantResponse"},
	"cursor":      {"/BidiAppend", "/RunSSE", "/RunPoll", "/Run"},
}

// isChatRequest reports a chat turn to intercept. Kiro IDE 1.0.228+ posts to
// "/" and names the operation in x-amz-target.
func isChatRequest(tool, url, amzTarget string) bool {
	for _, p := range urlPatterns[tool] {
		if strings.Contains(url, p) {
			return true
		}
	}
	return tool == "kiro" && strings.Contains(amzTarget, "GenerateAssistantResponse")
}

// modelSynonyms maps request model names to alias keys. Identity entries of
// the original are omitted: an unknown name already stands for itself.
var modelSynonyms = map[string]map[string]string{
	"antigravity": {
		"gemini-default":             "gemini-3.8-flash-medium",
		"gemini-4-hydrogen":          "gemini-4-hydrogen-high",
		"gemini-3.5-flash-high":      "gemini-3.8-flash-high",
		"gemini-3.5-flash-medium":    "gemini-3.8-flash-medium",
		"gemini-3.5-flash-low":       "gemini-3.8-flash-low",
		"gemini-3.5-flash-extra-low": "gemini-3.8-flash-low",
		"gemini-3.8-flash":           "gemini-3.8-flash-medium",
		"gemini-3.1-pro-high":        "gemini-pro-agent",
		"gemini-3-pro-high":          "gemini-pro-agent",
		"gemini-3-pro-low":           "gemini-3.1-pro-low",
		"claude-sonnet-5.5":          "claude-sonnet-5-5",
		"claude-sonnet-5.5-max":      "claude-sonnet-5-5-max",
		"claude-sonnet-5.5-high":     "claude-sonnet-5-5-high",
		"claude-sonnet-5.5-medium":   "claude-sonnet-5-5-medium",
		"claude-sonnet-5.5-low":      "claude-sonnet-5-5-low",
		"claude-sonnet-5-5-thinking": "claude-sonnet-5-5",
		"claude-sonnet-5.5-thinking": "claude-sonnet-5-5",
		"claude-opus-5.5":            "claude-opus-5-5",
		"claude-opus-5.5-max":        "claude-opus-5-5-max",
		"claude-opus-5.5-high":       "claude-opus-5-5-high",
		"claude-opus-5.5-medium":     "claude-opus-5-5-medium",
		"claude-opus-5.5-low":        "claude-opus-5-5-low",
		"claude-opus-5-5-thinking":   "claude-opus-5-5",
		"claude-opus-5.5-thinking":   "claude-opus-5-5",
		"claude-sonnet-4.6":          "claude-sonnet-4-6",
		"claude-opus-4.6":            "claude-opus-4-6-thinking",
		"claude-opus-4.6-thinking":   "claude-opus-4-6-thinking",
	},
}

type modelPattern struct {
	match *regexp.Regexp
	alias string
}

func pat(re, alias string) modelPattern { return modelPattern{regexp.MustCompile("(?i)" + re), alias} }

// modelPatterns catch renamed variants; order matters.
var modelPatterns = map[string][]modelPattern{
	"antigravity": {
		pat(`flash.*extra.*low|extra.*low.*flash|flash.*low|low.*flash`, "gemini-3.8-flash-low"),
		pat(`flash.*medium|medium.*flash`, "gemini-3.8-flash-medium"),
		pat(`flash.*agent|agent.*flash|flash`, "gemini-3.8-flash-high"),
		pat(`pro.*low|low.*pro`, "gemini-3.1-pro-low"),
		pat(`gemini.*pro|pro.*gemini`, "gemini-pro-agent"),
		pat(`opus.*5[.-]5.*max|5[.-]5.*opus.*max`, "claude-opus-5-5-max"),
		pat(`opus.*5[.-]5.*high|5[.-]5.*opus.*high`, "claude-opus-5-5-high"),
		pat(`opus.*5[.-]5.*medium|5[.-]5.*opus.*medium`, "claude-opus-5-5-medium"),
		pat(`opus.*5[.-]5.*low|5[.-]5.*opus.*low`, "claude-opus-5-5-low"),
		pat(`sonnet.*5[.-]5.*max|5[.-]5.*sonnet.*max`, "claude-sonnet-5-5-max"),
		pat(`sonnet.*5[.-]5.*high|5[.-]5.*sonnet.*high`, "claude-sonnet-5-5-high"),
		pat(`sonnet.*5[.-]5.*medium|5[.-]5.*sonnet.*medium`, "claude-sonnet-5-5-medium"),
		pat(`sonnet.*5[.-]5.*low|5[.-]5.*sonnet.*low`, "claude-sonnet-5-5-low"),
		pat(`opus.*5[.-]5|5[.-]5.*opus`, "claude-opus-5-5"),
		pat(`sonnet.*5[.-]5|5[.-]5.*sonnet`, "claude-sonnet-5-5"),
		pat(`opus`, "claude-opus-4-6-thinking"),
		pat(`sonnet|claude`, "claude-sonnet-4-6"),
		pat(`gpt.*oss|oss`, "gpt-oss-120b-medium"),
	},
}

// modelNoMap are models never re-routed: Antigravity's tab autocomplete is
// latency-critical and must stay native.
var modelNoMap = map[string][]*regexp.Regexp{
	"antigravity": {regexp.MustCompile(`(?i)^tab[_-]`)},
}

func neverMapped(tool, model string) bool {
	for _, re := range modelNoMap[tool] {
		if re.MatchString(model) {
			return true
		}
	}
	return false
}

// mapModel returns the gateway model configured for a request model, "" when
// the request must pass through.
func mapModel(tool, model string, aliases *object) string {
	if model == "" || aliases == nil {
		return ""
	}
	lookup := strings.TrimPrefix(model, "models/")
	if s := modelSynonyms[tool][lookup]; s != "" {
		lookup = s
	}
	if a := str(aliases.vals[lookup]); a != "" {
		return a
	}
	for _, k := range aliases.keys {
		if a := str(aliases.vals[k]); k != "" && a != "" && (strings.HasPrefix(lookup, k) || strings.HasPrefix(k, lookup)) {
			return a
		}
	}
	for _, p := range modelPatterns[tool] {
		if a := str(aliases.vals[p.alias]); a != "" && p.match.MatchString(lookup) {
			return a
		}
	}
	return ""
}

func hostOnly(host string) string { h, _, _ := strings.Cut(host, ":"); return h }

func toolForHost(host string) string {
	h := hostOnly(host)
	for _, t := range tools {
		for _, th := range ToolHosts[t] {
			if h == th {
				return t
			}
		}
	}
	return ""
}

func isBinary(b []byte) bool {
	if len(b) == 0 {
		return false
	}
	sample := b[:min(100, len(b))]
	n := 0
	for _, c := range sample {
		if (c < 0x20 && c != '\t' && c != '\n' && c != '\r') || c > 0x7e {
			n++
		}
	}
	return float64(n)/float64(len(sample)) > 0.3
}

var (
	urlModelRe   = regexp.MustCompile(`/models/([^/:]+)`)
	tieredModels = map[string]string{"gemini-3.6-flash-tiered": "3.6", "gemini-3.7-flash-tiered": "3.7", "gemini-3.8-flash-tiered": "3.8"}
)

// extractModel reads the model from the URL (Gemini), the body
// (OpenAI/Anthropic) or Kiro's conversationState.
func extractModel(url string, body []byte) string {
	urlModel := ""
	if m := urlModelRe.FindStringSubmatch(url); m != nil {
		urlModel = m[1]
	}
	if isBinary(body) {
		return urlModel
	}
	v, err := parseJSON(body)
	if err != nil || v == nil {
		return urlModel
	}
	if truthy(dig(v, "conversationState")) {
		return str(dig(v, "conversationState", "currentMessage", "userInputMessage", "modelId"))
	}
	model := urlModel
	if model == "" {
		model = str(dig(v, "model"))
	}
	if ver := tieredModels[strings.TrimPrefix(model, "models/")]; ver != "" {
		level := strings.ToLower(str(or(dig(v, "request", "generationConfig", "thinkingConfig", "thinkingLevel"),
			dig(v, "generationConfig", "thinkingConfig", "thinkingLevel"))))
		if level != "high" && level != "low" {
			level = "medium"
		}
		return "gemini-" + ver + "-flash-" + level
	}
	return model
}

// ---- files under DATA_DIR ----

// Dir is DATA_DIR; the files keep the original's names.
type Dir string

func (d Dir) mitm(name string) string { return filepath.Join(string(d), "mitm", name) }
func (d Dir) rootKey() string         { return d.mitm("rootCA.key") }
func (d Dir) rootCert() string        { return d.mitm("rootCA.crt") }
func (d Dir) pidFile() string         { return d.mitm(".mitm.pid") }
func (d Dir) lockFile() string        { return d.mitm(".mitm.lock") }
func (d Dir) aliasFile() string       { return d.mitm("aliases.json") }
func (d Dir) dumpDir() string         { return filepath.Join(string(d), "logs", "mitm") }
func (d Dir) ensure() error           { return os.MkdirAll(filepath.Join(string(d), "mitm"), 0o700) }

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

// readAliases returns the tool's model map from the JSON cache the manager
// writes (the elevated process does not open the database).
func (d Dir) readAliases(tool string) *object {
	b, err := os.ReadFile(d.aliasFile())
	if err != nil {
		return nil
	}
	v, err := parseJSON(b)
	if err != nil {
		return nil
	}
	o, _ := dig(v, tool).(*object)
	return o
}

func (d Dir) writeAliases(all *object) error {
	if err := d.ensure(); err != nil {
		return err
	}
	tmp := d.aliasFile() + ".tmp"
	if err := os.WriteFile(tmp, stringify(all), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, d.aliasFile())
}
