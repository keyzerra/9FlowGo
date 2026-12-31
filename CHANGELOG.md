# Unreleased

## Features
- **Agentastic** is a new provider. Sign in with your Agentastic account from its page on Providers, and its models arrive without pasting a key. It answers the OpenAI Responses API, so Claude Code, Codex, and the rest can point at it as they do at any other provider.
- **Agentastic's free models are the only ones offered by default.** Its list answers with models a paid plan covers, and asking for one of those is refused until the account pays for it. They are switched off on the first listing and appear under "Disabled models", where turning one on keeps it on.
- **Very short answers from Agentastic are asked for more room.** The provider spends the whole answer on thinking, so a request that leaves it fewer than 16 tokens is refused rather than shortened. 9FlowGo now asks for that many, which is what the "Test" button on a model was hitting.

# v0.1.8 (2026-12-31)

## Features
- **Fastest** is a new strategy for combos. 9FlowGo measures how long each model takes, from the first word to the writing speed, and starts a new conversation with the fastest one. A conversation stays on its model, which keeps the prompt cache, unless that model fails or another is more than twice as fast. Each combo shows the times it measured. They are measured again after a restart, so the first conversations try each model once.
- **Answer first** in Token Saver: replies begin with the answer, in normal sentences and without small talk or a recap. It is easier to read than Caveman, and the two take turns.
- **Caveman** uses the text of its version 3. It now protects words like "not" and "only", keeps error messages and code exact, and writes warnings, questions and anything saved to a file in full sentences.
- **MCP servers for OpenCode** can be added, turned off and removed on its page in CLI Tools, without opening OpenCode: online ones by URL, or a program on your computer. Those you added in OpenCode are listed too. OpenCode 2 notices a change within seconds. MCPs of a single project are not shown.
- **Battle Model Arena** shows what each model is doing: waiting, thinking or writing, for how many seconds, and its latest thoughts. Both always answered at the same time, but two silent columns looked as if one waited for the other. Models and prompt are now in one place, long answers scroll in their own column so that both and the vote stay on the screen, a battle can end without a vote, the ranking starts a battle with any model, and a phone shows one answer at a time with a switch.
- **Adaption** is a new provider with nine open models, among them GLM 5.3 Flash, GLM 5.2, Qwen 4 and DeepSeek V4.1 Flash. It needs an API key, and usage is paid with Adaption credits.
- **System Duo**, the free service of vLLM Semantic Router, is a new provider. `vllm-sr/auto` picks an open model for each request, and two MOBIUS-1 decision models answer at `/v1/systemone`. It is for research and evaluation only, and what you send is stored and used to train models.
- If you had added one of these two as a custom provider with the prefix `adaption` or `system-duo`, give yours another prefix: the name now belongs to the built-in one.
- **Skills** can be installed in your coding tools with `npx skills add keyzerra/9FlowGo`. The command is on the Skills page.

## Fixes
- **OpenCode and Kilo Code** take about a third of the room. npm fetched the program for four kinds of Linux system, some 900 MB, of which one is used. Update an installed one to free the space.
- **CLI Tools** no longer shows the settings of a tool, or calls it connected, while its program is not installed. Settings left by an earlier installation used to be enough for that.
- **Settings** changed at almost the same moment are all kept. The later change used to undo the one before it.
- **The ranking in the arena** is readable on a phone. Model names were squeezed to one letter a line.
- **Context window** of a model is taken from the provider when it reports one, also under the names `max_input_tokens` and `max_model_len`. The list of a custom provider used to show a guess from the model's name.

# v0.1.7 (2026-12-30)

## Features
- **`9flow-go doctor`** looks for problems and says what to do about each: the data folder, the gateway and its port, expired or refused accounts, combos without an account, and coding tools that point at the wrong address or use an API key that no longer works. It changes nothing and leaves out keys and most of each e-mail address, so the report can be shown to others. `--json` is for scripts. It is in the start menu too, as "Check for problems".

