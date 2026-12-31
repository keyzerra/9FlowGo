# Referensi teknis 9FlowGo

Daftar endpoint, variabel lingkungan, management API, dan catatan keamanan. Pengenalan dan cara pasang ada di [README](../README.md).

Konfigurasi CLI Tools yang ditulis 9FlowGo memakai kunci `9flowgo`. Pengaturan lama dengan kunci `9router` tetap dikenali, dan pindah ke nama baru saat Anda menekan Apply. Berkasnya ditulis di komputer tempat 9FlowGo berjalan; untuk komputer lain, pakai `9flow-go connect <alamat>` di sana. Hermes di Windows memakai `%LOCALAPPDATA%\hermes`, atau `HERMES_HOME` bila diisi.

## Fitur

**Format klien dan provider:** OpenAI Chat Completions, Anthropic Messages, OpenAI Responses, Google Gemini.
Semua pasangan diterjemahkan otomatis (request, response, SSE stream, tool calls, gambar, reasoning)
dengan OpenAI sebagai format poros.

| Endpoint klien | Format |
|---|---|
| `POST /v1/chat/completions` | OpenAI |
| `POST /v1/messages`, `POST /v1/messages/count_tokens` | Anthropic |
| `POST /v1/responses` | OpenAI Responses |
| `GET /v1beta/models` | Daftar model untuk klien Gemini |
| `POST /v1beta/models/{model}:generateContent` / `:streamGenerateContent?alt=sse` | Gemini (key juga lewat `?key=`) |
| `POST /v1/embeddings`, `/v1/images/generations`, `/v1/audio/speech`, `/v1/audio/transcriptions` | media (OpenAI-compatible) |
| `POST /v1/systemone` | System One (decision model) passthrough: Cloudflare Workers AI (`cloudflare-ai`, option `accountId`), Ollama Cloud (`ollama-cloud`), System Duo (`system-duo`) |
| `POST /v1/videos/generations\|edits\|extensions`, `GET /v1/videos/{id}` | video |
| `POST /v1/search`, `POST /v1/web/fetch` | web search / fetch |
| `GET /v1/audio/voices`, `GET /v1/models/info`, `POST /v1/responses/compact` | daftar suara TTS, info model, compact |
| `POST /v1/api/chat`, `GET /api/tags` | klien Ollama |
| `GET /v1/models`, `GET /v1/models/{kind}` | daftar model (semua / per jenis) |

Semua endpoint juga tersedia di bawah `/api/v1` (dan `/api/v1beta`).

**Routing**
- Combo `fallback`, `round-robin` (sticky limit), `fastest` (kecepatan terukur, sticky per sesi), `smart` (model System One memilih anggota, sticky per sesi), `fusion` (panel paralel + juri); combo bersarang dengan deteksi siklus
- Account fallback `fill-first` / `round-robin`, cooldown per model, backoff eksponensial, aturan error deklaratif (porting `ERROR_RULES`)
- Model alias, Provider Node custom (OpenAI-, Responses- atau Anthropic-compatible)

**Provider**
- 54 provider API-key dari registry 9router (termasuk Cloudflare Workers AI dengan option `accountId`) + Gemini, Mistral, xAI, Ollama Cloud, Ollama lokal
- Executor khusus: Azure OpenAI, AWS Bedrock (SigV4 / API key, EventStream), Vertex AI (service account / API key)
- OAuth 2.0 generik (authorization code + PKCE, device code, refresh otomatis) untuk provider yang dikonfigurasi operator

