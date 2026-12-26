<div align="center">

<img src="docs/images/logo.gif" width="128" height="128" alt="9FlowGo logo">

# 9FlowGo

**High Performance AI Routing Infrastructure**

One local endpoint for every AI provider. A single binary with a web dashboard.

[![License: MIT](https://img.shields.io/badge/license-MIT-2f7a57)](LICENSE)
[![Go 1.27+](https://img.shields.io/badge/Go-1.27%2B-2f7a57?logo=go&logoColor=white)](go.mod)
![Linux, Windows](https://img.shields.io/badge/Linux%20%C2%B7%20Windows-1d3c3a)
[![Support on Saweria](https://img.shields.io/badge/support-Saweria-1d3c3a)](https://saweria.co/keyzerra)

[Quick start](#quick-start) · [Benchmark](#benchmark) · [Configuration](#configuration) · [Changelog](CHANGELOG.md) · [Bahasa Indonesia](README.id.md)

<img src="docs/images/usage.gif" width="860" alt="The Usage page: request totals and a live map of the providers at work">

</div>

## Why 9FlowGo

Coding agents and AI apps each want their own provider, format and key. 9FlowGo sits between them. Point your tools at one address, and it chooses the provider and account, translates the request, and moves to a backup when one fails or reaches its limit.

```mermaid
flowchart LR
    A[Claude Code<br/>Codex · Cline<br/>any OpenAI app] -->|one address, one key| F[9FlowGo]
    F -->|account 1| P1[Provider A]
    F -->|account 2, when 1 reaches its limit| P1
    F -->|backup| P2[Provider B]
    F -->|backup| P3[Your own endpoint]
```

## Features

- **Any client, any provider.** OpenAI Chat Completions, OpenAI Responses, Anthropic Messages and Google Gemini are translated into each other, with streaming, tool calls, images and reasoning.
- **Over 90 providers.** Sign in with an account, paste an API key, use a free tier, or add your own OpenAI- or Anthropic-compatible endpoint.
- **Automatic failover.** Use several accounts per provider, with a separate cooldown for each model.
- **Combos.** Put models behind one name: try them in order, take turns, let a small model choose, or merge several answers.
- **Setup for 28 coding tools.** Claude Code, Codex, OpenCode, Cline, Kilo Code, Factory Droid and more, configured from the dashboard or with a guide.
- **Usage and quota.** Requests, tokens, estimated cost, a live provider map, and the quota each account has left.
- **Token Saver.** Shortens tool output and prompts before they are sent.
- **More than chat.** Images, speech, transcription, video, embeddings, web search and web fetch.
- **Made to share.** API keys with model limits and budgets, password, OIDC or SAML sign-in, proxy pools, and public access through Cloudflare Tunnel or Tailscale.
- **Comfortable everywhere.** 35 languages, light and dark, on phone, tablet and desktop.

<table>
  <tr>
    <td width="50%"><img src="docs/images/providers.gif" alt="The Providers page"></td>
    <td width="50%"><img src="docs/images/quota.gif" alt="The Quota Tracker page"></td>
  </tr>
  <tr>
    <td align="center"><sub>Providers: the ones in use, and a catalog of the rest</sub></td>
    <td align="center"><sub>Quota Tracker: what each account has left</sub></td>
  </tr>
</table>

## Benchmark

9FlowGo is a rewrite of [9Router](https://github.com/decolua/9router) in Go. Same computer, same requests, same simulated provider, median of three rounds:

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/benchmark-dark.svg">
  <img src="docs/images/benchmark-light.svg" width="860" alt="9Router and 9FlowGo. Start-up: 335 ms and 17 ms. Memory, idle: 144 MB and 48 MB. Memory after load: 626 MB and 123 MB. Chat with 64 requests at a time: 619 and 2,671 requests per second.">
</picture>

The gain is in memory and in serving many requests at once. For one person sending one request at a time, the model's own answering time decides, and dashboard pages open equally fast in both.

**[Full results, method, and where 9Router is ahead →](docs/benchmark.md)**

## Quick start

### 1. Install

**Linux**

```bash
curl -fsSL https://raw.githubusercontent.com/keyzerra/9FlowGo/main/install.sh | sh
```

**Windows**, in PowerShell

```powershell
irm https://raw.githubusercontent.com/keyzerra/9FlowGo/main/install.ps1 | iex
```

**macOS:** there is no ready-made program yet. It follows once it has been tried on a Mac. Until then, build it from source as described below.

The installer picks the file for your computer, compares its checksum, and makes `9flow-go` available in every new terminal. It needs no administrator rights. Later versions can be installed from the menu or the dashboard.

<details>
<summary>Download by hand, build from source, or uninstall</summary>

**By hand:** the [releases](https://github.com/keyzerra/9FlowGo/releases/latest) hold one file per system. On Linux, make it executable with `chmod +x`. The files are not signed yet, so Windows may warn you.

**From source**, with [Go](https://go.dev/dl/) 1.27+, [Node.js](https://nodejs.org/) 22+ and `make`:

```bash
git clone https://github.com/keyzerra/9FlowGo.git
cd 9FlowGo
make build
./9flow-go
```

**Uninstall:**

```bash
9flow-go uninstall
```

It stops 9FlowGo, gives your coding tools their own settings back, turns off starting at login, and removes the program. It asks first, and whether to delete your accounts, API keys and history too. The same is in the menu, under **Terminal menu → Settings**.

</details>

### 2. Run

```bash
9flow-go
```

There is nothing to set up first. The database and the secrets are created in `~/.9flow-go` on the first run.

9FlowGo starts and shows a menu. Move with the arrow keys and press Enter:

| Choice | What it does |
|---|---|
| Open the dashboard | Opens it in your browser |
| Terminal menu | Providers, API keys, combos, CLI tools and settings without a browser |
| Hide to the system tray | Keeps 9FlowGo running after the terminal is closed |
| Exit | Stops 9FlowGo |

On a server, or as a service, use `9flow-go serve`. It runs without the menu and prints the log.

### 3. Connect

1. Choose **Open the dashboard**, or open <http://127.0.0.1:20128>, and sign in with the password `123456`. It is accepted from this computer only. Change it in **Settings**.
2. Connect a provider in **Providers**.
3. Create a key in **Endpoint & Key**.
4. Set up your tool in **CLI Tools**, or use the address yourself:

```bash
curl http://127.0.0.1:20128/v1/chat/completions \
  -H "Authorization: Bearer YOUR_9FLOWGO_KEY" \
  -H "Content-Type: application/json" \
  -d '{"model": "provider/model", "messages": [{"role": "user", "content": "Hello"}]}'
```

<details>
<summary>With the OpenAI SDK for Python</summary>

```python
from openai import OpenAI

client = OpenAI(base_url="http://127.0.0.1:20128/v1", api_key="YOUR_9FLOWGO_KEY")
answer = client.chat.completions.create(
    model="provider/model",
    messages=[{"role": "user", "content": "Hello"}],
)
print(answer.choices[0].message.content)
```

</details>

## API

| Endpoint | Format |
|---|---|
| `POST /v1/chat/completions` | OpenAI Chat Completions |
| `POST /v1/responses` | OpenAI Responses |
| `POST /v1/messages` | Anthropic Messages |
| `POST /v1beta/models/{model}:generateContent` | Google Gemini |
| `POST /v1/embeddings`, `/v1/images/generations`, `/v1/audio/speech`, `/v1/audio/transcriptions` | OpenAI media |
| `POST /v1/search`, `/v1/web/fetch` | Web search and fetch |
| `GET /v1/models` | Models you can use |

## Configuration

| Variable | Default | Purpose |
|---|---|---|
| `PORT` | `20128` | Port to listen on |
| `HOSTNAME` | `127.0.0.1` | Address to listen on |
| `DATA_DIR` | `~/.9flow-go` | Where the database is kept |
| `INITIAL_PASSWORD` | `123456` | Dashboard password until you change it |
| `API_KEY_SECRET` | created on the first run | Makes the API keys given to your apps hard to guess |
| `LOG_LEVEL` | `info` | `debug` logs every request |
| `FLOWGO_NO_ANIMATION` | | Any value keeps the logo in the terminal still |
| `UPDATE_CHECK_URL` | GitHub releases | `off` stops the check for new versions |

Everything else is set in the dashboard. The [technical reference](docs/referensi.md) (in Indonesian) lists every variable and API route.

<details>
<summary>Commands</summary>

| Command | Purpose |
|---|---|
| `9flow-go` | Start 9FlowGo and show the menu |
| `9flow-go serve` | Run without the menu, for servers and services |
| `9flow-go --port 20200` | Use another port |
| `9flow-go tray` | Run with a system tray icon |
| `9flow-go menu` | Manage a running gateway from the terminal |
| `9flow-go connect <url>` | Point the coding tools on this computer at a 9FlowGo server |
| `9flow-go reset-password` | Go back to the first dashboard password |
| `9flow-go import-9router` | Bring your data from 9Router |
| `9flow-go uninstall` | Take 9FlowGo off this computer |
| `9flow-go --help` | Every command |

</details>

### Moving from 9Router

```bash
9flow-go import-9router
```

Your accounts, combos, keys and usage history are copied, and 9Router keeps its own data. Backup files can be restored in both applications.

## Security and privacy

- 9FlowGo runs on your computer and listens on `127.0.0.1` only, unless you change `HOSTNAME` or turn on a tunnel.
- Requests go to the providers you connect. Their terms and privacy policies apply, and some do not allow their accounts to be used through other apps. Check them first.
- About once an hour while it is used, 9FlowGo asks GitHub for the newest version number. Nothing about you is sent, and an update is installed only when you choose it. `UPDATE_CHECK_URL=off` turns this off.
- The database and backup files hold provider credentials in plain text. Keep them private.
- Found a security problem? Please report it [privately](https://github.com/keyzerra/9FlowGo/security/advisories/new), not in a public issue.

## Development

```bash
go test ./...             # backend tests
go run ./cmd/9flow-go     # backend on :20128
make dev-ui               # dashboard with live reload on :20127, beside the backend
make build                # dashboard and binary
```

To publish a version, set it in `web-ui/package.json`, describe it in `CHANGELOG.md`, and push a tag such as `v0.2.0`. GitHub Actions builds the programs for Linux and Windows, installs and uses them there, and publishes them only if everything works. `v0.2.0-rc1` makes a trial release that nobody is offered as an update.

`.github/scripts/check.py` is that check. It also runs for every change on `main`. What only a person can judge is listed in [docs/pengujian.md](docs/pengujian.md) (in Indonesian).

| Folder | Holds |
|---|---|
| `cmd/9flow-go` | The program and its commands |
| `internal/domain`, `internal/application` | Routing rules and use cases |
| `internal/adapter` | HTTP API, providers, translators, SQLite |
| `web-ui` | The dashboard (Next.js, exported and embedded in the binary) |
| `bench` | The benchmark against 9Router |

Bug reports, ideas and pull requests are welcome in [Issues](https://github.com/keyzerra/9FlowGo/issues). For a larger change, please open an issue first.

Tool configurations written by 9FlowGo use the key `9router`, so that settings made with 9Router go on working.

## Support

If 9FlowGo helps your work, you can support its development on [Saweria](https://saweria.co/keyzerra), or give the repository a star.

## Credits and license

9FlowGo is based on [9Router](https://github.com/decolua/9router) by decolua and contributors, and its dashboard started from theirs. It is a separate project and is not affiliated with 9Router or with any provider.

Released under the [MIT License](LICENSE). The 9Router license is in [LICENSE-9ROUTER](LICENSE-9ROUTER).

<div align="center">

<br>

<img src="docs/images/9flow-go.gif" width="620" alt="9FLOW-GO in block letters, filling with water">

</div>