## Fixes
- **Endpoint** no longer calls the Tailscale address private. It uses Tailscale Funnel, so anyone who knows the address can open the sign-in page.
- **CLI Tools** installs and updates OpenCode from its new npm package, `@opencode/cli`. The old one, `opencode-ai`, stays at version 1, so OpenCode was called up to date while version 2 was out. Update moves an older installation over.
- **Start at login** on Windows no longer leaves a terminal window with the log open. Closing that window also stopped 9FlowGo. It now runs with only its tray icon, and nothing has to be turned on again.
- **Odysseus and Headroom** on Windows run without a terminal window of their own.

# v0.1.6 (2026-12-29)

## Features
- **Odysseus** in CLI Tools: 9FlowGo installs [Odysseus](https://github.com/odysseus-dev/odysseus) with a username and password you choose, and starts, stops, opens, updates and uninstalls it. An update keeps your chats and account, and the former version comes back if the new one does not start. It needs Python 3.11 or later. Already have one? Sign in to it once. Then choose a model and press Apply. It then has all models of 9FlowGo, and new chats start with the chosen one. Reset takes 9FlowGo out again. The password is not stored.

- **Install, update and uninstall in CLI Tools.** Claude Code, Codex, OpenCode, OpenClaw, Factory Droid, Cline, Kilo Code, Amp, Qwen Code, Grok Build, Pi, Oh My Pi, Crush, ForgeCode, Smelt, CodeWhale, jcode, Hermes and Devin, with one button and without administrator rights. What they need, such as Node.js, comes along. The VS Code extensions of Copilot and Continue too, where VS Code is installed. Desktop apps link to their download page. Installing asks first, and Update looks for a newer version before it downloads anything. A newer version is marked in gold on the page of the tool. A tool you installed yourself is never touched. Uninstalling asks whether to remove only the program, or its settings, sign-ins and conversations too, and shows which folders those are.
- **New pages for each tool in CLI Tools.** Every tool has the same order: install, connect, apply. The header shows its logo, name and a way back. Rarely used settings are folded away, the Apply button stays in view, and the page says what is still missing before you can apply.
- **CLI Tools** says above its list that the tools can be installed from there. The card can be closed.
- **Claude Cowork** can use combos you already have. One whose name does not begin with `claude-`, which Claude Desktop asks for, can be copied under such a name.
- **A short tour** greets new users: seven steps open the pages that matter and point at them in the menu. It can be skipped at any time, and started again from the menu at the top right.
- **Playground** has a new look: the input stands in the middle with questions to begin with, and answers are easier to read.
- **Docker image** for ordinary and ARM processors: `ghcr.io/keyzerra/9flowgo`. `INITIAL_PASSWORD` has to be set, and [DOCKER.md](https://github.com/keyzerra/9FlowGo/blob/main/DOCKER.md) tells the rest. Coding tools cannot be installed from inside a container.
- **Coding tools from the terminal**: `9flow-go tools` opens a menu to install, update and remove them, also while 9FlowGo is not running. For scripts: `tools list`, `tools install claude`, `tools update`, `tools remove claude`. The start menu and the terminal menus offer it too.
- **Where a tool goes** is said before it is installed, and on its page afterwards: the program in 9FlowGo's folder, its settings where its makers keep them.
- **MITM page** redesigned: the models of Antigravity are grouped by family instead of one long list, and there is a way back.
- **New logos** for jcode, Crush, OpenClaw and Oh My Pi, as their makers use them now.

## Fixes
- **Names are no longer translated**: the tool Continue was called "Lanjutkan" in Indonesian.
- **Installation hints in CLI Tools** for Oh My Pi, Smelt, CodeWhale and DeepSeek TUI named other projects or packages that no longer exist.
- **A provider that refuses a request inside its stream**, as TagFlow does for blocked content, is reported with its reason, and the next account or combo member is tried. It counted as an empty success, and the tool kept asking.
- **Grok Build** no longer ends with "serialization error" with providers that send `null` for token counts.
- **Reset in CLI Tools** no longer leaves the API key behind in a `.9flow-go.bak` file next to settings that 9FlowGo had made itself.
- **Amp**: its card said it could use 9FlowGo. It only works with an Amp account.
- **CLI Tools that did not change after Apply.** The settings went to a file, or in a form, that the tool does not read. Press Apply once more for these:
  - **Hermes Agent on Windows**: its folder is `%LOCALAPPDATA%\hermes`, or the one in `HERMES_HOME`.
  - **Kilo Code**, **ForgeCode**, **Smelt** and **CodeWhale**, on every system.
  - **Cline**: the address lacked `/v1`, and newer versions keep their providers in another file.
  - **jcode on Windows and macOS**: the API key was not found.
- **OpenCode**: a custom `XDG_CONFIG_HOME` and an existing `opencode.jsonc` are respected.
- **Freepi sign-in** no longer stays on "Waiting" after you have approved it: 9FlowGo checks as often as Freepi asks. A sign-in left open in another tab stops by itself.
- **Codex with models of other providers**: file edits with `apply_patch` and MCP tools reach the model, and its thinking is shown.
- **OpenCode Free** lists the models it gives away now. The old ones no longer existed. MiMo Free, which has closed, is no longer offered.
- **Gemini 2.5** Pro, Flash and Flash Lite are back in the model lists.
- **Nous Research**: a good API key is accepted again.
- **Testing an account** that works makes it usable at once, instead of leaving it marked as failed.
- **Pricing**: saving works again, and only the prices you changed become your own.
- **Another port than 20128**: CLI Tools and MITM write the address 9FlowGo really runs at.
- **Token counts**: thinking and cached tokens are passed on to the client in every format.
- **Gemini clients** can list the models (`GET /v1beta/models`), and `GET /v1/models/{model}` tells the limits.
- **`/v1/models`** leaves out models of local servers and of Devin CLI that are not there.
- **Resetting the password** ends every earlier session, also those from before the password was first changed.
- **Terminal**: `9flow-go reset-password --help` shows the help instead of resetting, and unknown options are refused. `connect --model` sets the model for all four tiers of Claude Code. `import-9router` says when there is no 9Router database.

# v0.1.5 (2026-12-27)

## Features
- **Terminal on Windows.** The Terminal page opens PowerShell, or the Command Prompt where there is none. It needs Windows 10 version 1809 or later.

## Fixes
- **Choosing a model**: the model picker, Basic Chat and CLI Tools list the models your account really has, for about 85 providers. They only knew the built-in list, so newer models were missing. Without an answer from the provider they still show that list.
- **Model lists for images, speech and embeddings** (`/v1/models/image` and others) say what each model can do.
- **Git Bash on Windows**: 9FlowGo no longer opens itself to your network. Git Bash sets `HOSTNAME` to the name of the computer, which was taken for the address to listen on. The same name is now ignored everywhere; `--host` still accepts it. In a container, set `HOSTNAME=0.0.0.0` yourself.
- **Windows**: checking whether 9FlowGo starts at login no longer flashes a console window.
- **Windows**: another 9FlowGo that got the old process number of the MITM proxy is no longer taken for it, and stopped.
- **Windows**: uninstalling cleans up in folders with a `%` in their name too.

# v0.1.4 (2026-12-27)

## Features
- **What's new after an update.** The first time you open the dashboard after an update, it greets you and lists what changed in that version. It shows once, also without internet.
- **A robot in the terminal.** Type `9flow-go` and the K comes alive: it fills with water, wakes up and smiles before the menu opens. It winks when you leave, and falls asleep when 9FlowGo stops. `FLOWGO_NO_ANIMATION=1` turns it off.

## Improvements
- **Welcome and goodbye.** Both screens follow the light mode: cream instead of always green.

# v0.1.3 (2026-12-27)

## Improvements
- **Faster under load.** 9FlowGo handles about 80% more short chat requests per second than v0.1.2 on the same computer, with 64 at a time or on a single CPU core.
- **Smaller downloads.** Installing fetches a compressed program of about 14 MB instead of 38 MB, and so does every update after this one.

## Fixes
- **Devin CLI**: tools of the client work. Their calls never reached it, and finished Devin processes were left behind.

# v0.1.2 (2026-12-27)

## Features
- **Sign in with an API key.** Holders of a key can open a small page with its limit, usage, models and setup examples, and nothing else of the dashboard. It is off until you allow it in Settings and for each key, under Endpoint & Key.

## Improvements
- **CLI tools** are set up under the name 9FlowGo (key `9flowgo`) instead of 9Router. Settings made before are still recognised, and move to the new name on the next Apply. Commands that name the provider change with it, such as `jcode --provider-profile 9flowgo`. 9Router itself does not know the new name.
- **CLI Tools, Settings, Token Saver, Proxy Pools, Skills and Pricing** are as wide as the header on large screens.

## Fixes
- **Windows**: uninstalling and updating wait for a program file that is still in use, for example by a virus scanner. They also cope with an older version that is still running. Uninstalling could leave the program behind.

# v0.1.1 (2026-12-27)

## Features
- **Prompt Injection** adds your own instructions to one model, which then appears in the model picker under a name of its own, or to every request. A test shows the answer without and with them, side by side.
- **Playground** is a new page to try any model: system instructions, temperature, top P, answer length, thinking, images, time and tokens of every answer, and the same request as curl, Python or JavaScript.
- **Battle Model Arena** has a Benchmark tab: up to four models do the same 12 tasks, whose answers are checked automatically, and are compared by score, speed and tokens.
- **TagFlow AI** is a new provider, for chat, embeddings and images.

## Improvements
- The login page and Settings name the maker, [Keyzerra](https://keyzerra.com).
- **Providers page** is back to sections of cards (custom, OAuth, free tier, API key), in a tidier form. Providers with an account come first and stand out.
- **Token Saver** no longer has custom prompt presets. A preset saved earlier is kept in backups but is not sent.
- **Provider page**: "Select" chooses several models, to remove them in one go.
- Checkboxes and radio buttons have the dashboard's own look in every browser.
- **Provider page**: the name and logo are shown once, in the header, for free and custom providers too.
- Scrollbars on phones and tablets are a faint hairline.
- **Custom providers**: format, address (with a copy button) and prefix are one strip at the top, and API keys are added under Connections as for any other provider.
- **Custom providers**: adding a model is one field that shows the full name, and results appear below it instead of in a browser dialog.
- **Custom providers** can have a picture of your own. Without one they show the 9FlowGo logo.
- The search in the header is an icon that opens into the field when clicked.
- The sidebar is grouped by purpose: Connect, Optimize, Monitor and Tools.
- **Quota Tracker**: cards of one size with a line per quota, and every bar has a colour: green, yellow below 30%, red from 10%.
- **Model picker**: models in even columns, each with its full ID below the name.
- **Popups**: every window is now glass, without outlines.
- **Light mode**: softer text.
- **Command line menu**: every screen moves now. Lists arrive row by row, questions have a caret and a yes/no choice, waiting shows a spinner, and results appear letter by letter. `FLOWGO_NO_ANIMATION=1` turns all of it off.

## Fixes
- **Combos**: ticking a combo no longer makes the row above the list grow and push the list down.
- **Windows**: flags in the language list are pictures; they were two letters before.
- **Windows**: the circle in the background stays when transparency effects are off.
- **Windows**: pictures and styles no longer depend on file types other programs have changed.

# v0.1.0 (2026-12-27)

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