**Lainnya**
- Local API key `sk-{machine}-{id}-{crc}` (key 9router yang diimpor juga berlaku), dengan allow-list dan kedaluwarsa
- Pencatatan usage (token, biaya, latensi) + harga per model
- Dashboard web tertanam di `/` dengan login password, OIDC, atau SAML 2.0 (sesi cookie HttpOnly)
- Proxy pool (http/https/socks5) per koneksi atau per provider, mode strict tanpa jalan langsung; relay serverless milik sendiri (Vercel, Cloudflare Workers, Deno Deploy, Netlify) termasuk auto-deploy; relay buatan 9FlowGo memakai secret, relay lama dari 9router (tanpa secret) tetap bisa dipakai
- Token Saver: kompresi output tool (RTK), proxy Headroom, prompt ringkas Caveman/Ponytail, jawaban di depan, custom system prompt + few-shot, REA guidance, pxpipe (konteks besar format Claude dirender jadi PNG padat)
- Tunnel publik via cloudflared atau Tailscale Funnel, dengan installer (cloudflared diverifikasi SHA-256) dan registrasi URL stabil opsional
- Penulis konfigurasi untuk 19 CLI (Claude Code, Codex, OpenCode, Droid, Crush, Cline, Kilo, OpenClaw, Hermes, Cowork, DeepSeek TUI, jcode, Grok Build, Pi, OMP, Forge, Smelt, CodeWhale, Copilot)
- Menu di terminal: `9flow-go` menyalakan gateway sebagai proses anak (token admin acak, hanya di memori) lalu menawarkan dashboard, menu terminal, dan system tray. Kalau gateway sudah berjalan, menu menempel ke sana. Tanpa terminal, atau dengan `9flow-go serve`, hanya gateway yang berjalan. Opsi `--port` dan `--host` ditulis sebelum perintah
- `9flow-go tools` memasang, memperbarui, dan menghapus tool coding dari terminal (menu interaktif, atau `list`, `install`, `update`, `remove [--data] [--yes]`), juga saat gateway mati. Memakai pemasang dan folder yang sama dengan dashboard; keduanya bergiliran lewat kunci `DATA_DIR/tools.lock`. Tidak tersedia di container
- `9flow-go doctor` memeriksa program, folder data, gateway, akun, combo, alat CLI, dan entri hosts MITM, lalu memberi saran untuk tiap masalah (`application/doctor`; faktanya dikumpulkan `cmd/9flow-go/doctor.go`). Hanya membaca: database dibuka dengan `mode=ro`. API key tidak ditampilkan dan alamat email disamarkan. Opsi `--json` dan `--offline`; berakhir dengan kode 1 bila ada yang tidak berfungsi. Ada juga di menu awal
- `9flow-go uninstall` menghentikan gateway (lewat kata sekali pakai di `DATA_DIR/9flow-go.run`, 0600), mengembalikan alat CLI yang mengarah ke gateway lokal, mematikan mulai saat login, mencabut sertifikat MITM, lalu menghapus program dan PATH. Data hanya dihapus bila diminta, dan hanya di `~/.9flow-go`
- Cek versi (`9flow-go --version`, `GET /api/version`) dan self-update terverifikasi (SHA-256, opsional ed25519)
- Manajemen model: disable/enable, model custom, status cooldown, sinkron katalog models.dev, tes model; tes/validasi koneksi provider, override header per provider, preset combo
- Translator console (deteksi format, konversi, dry run, kirim), console log 200 baris, request logger opsional (`ENABLE_REQUEST_LOGS=true`)
- MCP bridge stdio→SSE untuk server MCP lokal (Cowork), file skill `SKILL.md` di `/skills/{id}/SKILL.md` (sumbernya folder `skills/`, juga bisa dipasang dengan `npx skills add keyzerra/9FlowGo`)
- Kontrol proses Headroom lokal, monitor pxpipe, backup/restore database, watchdog tunnel (restart otomatis saat proses mati, jaringan berganti, atau bangun dari sleep)
- MITM proxy lokal untuk IDE (Antigravity, Kiro; GitHub Copilot hanya lewat API): CA lokal, entri hosts per tool, dan pemetaan model ke provider mana pun (tab *MITM*)
- Impor kredensial GitLab Duo (personal access token) dan Xiaomi MiMo (API key, termasuk auto-import dari `auth.json` lokal)
- Importer data dari 9router lama, termasuk riwayat usage; `9flow-go reset-password` untuk memulihkan akses dashboard
- SQLite pure Go (tanpa CGO), satu binary

## Menjalankan

```bash
go run ./cmd/9flow-go
# build dengan versi: go build -ldflags "-X main.version=1.2.3" ./cmd/9flow-go
```

Buka `http://127.0.0.1:20128/` dan masuk dengan password `123456`. Password ini berlaku sampai Anda
menggantinya di *Settings → Security*, dan **hanya diterima dari mesin lokal**.

