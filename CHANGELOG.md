# v0.1.0 (Unreleased)

First version of 9FlowGo, a rewrite of [9Router](https://github.com/decolua/9router) in Go.

## Features
- **Single binary** with the dashboard built in. No Node.js, no database server, and nothing to set up before the first run.
- **One endpoint** for OpenAI Chat Completions, OpenAI Responses, Anthropic Messages and Google Gemini clients. Requests, streams, tool calls, images and reasoning are translated between them.
- **Providers**: over 90, by account sign-in, API key or free tier, plus your own OpenAI- or Anthropic-compatible endpoints.
- **Combos** try models in order, take turns, let a small model choose, or merge several answers.
- **Accounts** switch automatically when one fails or reaches its limit, with a cooldown per model.
- **CLI Tools** writes the configuration of Claude Code, Codex, OpenCode, Cline and other tools, and can restore it.
- **Usage** shows requests, tokens and estimated cost. The numbers move as requests finish.
- **Provider traffic** is a live map: water flows to the providers that are working. One button tests every connected provider and shows why one failed.
- **Quota Tracker** groups accounts by the quota they have left.
- **Providers page** shows the ones in use as cards and the rest as a compact catalog.
- **Console Log** has a tidy view and a raw view that copies exactly as written.
- **Installers** for Linux and Windows: one line, checked by checksum, no administrator rights. `9flow-go uninstall` undoes everything. On macOS, build it from source for now.
- **Command line menu**: `9flow-go` starts the gateway and offers the dashboard, menus for providers, keys, combos and tools, and the system tray.
- **Updates**: a new version is shown in the dashboard and in the command line menu, and installed when you choose it.
- **Terminal** opens a shell in the dashboard, and **Battle Model Arena** compares two models side by side.
- **Token Saver** shortens tool output and prompts before they are sent.
- **Network**: proxy pools, relays on your own Vercel, Cloudflare, Deno or Netlify account, and public access through Cloudflare Tunnel or Tailscale.
- **Sign-in** with a password, OIDC or SAML 2.0.
- **Move from 9Router** with `9flow-go import-9router`. Backups can be restored in both applications.
- **Interface** in more than 30 languages, light and dark, on phone, tablet and desktop.
