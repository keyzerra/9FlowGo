<div align="center">

<img src="docs/images/logo.gif" width="128" height="128" alt="9FlowGo logo">

# 9FlowGo

**High Performance AI Routing Infrastructure**

A self-hosted AI gateway and LLM router in one Go binary. Connect Claude Code, Codex, Cursor, Cline and any OpenAI-compatible app to over 90 AI providers through one local address, with automatic fallback and a web dashboard.

[![Latest release](https://img.shields.io/github/v/release/keyzerra/9FlowGo?label=release&color=2f7a57)](https://github.com/keyzerra/9FlowGo/releases/latest)
[![License: MIT](https://img.shields.io/badge/license-MIT-2f7a57)](LICENSE)
[![Go 1.27+](https://img.shields.io/badge/Go-1.27%2B-2f7a57?logo=go&logoColor=white)](go.mod)
![Linux, Windows](https://img.shields.io/badge/Linux%20%C2%B7%20Windows-1d3c3a)
[![Support on Saweria](https://img.shields.io/badge/support-Saweria-1d3c3a)](https://saweria.co/keyzerra)

**[Website](https://9flowgo.keyzerra.com)** · **[Docs](https://9flowgo.keyzerra.com/docs/)**

[Quick start](#quick-start) · [Providers](#providers) · [Benchmark](#benchmark) · [Configuration](#configuration) · [FAQ](#faq) · [Changelog](CHANGELOG.md) · [Bahasa Indonesia](README.id.md)

[Domain analysis](docs/analisis-domain.md) · [Hexagonal architecture](docs/arsitektur-hexagonal.md) · [Refactoring to Go](docs/refactoring-golang.md) (in Indonesian)

<img src="docs/images/usage.gif" width="860" alt="The Usage page: request totals and a live map of the providers at work">

</div>

## Why 9FlowGo

Coding agents and AI apps each want their own provider, format and key. 9FlowGo sits between them. Point your tools at one address, and it chooses the provider and account, translates the request, and moves to a backup when one fails or reaches its limit.

<img src="docs/images/flow.svg" width="860" alt="Claude Code, Codex, Cline and any OpenAI app send their requests to 9FlowGo: one address, one key. It uses account 1 of Provider A, moves to account 2 when the first reaches its limit, then to Provider B. Your own endpoint can be a backup too.">

## Features

- **Any client, any provider.** OpenAI Chat Completions, OpenAI Responses, Anthropic Messages and Google Gemini are translated into each other, with streaming, tool calls, images and reasoning.
- **Over 90 providers.** Sign in with an account, paste an API key, use a free tier, or add your own OpenAI- or Anthropic-compatible endpoint.
- **Automatic failover.** Use several accounts per provider, with a separate cooldown for each model.
- **Combos.** Put models behind one name: try them in order, take turns, let a small model choose, or merge several answers.
- **Setup for 28 coding tools.** Configured from the dashboard, or with a guide. [See the list](#works-with).
- **Installs them too.** 19 coding tools and [Odysseus](https://github.com/odysseus-dev/odysseus) are one click away, or one command: no Node.js to set up and no administrator rights. Update and remove them in the same place.
- **Usage and quota.** Requests, tokens, estimated cost, a live provider map, and the quota each account has left.
- **Token Saver.** Shortens tool output and prompts before they are sent.
- **Prompt Injection.** Give a model your own instructions and use it under a new name, or add them to every request.
- **More than chat.** Images, speech, transcription, video, embeddings, web search and web fetch.
- **Made to share.** API keys with model limits and budgets, password, OIDC or SAML sign-in, a page where key holders see their own usage and limits, proxy pools, and public access through Cloudflare Tunnel or Tailscale.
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

## Providers

Over 90 are built in. Some of them:

<img src="docs/images/providers.svg" width="860" alt="Accounts and plans: Claude Code, OpenAI Codex, GitHub Copilot, Cursor, Kiro, Antigravity, xAI Grok, Kimi, Z.ai GLM, Qoder. API keys and free tiers: OpenAI, Anthropic, Gemini, DeepSeek, OpenRouter, Groq, Mistral, NVIDIA NIM, Cloudflare, Azure OpenAI, AWS Bedrock, Vertex AI, Together AI, Vercel AI, Alibaba, Cohere, Perplexity, MiniMax, Ollama, SiliconFlow. Images, speech and the web: ElevenLabs, Google TTS, Fish Audio, Black Forest Labs, Stability AI, Fal.ai, Runway, Firecrawl, Jina AI, Brave Search.">

Not on the list? Add any OpenAI- or Anthropic-compatible endpoint with its address and key. Names and logos belong to their owners; 9FlowGo is not affiliated with them.

## Works with

Claude Code, OpenAI Codex, Cursor, Cline, GitHub Copilot, OpenCode, Kilo Code, Roo Code, Continue, Factory Droid, Qwen Code, Grok Build, Devin CLI, Antigravity, Kiro, Claude Cowork, Odysseus, Crush, ForgeCode, Hermes Agent, OpenClaw, DeepSeek TUI, OpenDesign, CodeWhale, Smelt, jcode, Pi, Oh My Pi.

Any other app that lets you set an OpenAI, Anthropic or Gemini address works too. Amp CLI can be installed from 9FlowGo, but it only works with an Amp account.

<details>
<summary>Installing tools from 9FlowGo</summary>

Open a tool in **CLI Tools** and press **Install**, or use the terminal, also while 9FlowGo is not running:

```bash
9flow-go tools                  # choose from a menu
9flow-go tools install claude
9flow-go tools update           # everything 9FlowGo installed
9flow-go tools remove claude    # add --data to delete its settings and conversations too
```

- The programs come from their makers: npm, GitHub releases, or the project's own installer.
- They go to `~/.9flow-go/tools`, and their commands work in every new terminal. Hermes Agent and Odysseus have folders of their own, and Odysseus is installed from the dashboard and needs Python 3.11 or later.
- Settings and conversations stay where each tool keeps them. If you remove 9FlowGo together with its data, the programs in its folder go too.
- A tool you installed yourself is never touched.
- It works on the computer 9FlowGo runs on, not from another device and not in a container.

</details>

## Benchmark

9FlowGo is a rewrite of [9Router](https://github.com/decolua/9router) in Go. Same computer, same requests, same simulated provider, median of three rounds:

<img src="docs/images/benchmark.svg" width="860" alt="9Router and 9FlowGo. Start-up: 335 ms and 17 ms. Memory, idle: 144 MB and 48 MB. Memory after load: 626 MB and 123 MB. Chat with 64 requests at a time: 619 and 2,671 requests per second.">

The gain is in memory and in serving many requests at once. For one person sending one request at a time, the model's own answering time decides, and dashboard pages open equally fast in both.

**[Full results, method, and where 9Router is ahead →](docs/benchmark.md)**

## Quick start

Step-by-step guides for each tool are in the [docs](https://9flowgo.keyzerra.com/docs/).

### 1. Install

**Linux**

```bash
curl -fsSL https://raw.githubusercontent.com/keyzerra/9FlowGo/main/install.sh | sh
```

**Windows**, in PowerShell

```powershell
irm https://raw.githubusercontent.com/keyzerra/9FlowGo/main/install.ps1 | iex
```

**Docker**

```bash
docker run -d --name 9flow-go -p 127.0.0.1:20128:20128 -v 9flow-go-data:/app/data \
  -e INITIAL_PASSWORD=choose-your-own ghcr.io/keyzerra/9flowgo:latest
```

Open <http://127.0.0.1:20128> and continue with [step 3](#3-connect). [More about Docker](DOCKER.md), with Compose, updates and servers.

**macOS:** there is no ready-made program yet. It follows once it has been tried on a Mac. Until then, build it from source as described below.

The installer picks the file for your computer, compares its checksum, and makes `9flow-go` available in every new terminal. It needs no administrator rights. Later versions can be installed from the menu or the dashboard.

<details>
<summary>Download by hand, build from source, or uninstall</summary>

**By hand:** the [releases](https://github.com/keyzerra/9FlowGo/releases/latest) hold one program per system, and the same as a smaller `.gz` to unpack first. On Linux, make it executable with `chmod +x`. The files are not signed yet, so Windows may warn you.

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

<img src="docs/images/terminal.gif" width="760" alt="The menu in the terminal: the logo fills with water, then the providers, a search for a new one, combos and CLI tools are opened with the arrow keys">

| Choice | What it does |
|---|---|
| Open the dashboard | Opens it in your browser |
| Terminal menu | Providers, API keys, combos, CLI tools and settings without a browser |
| Coding tools | Installs, updates or removes Claude Code, Codex and others |
| Hide to the system tray | Keeps 9FlowGo running after the terminal is closed |
| Exit | Stops 9FlowGo |

On a server, or as a service, use `9flow-go serve`. It runs without the menu and prints the log.

### 3. Connect

1. Choose **Open the dashboard**, or open <http://127.0.0.1:20128>, and sign in with the password `123456`. It is accepted from this computer only. Change it in **Settings**.
2. Connect a provider in **Providers**.
3. Create a key in **Endpoint & Key**.
4. Set up your tool in **CLI Tools**, which can install it as well, or use the address yourself:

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
| `HOSTNAME` | `127.0.0.1` | Address to listen on. The computer's own name is ignored, because some shells set it |
| `DATA_DIR` | `~/.9flow-go` | Where the database is kept |
| `INITIAL_PASSWORD` | `123456` | Dashboard password until you change it |
| `API_KEY_SECRET` | created on the first run | Makes the API keys given to your apps hard to guess |
| `LOG_LEVEL` | `info` | `debug` logs every request |
| `FLOWGO_NO_ANIMATION` | | Any value turns off everything that moves in the terminal |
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
| `9flow-go tools` | Install, update or remove coding tools from a menu, or with `tools install claude`, `tools update`, `tools remove claude` |
| `9flow-go doctor` | Look for problems with accounts, combos, coding tools and the connection, and say what to do about them. It changes nothing |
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

## FAQ

### Is 9FlowGo an alternative to 9Router?

Yes. It is a rewrite of 9Router in Go, with a dashboard that started from the same one. It needs no Node.js, uses less memory, and handles more requests at once ([benchmark](docs/benchmark.md)). `9flow-go import-9router` brings your accounts, combos and keys along. 9Router is older, has a much larger community, and already runs on macOS.

### How do I use Claude Code with GPT, Gemini or DeepSeek models?

Connect the provider in **Providers**, open **CLI Tools → Claude Code**, choose a model for each Claude tier, and press **Apply**. 9FlowGo translates between the Anthropic format and the provider's own. Codex, Cline and the other tools work the same way.

### What happens when an account reaches its limit?

9FlowGo tries the next account of that provider. With a combo, it then goes on to the next model, also from another provider. Your tool keeps the same address and key.

### Is it free?

9FlowGo is free and open source. The providers set their own prices. Several have a free tier, such as Gemini, OpenRouter, NVIDIA NIM and Cloudflare, with limits that they decide.

### How is it different from OpenRouter?

OpenRouter is an online service with its own billing. 9FlowGo runs on your computer or server, and uses the accounts and keys you already have. OpenRouter can be one of them.

### Can I run it on a server for a team?

Yes, with `9flow-go serve` or [Docker](DOCKER.md). Give each person an API key with its own models and budget, and protect the dashboard with a password, OIDC or SAML. If you allow it, they can sign in with their key to see its usage, limits and models, and nothing else.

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

Something does not work? `9flow-go doctor` looks for the cause; its report leaves out keys and most of each e-mail address, so you can put it in an issue. Bug reports, ideas and pull requests are welcome in [Issues](https://github.com/keyzerra/9FlowGo/issues). For a larger change, please open an issue first.

Tool configurations written by 9FlowGo use the key `9flowgo`. Settings made with 9Router (key `9router`) are still recognised, and move to the new name on the next Apply.

## Support

If 9FlowGo helps your work, you can support its development on [Saweria](https://saweria.co/keyzerra), or give the repository a star.

## Credits and license

9FlowGo is based on [9Router](https://github.com/decolua/9router) by decolua and contributors, and its dashboard started from theirs. It is a separate project and is not affiliated with 9Router or with any provider.

Released under the [MIT License](LICENSE). The 9Router license is in [LICENSE-9ROUTER](LICENSE-9ROUTER), and what comes from it is stated in [NOTICE](NOTICE).

<div align="center">

<br>

<img src="docs/images/9flow-go.gif" width="620" alt="9FLOW-GO in block letters, filling with water">

Made with ❤️ by [Keyzerra](https://keyzerra.com)

</div>