| Env | Default | Keterangan |
|---|---|---|
| `ADMIN_TOKEN` | | Bearer token statis untuk `/api/*` (otomasi); opsional bila memakai login dashboard |
| `INITIAL_PASSWORD` | | Password dashboard sampai diganti dari UI |
| `JWT_SECRET` | dibuat otomatis | Kunci HS256 sesi dashboard (min. 16 karakter); jika kosong disimpan di `DATA_DIR/jwt-secret` (0600) |
| `AUTH_COOKIE_SECURE` | | `true` memaksa flag `Secure` pada cookie (otomatis bila https / `PUBLIC_URL` https) |
| `CLOUDFLARE_TUNNEL_TOKEN`, `CLOUDFLARE_TUNNEL_URL` | | Named tunnel cloudflared (tanpa ini: quick tunnel `trycloudflare.com`) |
| `FLOWGO_NO_ANIMATION` | | Bila diisi, semua animasi di terminal mati |
| `UPDATE_CHECK_URL` | rilis GitHub | URL JSON https (`version` atau `tag_name`) untuk cek versi, paling sering sekali per jam. `off` mematikan cek versi dan self-update. Build tanpa nomor versi (`dev`) tidak mengecek |
| `UPDATE_MANIFEST_URL` | `update.json` di rilis GitHub terbaru | Manifest https untuk self-update: `{"version":"1.2.3","assets":{"linux-amd64":{"url":"https://…","gzip":"https://…","sha256":"…","signature":"base64 ed25519"}}}`. `gzip` (opsional) adalah file yang sama dalam bentuk terkompres; `sha256` dan `signature` selalu dari program aslinya |
| `UPDATE_PUBLIC_KEY` | | Kunci publik ed25519 (base64/hex). Bila diset, setiap update wajib bertanda tangan |
| `TUNNEL_WORKER_URL` | | Opt-in: worker registry (https) yang memetakan shortId tetap ke URL quick tunnel (`https://r{shortId}.{host}`) |
| `MITM_LISTEN_HOST` | `127.0.0.1` | Alamat listen MITM proxy (port 443) |
| `API_KEY_SECRET` | dibuat otomatis | Secret HMAC untuk local API key; jika kosong disimpan di `DATA_DIR/api-key-secret` (0600). Key yang sudah ada tetap berlaku kalau nilainya berganti |
| `PORT` / `HOSTNAME` | `20128` / `127.0.0.1` | Alamat listen. `HOSTNAME` yang sama dengan nama komputer diabaikan (Git Bash dan container mengisinya sendiri), kecuali diberikan lewat `--host`. Di container, isi `0.0.0.0` |
| `DATA_DIR` | `~/.9flow-go` | Lokasi `router.db` dan `oauth-providers.json` |
| `PUBLIC_URL` | | Basis URL publik (`BASE_URL` juga dibaca) untuk redirect OAuth (`{PUBLIC_URL}/oauth/callback`) |
| `MACHINE_ID`, `MACHINE_ID_SALT` | turunan hostname | Namespace API key |
| `UPSTREAM_HEADER_TIMEOUT` | `120s` | Batas tunggu header respons upstream |
| `HTTP_PROXY` / `HTTPS_PROXY` / `NO_PROXY` | | Proxy keluar |
| `LOG_LEVEL` | info | `debug` untuk log per request |

Di container, `HOSTNAME`, `DATA_DIR`, dan `UPDATE_CHECK_URL` sudah diisi oleh image, dan `INITIAL_PASSWORD` wajib diisi: lihat
[DOCKER.md](../DOCKER.md).

### Pindah dari 9router

```bash
go run ./cmd/9flow-go import-9router --from ~/.9router/db/data.sqlite
```

Proxy pool ikut diimpor beserta kaitannya ke koneksi dan provider. Aman dijalankan ulang (upsert). API key lama tetap
berlaku apa pun `API_KEY_SECRET`-nya, karena dikenali dari catatannya di database. Laporan JSON mencantumkan data yang dilewati
(mis. provider yang sengaja tidak di-port).

