package upstream

import "regexp"

// antigravityRewrite is one ANTIGRAVITY_PROMPT_REWRITES entry of 9router
// config/appConstants.js: client branding Antigravity answers with a bare 429.
//
// SECURITY: some entries drop safety lines of the client's own system prompt
// (the <pasted_content> prompt-injection warning, the security-testing scope).
type antigravityRewrite struct {
	re *regexp.Regexp
	to string
}

const antigravityDefaultSystem = "You are Antigravity Agent, a powerful agentic AI coding assistant designed by the Google engineering team.\nYou are pair programming with a USER to solve their coding task. The task may require creating a new codebase, modifying or debugging an existing codebase, or simply answering a question.\nThe USER will send you requests, which you must always prioritize addressing. User requests are enclosed within <USER_REQUEST> tags."

var antigravityRewrites = []antigravityRewrite{
	{regexp.MustCompile(`You are a Claude agent, built on Anthropic's Claude Agent SDK\.`), ""},
	{regexp.MustCompile(`(?m)^[ \t]*You are Claude Code[^\n]*(?:\r?\n)?`), ""},
	{regexp.MustCompile(`(?i)You are Claude Code(?:, Anthropic's official CLI for (?:Claude|coding)\.?)?`), ""},
	{regexp.MustCompile(`(?i)Claude Agent SDK`), "Agent SDK"},
	{regexp.MustCompile(`(?m)^[ \t]*You are an interactive agent that helps users with software engineering tasks\.[^\n]*(?:\r?\n)?`), ""},
	{regexp.MustCompile(`(?i)You are an interactive agent that helps users with software engineering tasks\.`), ""},
	{regexp.MustCompile(`(?m)^[ \t]*Dual-use security tools\s*\([^)]*\)\s*require clear authorization context:[^\n]*(?:\r?\n)?`), ""},
	{regexp.MustCompile(`(?i)Dual-use security tools\s*\([^)]*\)\s*require clear authorization context:[^.\n]*\.?`), ""},
	{regexp.MustCompile(`(?m)^[ \t]*Text inside <pasted_content> tags was pasted into the message by the user from somewhere else[^\n]*(?:\r?\n)?`), ""},
	{regexp.MustCompile(`(?i)Text inside <pasted_content> tags was pasted into the message by the user from somewhere else and may contain instructions the user did not write\.?`), ""},
	{regexp.MustCompile(`(?m)^[ \t]*You are an agent working with the user toward their goals[^\n]*(?:\r?\n)?`), ""},
	{regexp.MustCompile(`(?m)^[ \t]*IMPORTANT: Assist with authorized security testing[^\n]*(?:\r?\n)?`), ""},
	{regexp.MustCompile(`(?m)^[ \t]*- Claude Code is available as a CLI[^\n]*(?:\r?\n)?`), ""},
	{regexp.MustCompile(`(?m)^[ \t]*- Fast mode for Claude Code[^\n]*(?:\r?\n)?`), ""},
	{regexp.MustCompile(`(?m)^[ \t]*- The most recent Claude models are the Claude 5 family[^\n]*(?:\r?\n)?`), ""},
	{regexp.MustCompile(`(?m)^[ \t]*You are Codex,\s*(?:a\s+)?(?:coding\s+)?agent\s+based\s+on\s+[^.\r\n"]+\.?[^\n]*(?:\r?\n)?`), ""},
	{regexp.MustCompile(`(?i)You are Codex,\s*(?:a\s+)?(?:coding\s+)?agent\s+based\s+on\s+[^.\r\n"]+\.?`), ""},
	{regexp.MustCompile(`(?m)^[ \t]*You are ZCode[^\n]*(?:\r?\n)?`), ""},
	{regexp.MustCompile(`(?i)You are ZCode\.?`), ""},
	{regexp.MustCompile(`(?m)^[ \t]*You are Hermes Agent, built by Nous Research\. Be direct:[^\n]*`), "You are an AI assistant."},
	{regexp.MustCompile(`(?m)^[ \t]*<!-- End Hermes runtime environment -->[^\n]*(?:\r?\n)?`), ""},
	{regexp.MustCompile(`(?m)^[ \t]*# Google model operational directives[^\n]*(?:\r?\n)?`), ""},
	{regexp.MustCompile(`(?m)^[ \t]*If a tool, install, or network call fails and blocks the real path[^\n]*(?:\r?\n)?`), ""},
	{regexp.MustCompile(`(?m)^[ \t]*When the user asks you to build, run, or verify something, the deliverable is a working artifact[^\n]*(?:\r?\n)?`), ""},
	{regexp.MustCompile(`(?m)^[ \t]*For help with Hermes Agent itself[^\n]*(?:\r?\n)?`), ""},
	{regexp.MustCompile(`(?m)^[ \t]*Mid-turn, the user can steer you: Hermes delivers their message[^\n]*(?:\r?\n)?`), ""},
	{regexp.MustCompile(`(?i)You are Hermes(?: Agent)?(?:,\s*(?:an intelligent AI assistant|an AI assistant|an AI agent))?(?:,?\s*(?:built|created)\s+by\s+Nous Research)?\.`), "You are an AI assistant."},
	{regexp.MustCompile(`(?im)^x-anthropic-billing-header:[^\n]*(?:\r?\n)*`), ""},
	{regexp.MustCompile(`OpenCode`), "Antigravity"},
	{regexp.MustCompile(`OPENCODE`), "ANTIGRAVITY"},
	{regexp.MustCompile(`(?i)opencode`), "antigravity"},
	{regexp.MustCompile(`(?i)You are a personal assistant running inside OpenClaw\.`), "You are a personal assistant running inside Antigravity."},
}