## Dashboard (UI asli 9router)

`web-ui/` berisi UI asli 9router (Next.js) yang di-export sebagai file statis dan di-embed ke binary.
Semua panggilan `/api` dan `/v1` dijawab Go; tidak perlu Node.js saat runtime.

```bash
make build      # npm ci + next build (static export) → disalin ke internal/adapter/inbound/http/webui → go build
make webui-clean  # kembali ke placeholder: binary tanpa dashboard (/ hanya menampilkan pemberitahuan)
```

Pengembangan UI: jalankan `go run ./cmd/9flow-go` di satu terminal dan `make dev-ui` di terminal lain, lalu buka
`http://localhost:20127` (Next dev server meneruskan `/api` dan `/v1` ke `GO_API_URL`, default `:20128`).

- `/` → `/dashboard/` (atau `/login/` bila belum masuk). Binary yang di-build tanpa UI (`go build` saja) tetap
  melayani API, tetapi `/` hanya menampilkan pemberitahuan untuk menjalankan `make build`.
- Route dinamis (`/dashboard/providers/{id}` dst.) di-export sekali dengan ID `__`; Go menyajikan halaman itu
  untuk ID apa pun dan halaman membaca ID dari URL.
- CSP halaman UI mengizinkan script inline Next.js lewat hash per halaman; Monaco (halaman Translator) dimuat
  dari `cdn.jsdelivr.net` seperti aslinya.
- Lapisan kompatibilitas API sedang dikerjakan per halaman. Sudah: login (`/api/auth/status`, `/api/auth/login`),
  pengaturan (`GET`/`PATCH /api/settings`, termasuk field auth OIDC/SAML, ganti password dan `comboStrategies`),
  koneksi provider (`/api/providers`), API key (`/api/keys`), combo (`/api/combos`), alias model
  (`/api/models/alias`) dan custom provider (`/api/provider-nodes`). Katalog provider ada di `/api/catalog/providers`.

## Contoh pemakaian

```bash
A="Authorization: Bearer $ADMIN_TOKEN"
# akun provider
curl -s -H "$A" localhost:20128/api/connections -d '{"provider":"groq","apiKey":"gsk_...","priority":1}'
# Bedrock dengan IAM key (secret = secret access key)
curl -s -H "$A" localhost:20128/api/connections -d '{"provider":"bedrock","apiKey":"<secret>","options":{"region":"us-east-1","accessKeyId":"AKIA..."}}'
# combo smart
curl -s -H "$A" localhost:20128/api/combos -d '{"name":"auto","strategy":"smart","models":["groq/llama-3.3-70b-versatile","anthropic/claude-sonnet-4-5"],"config":{"routerModel":"oc/jev-1.13-free"}}'
# combo fusion
curl -s -H "$A" localhost:20128/api/combos -d '{"name":"council","strategy":"fusion","models":["openai/gpt-4o","anthropic/claude-sonnet-4-5","gemini/gemini-2.5-pro"],"config":{"judgeModel":"anthropic/claude-sonnet-4-5"}}'
# API key klien (key lengkap hanya ditampilkan sekali)
curl -s -H "$A" localhost:20128/api/keys -d '{"name":"laptop"}'
# panggil seperti OpenAI
curl -s localhost:20128/v1/chat/completions -H "Authorization: Bearer sk-..." \
  -d '{"model":"auto","messages":[{"role":"user","content":"halo"}]}'
```

### Provider OAuth (`DATA_DIR/oauth-providers.json`)

Client ID dan endpoint OAuth diisi operator; tidak ada yang di-embed di kode.

```json
{
  "corp-llm": {
    "name": "Corp LLM", "format": "openai",
    "baseUrl": "https://llm.corp.example/v1/chat/completions", "models": ["corp-large"],
    "oauth": {
      "clientId": "...", "tokenUrl": "https://sso.corp.example/oauth/token",
      "authorizeUrl": "https://sso.corp.example/oauth/authorize", "usePkce": true,
      "deviceCodeUrl": "https://sso.corp.example/oauth/device", "scopes": ["llm"]
    }
  }
}
```

Untuk provider bawaan cukup `{"<id>": {"oauth": {...}}}`. Semua URL wajib https (kecuali loopback).
Login dilakukan dari dashboard, atau lewat `POST /api/oauth/{provider}/authorize` dan
`POST /api/oauth/{provider}/device` + `POST /api/oauth/device/{flowId}/poll`.

## Management API (cookie sesi dashboard atau `Authorization: Bearer $ADMIN_TOKEN`)

| Method & path | Fungsi |
|---|---|
| `GET /api/providers` | Katalog provider (termasuk `options` dan flag `oauth`) |
| `GET/POST /api/connections`, `PATCH/DELETE /api/connections/{id}`, `POST /api/connections/{id}/reset` | Akun provider (secret dan option sensitif selalu di-mask) |
| `GET/POST /api/combos`, `PUT/DELETE /api/combos/{id}` | Combo (`strategy`, `config`) |
| `GET/POST /api/cli-tools/opencode-mcp`, `PATCH/DELETE /api/cli-tools/opencode-mcp/{name}` | MCP di konfigurasi global OpenCode, hanya dari komputer ini. Nilai header dan variabel tidak pernah dikirim balik |
| `GET /api/combos/speeds` | Kecepatan terukur anggota combo `fastest` (`ms` untuk jawaban sekitar 300 token; 0 = belum terukur) |
| `GET /api/models/alias`, `PUT/DELETE /api/models/alias/{alias}` | Model alias |
| `GET/POST /api/provider-nodes`, `PUT/DELETE /api/provider-nodes/{id}` | Endpoint custom |
| `GET/POST /api/keys`, `PATCH/DELETE /api/keys/{id}` | Local API key |
| `GET/PUT /api/settings` | Strategi global, `requireApiKey` |
| `GET /api/usage/history?since=24h`, `GET /api/usage/stats?period=7d&keyId=...` | Usage |
| `GET/PUT /api/pricing` | Harga per juta token |
| `POST /api/oauth/{provider}/authorize`, `POST /api/oauth/{provider}/device`, `POST /api/oauth/device/{flowId}/poll` | Login OAuth |
| `GET/POST /api/proxy-pools`, `GET/PUT/DELETE /api/proxy-pools/{id}`, `POST /api/proxy-pools/{id}/test` | Proxy pool (`type`: http, relay, vercel, cloudflare, deno, netlify; `relaySecret` opsional dan tidak pernah dikembalikan; `proxyUrl` dikembalikan utuh, termasuk kata sandinya, ke admin yang login) |
| `POST /api/proxy-pools/{vercel\|cloudflare\|deno\|netlify}-deploy`, `GET /api/proxy-pools/relay-template?platform=` | Deploy relay ke akun sendiri (token tidak disimpan) / ambil kode worker + secret acak |
| `GET /api/tunnel`, `POST /api/tunnel/{cloudflare\|tailscale}/enable\|disable\|install` | Tunnel (enable/install hanya dari lokal; pemanggil dari luar selalu wajib punya kunci API; install = SSE progress) |
| `GET /api/cli-tools`, `GET/POST/DELETE /api/cli-tools/{tool}` | Konfigurasi CLI (perlu login; Cowork hanya dari lokal) |
| `GET/POST /api/cli-tools/installer` | Status tool, atau `{"tool","action"}` dengan `install`, `update`, `uninstall`; hanya dari lokal. `"data": true` pada `uninstall` ikut menghapus pengaturan, login, dan percakapan tool itu; `GET ...?data=<tool>` menampilkan foldernya, dan `GET ...?latest=<tool>` membandingkan versinya dengan yang terbaru tanpa mengunduh. Tiap tool dan Node.js-nya ada di `DATA_DIR/tools`, perintahnya di `~/.local/bin` (Windows: `%LOCALAPPDATA%\Programs\9FlowGo`). Hermes memakai pemasang resminya |
| `POST /api/cli-tools/odysseus-local` | Pasang (`install`), nyalakan (`start`), matikan (`stop`), perbarui (`update`), atau hapus (`uninstall`, dengan `"data": true` chat dan akunnya ikut dihapus) Odysseus di komputer ini, hanya dari lokal. Terpasang di `~/odysseus`; log dan alamatnya di `DATA_DIR/odysseus`. Port 7000, atau berikutnya yang kosong sampai 7009 |
| `GET/POST/DELETE /api/cli-tools/odysseus-settings`, `POST/DELETE /api/cli-tools/odysseus-connection` | Odysseus: status, Apply, Reset / masuk sekali dengan akun adminnya, putuskan. Sesinya (7 hari) disimpan terenkripsi di `DATA_DIR/odysseus-session`; kata sandinya tidak disimpan |
| `GET/POST/DELETE/PATCH /api/cli-tools/antigravity-mitm`, `GET/PUT /api/cli-tools/antigravity-mitm/alias` | MITM proxy: status, start, stop, DNS per tool / trust cert, pemetaan model (hanya dari lokal) |
| `GET/POST /api/terminal`, `DELETE /api/terminal/{id}`, `GET /api/terminal/{id}/ws` | Shell untuk halaman Terminal (dari jaringan mana pun, selalu perlu sesi) |
| `GET /api/version`, `POST /api/version/update` | Versi berjalan/terbaru; self-update (hanya dari lokal, SSE progress, lalu restart) |
| `GET /api/version/seen`, `POST /api/version/seen` | Apakah layar "yang baru" setelah update belum ditampilkan; menandainya sudah. Versi terakhir yang dilihat ada di `DATA_DIR/seen-version` |
| `GET /api/models`, `GET/POST /api/models/availability`, `GET/POST/DELETE /api/models/disabled\|custom`, `GET/POST /api/models/catalog-sync`, `POST /api/models/test` | Manajemen model |
| `POST /api/providers/{id}/test\|test-models\|validate`, `POST /api/providers/test-batch`, `GET /api/providers/{id}/models`, `GET/PUT /api/providers/{id}/overrides`, `POST /api/provider-nodes/validate` | Tes provider, model live, override header |
| `POST /api/translator/translate\|send\|save`, `GET /api/translator/load`, `GET/DELETE /api/translator/console-logs`, `GET /api/translator/console-logs/stream` | Translator console dan console log |
| `GET /api/mcp`, `GET /api/mcp/{plugin}/sse`, `POST /api/mcp/{plugin}/message`, `GET /api/skills` | MCP bridge (lokal) dan skills |
| `GET /api/headroom/status`, `POST /api/headroom/start\|stop\|restart`, `GET/POST/DELETE /api/headroom/extras` | Proses Headroom (lokal) |
| `GET /api/pxpipe/status\|stats\|logs`, `POST /api/pxpipe/start\|stop\|restart\|health\|install` | Monitor pxpipe |
| `GET/POST /api/settings/database` | Backup/restore. Filenya berformat backup 9router, jadi bisa dipulihkan di 9router asli maupun 9FlowGo; database-nya sendiri tetap terpisah (header `X-9r-Password` atau field `password`, atau `ADMIN_TOKEN`) |
| `PATCH /api/settings`, `POST /api/settings/proxy-test`, `GET/POST /api/combos/presets` | Settings parsial, uji proxy, preset combo |
| `POST /api/oauth/gitlab/pat`, `POST /api/oauth/xiaomi-mimo/api-key`, `GET/POST /api/oauth/xiaomi-mimo/auto-import` | Impor kredensial |
| `POST /api/dashboard/chat/completions` | Chat dari dashboard (sesi admin) |
| `POST /api/auth/key`, `GET /api/portal/key\|secret\|usage\|models`, `POST /api/portal/logout` | Login dengan API key dan portalnya (cookie sendiri, hanya data key itu) |
| `POST /api/auth/oidc/test\|saml/test`, `POST /api/auth/reset-password` | Tes konfigurasi SSO, reset password (lokal) |
| `GET /api/auth/status`, `POST /api/auth/login\|logout\|password`, `GET/PUT /api/auth/config`, `GET /api/auth/oidc/login\|callback`, `GET /api/auth/saml/login\|metadata`, `POST /api/auth/saml/acs` | Login dashboard |

Pengaturan baru di `PUT /api/settings`: `outboundProxyEnabled/Url/NoProxy`, `providerStrategies.{p}.proxyPoolId`,
`rtkEnabled`, `headroomEnabled/Url/CompressUserMessages/TimeoutMs`, `cavemanEnabled/Level`, `answerFirstEnabled`, `ponytailEnabled/Level`,
`customPromptEnabled`, `customPrompt`, `customPromptConfig` (hanya disimpan untuk backup, tidak dipakai), `reaAllowEnabled`, `pxpipeEnabled/MinChars/TimeoutMs`,
`tunnelDashboardAccess`. `PUT /api/auth/config` menerima `mode` (`password`, `sso`, `both`; `oidc` = alias `sso`)
dan blok `saml` (`entryPoint`, `idpEntityId`, `idpCert`, `spEntityId`, `loginLabel`, `attributeEmail`, `attributeName`,
`allowedEmails`, atau `idpMetadataXml` untuk mengisi semuanya dari metadata IdP). Klien bisa mematikan
Token Saver per request dengan header `X-9router-Token-Saver: off`.

Alias path: `/v1/v1/*`, `/responses`, `/codex/*` (klien Codex) diarahkan ke handler yang sama.

## Catatan keamanan

- `/api/*` dilindungi sesi dashboard (cookie HttpOnly, SameSite=Lax, JWT HS256 24 jam) atau `ADMIN_TOKEN`
  (constant-time). Request yang mengubah data dengan cookie ditolak bila `Origin` beda host.
  Route publik di luar inference: `/oauth/callback`, `/api/auth/{status,login,key,logout,oidc/*,saml/*}`, `/api/portal/*` (perlu sesi portal),
  `/api/health`, `/api/init`, `/api/tags`, `/api/locale`, `/api/settings/require-login`, `/skills/*`.
- Password disimpan dengan bcrypt (hash PBKDF2 lama tetap diterima). 5 gagal mengunci IP 30 dtk → 2 mnt → 10 mnt → 30 mnt.
  Mengganti password mencabut semua sesi lama. Password default ditolak untuk klien non-lokal.
- OIDC: state (cookie + server, sekali pakai), PKCE S256, nonce; ID token diverifikasi tanda tangan (JWKS),
  `iss`, `aud`/`azp`, `exp`. `allowedEmails` membatasi siapa yang boleh masuk (butuh email terverifikasi);
  **kosongkan hanya bila IdP sendiri sudah membatasi user untuk client ini**. Client secret tidak pernah dikembalikan API.
- *Require login* bisa dimatikan di halaman Settings: dashboard lalu terbuka untuk siapa pun yang bisa menjangkau port-nya
  (kecuali backup, shutdown dan update). Bawaannya router hanya mendengarkan di `127.0.0.1`.
- SAML: respons harus ditandatangani IdP dan hanya diterima sekali; login yang dimulai dari IdP juga diterima;
  respons/assertion wajib bertanda tangan sertifikat IdP yang dikonfigurasi; issuer, audience, destination,
  jendela waktu dan replay assertion diperiksa. Cookie `saml_state` (SameSite=None karena ACS adalah POST
  lintas situs dari IdP) hanya berisi request ID, dibatasi ke `/api/auth/saml`. Mengganti metode login tidak mengakhiri sesi yang ada; mengganti kata sandi mengakhirinya.
- Relay proxy: relay yang di-deploy 9FlowGo memakai secret (min. 32 karakter, dibandingkan constant-time di worker);
  relay 9router lama tidak punya secret, jadi siapa pun yang tahu URL-nya bisa memakainya. Target http(s) saja,
  redirect tidak diikuti, header relay tidak diteruskan ke upstream. Token platform deploy tidak disimpan.
  Jangan bagikan URL + secret relay: siapa pun yang punya keduanya bisa memakai worker Anda.
- Tunnel install (cloudflared/Tailscale) dan self-update hanya dari mesin lokal. cloudflared dan update
  diverifikasi SHA-256; set `UPDATE_PUBLIC_KEY` agar update juga wajib bertanda tangan ed25519 (tanpa itu,
  siapa pun yang menguasai manifest bisa mengganti biner). Password sudo Tailscale hanya lewat stdin `sudo -S`.
- Registrasi tunnel (`TUNNEL_WORKER_URL`) mengirim URL instance Anda ke worker tersebut; aktifkan hanya untuk worker milik sendiri.
- pxpipe mengubah teks konteks menjadi gambar hanya untuk model yang terbukti bisa membacanya: Claude Fable 5, Claude Opus 5.5, dan Gemini
  (bawaan pxpipe-proxy). Ubah dengan `PXPIPE_MODELS=claude-fable-5,...` atau matikan dengan `PXPIPE_MODELS=off`.
- `HEADROOM_URL` mengganti alamat bawaan proxy Headroom (`http://localhost:8787`), misalnya bila berjalan di kontainer lain.
- Tunnel: traffic tunnel datang dari 127.0.0.1, jadi "lokal" juga mensyaratkan host bukan host tunnel dan
  tanpa header `Cf-Connecting-Ip`/`Cf-Ray`/`Tailscale-*`. Dashboard lewat tunnel bisa dimatikan (`tunnelDashboardAccess`).
- Proxy pool strict tidak pernah jatuh ke koneksi langsung; error proxy dibersihkan dari kredensial.
- Penulis konfigurasi CLI menulis atomik dengan backup `.9flow-go.bak` (0600) dan tidak pernah mengembalikan isi file atau key utuh.
- Headroom menerima isi prompt: arahkan `headroomUrl` hanya ke layanan yang Anda kelola.
- `X-Forwarded-For` hanya dipercaya bila peer TCP adalah loopback (sama seperti `custom-server.js`).
- MITM: proxy berjalan sebagai root/administrator di `127.0.0.1:443`, menambah CA ke trust store sistem dan mengubah berkas hosts.
  Siapa pun yang memegang `DATA_DIR/mitm/rootCA.key` bisa memalsukan situs apa pun bagi mesin ini: jangan disalin. Password sudo
  disimpan terenkripsi (kunci diturunkan dari machine id, jadi hanya melindungi salinan database, bukan akses ke mesin ini) agar
  proxy bisa menyala otomatis. API key untuk proxy terlihat di daftar proses. Mencegat IDE bisa melanggar ketentuan layanannya.
- Secret, token OAuth, dan option sensitif (`sessionToken`, dst.) tidak pernah dikembalikan utuh oleh API.
- URL yang dipasok operator (endpoint Azure, URL OAuth, base URL provider OAuth) wajib https;
  `token_uri` di file service account Vertex diabaikan dan token selalu ditukar di `oauth2.googleapis.com`.
- Dashboard memakai CSP ketat (tanpa inline script) dan merender data API sebagai teks.
- Provider Node menerima base URL http(s) apa pun, termasuk alamat internal; hanya admin yang bisa membuatnya.
- File backup database berisi kredensial provider dan API key dalam bentuk teks biasa (sama seperti di DB): simpan dengan aman.
  Ekspor/impor butuh password dashboard atau `ADMIN_TOKEN`; impor mengganti konfigurasi.
- `ENABLE_REQUEST_LOGS=true` menulis isi request dan response ke `DATA_DIR/logs` (tanpa header): nyalakan hanya untuk debug.
- MCP bridge menjalankan perintah lokal yang sudah ditentukan (bukan dari request) dan hanya menerima koneksi dari mesin ini.
- Watchdog memulihkan tunnel yang terakhir diaktifkan saat start ulang; pemanggil dari luar tetap wajib punya kunci API. Matikan tunnel
  dari dashboard (bukan dengan mematikan proses) agar tidak dipulihkan.
- `9flow-go reset-password` dan `POST /api/auth/reset-password` mengembalikan login ke `INITIAL_PASSWORD`/default
  (default hanya diterima dari lokal) dan mencabut semua sesi.

## Test

```bash
go test -race ./...
```

Mencakup unit test domain (aturan error, cooldown, pemilihan akun, rotasi combo, smart policy,
format key kompatibel JS), translator untuk 4 format beserta stream, executor (vektor uji AWS SigV4,
EventStream, JWT Vertex, URL Azure/Gemini), importer 9router, alur OAuth, dan test end-to-end lewat
HTTP dengan SQLite dan upstream palsu (combo smart/fusion, Responses, Gemini, media, refresh token saat 401).
