<div align="center">

<img src="docs/images/logo.gif" width="128" height="128" alt="Logo 9FlowGo">

# 9FlowGo

**High Performance AI Routing Infrastructure**

AI gateway dan LLM router yang berjalan di komputer Anda sendiri, dalam satu program Go. Hubungkan Claude Code, Codex, Cursor, Cline, dan aplikasi yang kompatibel dengan OpenAI ke lebih dari 90 provider AI lewat satu alamat lokal, dengan perpindahan otomatis dan dashboard web.

[![Rilis terbaru](https://img.shields.io/github/v/release/keyzerra/9FlowGo?label=rilis&color=2f7a57)](https://github.com/keyzerra/9FlowGo/releases/latest)
[![Lisensi: MIT](https://img.shields.io/badge/lisensi-MIT-2f7a57)](LICENSE)
[![Go 1.27+](https://img.shields.io/badge/Go-1.27%2B-2f7a57?logo=go&logoColor=white)](go.mod)
![Linux, Windows](https://img.shields.io/badge/Linux%20%C2%B7%20Windows-1d3c3a)
[![Dukung di Saweria](https://img.shields.io/badge/dukung-Saweria-1d3c3a)](https://saweria.co/keyzerra)

**[Situs web](https://9flowgo.keyzerra.com/id/)** · **[Panduan](https://9flowgo.keyzerra.com/id/docs/)**

[Mulai cepat](#mulai-cepat) · [Provider](#provider) · [Benchmark](#benchmark) · [Pengaturan](#pengaturan) · [Tanya jawab](#tanya-jawab) · [Catatan versi](CHANGELOG.md) · [English](README.md)

[Analisis domain](docs/analisis-domain.md) · [Arsitektur hexagonal](docs/arsitektur-hexagonal.md) · [Refactoring ke Go](docs/refactoring-golang.md)

<img src="docs/images/usage.gif" width="860" alt="Halaman Usage: total permintaan dan peta provider yang sedang bekerja">

</div>

## Mengapa 9FlowGo

Agen koding dan aplikasi AI masing-masing meminta provider, format, dan key sendiri. 9FlowGo berada di tengahnya. Arahkan alat Anda ke satu alamat, lalu 9FlowGo memilih provider dan akunnya, menerjemahkan permintaannya, dan berpindah ke cadangan saat ada yang gagal atau mencapai batas.

<img src="docs/images/flow.id.svg" width="860" alt="Claude Code, Codex, Cline, dan aplikasi OpenAI apa pun mengirim permintaan ke 9FlowGo: satu alamat, satu key. 9FlowGo memakai akun 1 Provider A, pindah ke akun 2 saat akun pertama mencapai batas, lalu ke Provider B. Endpoint Anda sendiri juga bisa menjadi cadangan.">

## Fitur

- **Klien apa pun, provider mana pun.** OpenAI Chat Completions, OpenAI Responses, Anthropic Messages, dan Google Gemini saling diterjemahkan, termasuk streaming, tool call, gambar, dan reasoning.
- **Lebih dari 90 provider.** Masuk dengan akun, tempel API key, pakai paket gratis, atau tambahkan endpoint Anda sendiri yang kompatibel dengan OpenAI atau Anthropic.
- **Berpindah otomatis.** Pakai beberapa akun per provider, dengan jeda terpisah untuk tiap model.
- **Combo.** Gabungkan beberapa model dalam satu nama: dicoba berurutan, bergiliran, dipilihkan oleh model kecil, atau digabung jawabannya.
- **Siap untuk 28 alat koding.** Diatur dari dashboard, atau lewat panduan. [Lihat daftarnya](#bisa-dipakai-dengan).
- **Sekaligus memasangnya.** 19 alat koding dan [Odysseus](https://github.com/odysseus-dev/odysseus) bisa dipasang dengan satu klik atau satu perintah, tanpa menyiapkan Node.js dan tanpa hak administrator. Memperbarui dan menghapusnya juga di tempat yang sama.
- **Pemakaian dan kuota.** Permintaan, token, perkiraan biaya, peta provider langsung, dan sisa kuota tiap akun.
- **Token Saver.** Meringkas keluaran alat dan prompt sebelum dikirim.
- **Prompt Injection.** Beri sebuah model instruksi Anda sendiri dan pakai dengan nama baru, atau tambahkan ke semua permintaan.
- **Lebih dari chat.** Gambar, suara, transkripsi, video, embedding, pencarian web, dan pengambilan halaman web.
- **Bisa dipakai bersama.** API key dengan batas model dan anggaran, login kata sandi, OIDC, atau SAML, halaman tempat pemegang key melihat pemakaian dan batasnya sendiri, proxy pool, dan akses publik lewat Cloudflare Tunnel atau Tailscale.
- **Nyaman di mana saja.** 35 bahasa, mode terang dan gelap, di ponsel, tablet, dan desktop.

<table>
  <tr>
    <td width="50%"><img src="docs/images/providers.gif" alt="Halaman Providers"></td>
    <td width="50%"><img src="docs/images/quota.gif" alt="Halaman Quota Tracker"></td>
  </tr>
  <tr>
    <td align="center"><sub>Providers: yang dipakai, dan katalog sisanya</sub></td>
    <td align="center"><sub>Quota Tracker: sisa kuota tiap akun</sub></td>
  </tr>
</table>

## Provider

Lebih dari 90 provider sudah tersedia. Beberapa di antaranya:

<img src="docs/images/providers.svg" width="860" alt="Akun dan langganan: Claude Code, OpenAI Codex, GitHub Copilot, Cursor, Kiro, Antigravity, xAI Grok, Kimi, Z.ai GLM, Qoder. API key dan tingkat gratis: OpenAI, Anthropic, Gemini, DeepSeek, OpenRouter, Groq, Mistral, NVIDIA NIM, Cloudflare, Azure OpenAI, AWS Bedrock, Vertex AI, Together AI, Vercel AI, Alibaba, Cohere, Perplexity, MiniMax, Ollama, SiliconFlow. Gambar, suara, dan web: ElevenLabs, Google TTS, Fish Audio, Black Forest Labs, Stability AI, Fal.ai, Runway, Firecrawl, Jina AI, Brave Search.">

Belum ada di daftar? Tambahkan endpoint apa pun yang kompatibel dengan OpenAI atau Anthropic lewat alamat dan key-nya. Nama dan logo adalah milik pemiliknya masing-masing; 9FlowGo tidak berafiliasi dengan mereka.

## Bisa dipakai dengan

Claude Code, OpenAI Codex, Cursor, Cline, GitHub Copilot, OpenCode, Kilo Code, Roo Code, Continue, Factory Droid, Qwen Code, Grok Build, Devin CLI, Antigravity, Kiro, Claude Cowork, Odysseus, Crush, ForgeCode, Hermes Agent, OpenClaw, DeepSeek TUI, OpenDesign, CodeWhale, Smelt, jcode, Pi, dan Oh My Pi.

Aplikasi lain yang alamat OpenAI, Anthropic, atau Gemini-nya bisa diatur juga bisa dipakai. Amp CLI bisa dipasang dari 9FlowGo, tetapi hanya bekerja dengan akun Amp.

<details>
<summary>Memasang alat dari 9FlowGo</summary>

Buka alatnya di **CLI Tools** lalu tekan **Install**, atau pakai terminal, juga saat 9FlowGo tidak menyala:

```bash
9flow-go tools                  # memilih dari menu
9flow-go tools install claude
9flow-go tools update           # semua yang dipasang 9FlowGo
9flow-go tools remove claude    # tambahkan --data untuk ikut menghapus pengaturan dan percakapannya
```

- Programnya diambil dari pembuatnya: npm, rilis GitHub, atau pemasang resmi proyeknya.
- Programnya disimpan di `~/.9flow-go/tools`, dan perintahnya bisa dipakai di setiap terminal baru. Hermes Agent dan Odysseus punya folder sendiri. Odysseus dipasang dari dashboard dan membutuhkan Python 3.11 atau yang lebih baru.
- Pengaturan dan percakapan tetap di tempat yang ditentukan tiap alat. Kalau 9FlowGo dihapus beserta datanya, program di foldernya ikut terhapus.
- Alat yang Anda pasang sendiri tidak pernah disentuh.
- Berlaku di komputer tempat 9FlowGo berjalan, bukan dari perangkat lain dan bukan di dalam container.

</details>

## Benchmark

9FlowGo adalah penulisan ulang [9Router](https://github.com/decolua/9router) dalam Go. Komputer, permintaan, dan provider tiruan yang sama, nilai tengah dari tiga putaran:

<img src="docs/images/benchmark.svg" width="860" alt="9Router dan 9FlowGo. Waktu mulai: 335 ms dan 17 ms. Memori saat diam: 144 MB dan 48 MB. Memori setelah beban: 626 MB dan 123 MB. Chat 64 bersamaan: 619 dan 2.671 permintaan per detik.">

Keunggulannya ada pada memori dan saat melayani banyak permintaan sekaligus. Untuk satu orang dengan satu permintaan pada satu waktu, yang menentukan adalah lamanya model menjawab, dan halaman dashboard terbuka sama cepatnya di keduanya.

**[Hasil lengkap, cara pengujian, dan bagian yang dimenangkan 9Router →](docs/benchmark.md)** (bahasa Inggris)

## Mulai cepat

Panduan langkah demi langkah untuk tiap alat ada di [situs web](https://9flowgo.keyzerra.com/id/docs/).

### 1. Pasang

**Linux**

```bash
curl -fsSL https://raw.githubusercontent.com/keyzerra/9FlowGo/main/install.sh | sh
```

**Windows**, di PowerShell

```powershell
irm https://raw.githubusercontent.com/keyzerra/9FlowGo/main/install.ps1 | iex
```

**Docker**

```bash
docker run -d --name 9flow-go -p 127.0.0.1:20128:20128 -v 9flow-go-data:/app/data \
  -e INITIAL_PASSWORD=kata-sandi-anda ghcr.io/keyzerra/9flowgo:latest
```

Buka <http://127.0.0.1:20128>, lalu lanjut ke [langkah 3](#3-hubungkan). [Selengkapnya tentang Docker](DOCKER.md) (dalam bahasa Inggris): Compose, update, dan server.

**macOS:** program siap pakainya belum ada, dan menyusul setelah dicoba di Mac. Sementara itu, bangun dari kode sumber seperti dijelaskan di bawah.

Skrip ini memilih file yang cocok untuk komputer Anda, memeriksa checksum-nya, dan membuat `9flow-go` bisa dipanggil di setiap terminal baru. Tidak perlu hak administrator. Versi berikutnya bisa dipasang dari menu atau dashboard.

<details>
<summary>Unduh sendiri, bangun dari kode sumber, atau hapus</summary>

**Unduh sendiri:** halaman [rilis](https://github.com/keyzerra/9FlowGo/releases/latest) berisi satu program untuk tiap sistem, dan salinan `.gz` yang lebih kecil untuk dibuka dulu. Di Linux, beri izin dengan `chmod +x`. File-nya belum ditandatangani, jadi Windows bisa menampilkan peringatan.

**Dari kode sumber**, dengan [Go](https://go.dev/dl/) 1.27+, [Node.js](https://nodejs.org/) 22+, dan `make`:

```bash
git clone https://github.com/keyzerra/9FlowGo.git
cd 9FlowGo
make build
./9flow-go
```

**Hapus:**

```bash
9flow-go uninstall
```

Perintah ini menghentikan 9FlowGo, mengembalikan pengaturan alat koding Anda, mematikan mulai otomatis, lalu menghapus programnya. Semuanya ditanyakan dulu, termasuk apakah akun, API key, dan riwayat Anda ikut dihapus. Pilihan yang sama ada di menu, di **Terminal menu → Settings**.

</details>

### 2. Jalankan

```bash
9flow-go
```

Tidak ada yang perlu diatur lebih dulu. Database dan secret dibuat di `~/.9flow-go` saat pertama dijalankan.

9FlowGo menyala dan menampilkan menu. Pindah dengan tombol panah, lalu tekan Enter:

<img src="docs/images/terminal.gif" width="760" alt="Menu di terminal: logo terisi air, lalu provider, pencarian provider baru, combo, dan alat koding dibuka dengan tombol panah">

| Pilihan | Fungsinya |
|---|---|
| Open the dashboard | Membuka dashboard di browser |
| Terminal menu | Mengatur provider, API key, combo, alat koding, dan setelan tanpa browser |
| Coding tools | Memasang, memperbarui, atau menghapus Claude Code, Codex, dan lainnya |
| Hide to the system tray | 9FlowGo tetap berjalan setelah terminal ditutup |
| Exit | Menghentikan 9FlowGo |

Di server atau sebagai layanan, pakai `9flow-go serve`. Menunya tidak muncul dan log-nya ditampilkan.

### 3. Hubungkan

1. Pilih **Open the dashboard**, atau buka <http://127.0.0.1:20128>, dan masuk dengan kata sandi `123456`. Kata sandi ini hanya diterima dari komputer ini. Gantilah di **Settings**.
2. Hubungkan provider di **Providers**.
3. Buat key di **Endpoint & Key**.
4. Atur alat Anda di **CLI Tools**, yang juga bisa memasangnya, atau pakai alamatnya langsung:

```bash
curl http://127.0.0.1:20128/v1/chat/completions \
  -H "Authorization: Bearer KEY_9FLOWGO_ANDA" \
  -H "Content-Type: application/json" \
  -d '{"model": "provider/model", "messages": [{"role": "user", "content": "Halo"}]}'
```

<details>
<summary>Dengan OpenAI SDK untuk Python</summary>

```python
from openai import OpenAI

client = OpenAI(base_url="http://127.0.0.1:20128/v1", api_key="KEY_9FLOWGO_ANDA")
answer = client.chat.completions.create(
    model="provider/model",
    messages=[{"role": "user", "content": "Halo"}],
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
| `POST /v1/embeddings`, `/v1/images/generations`, `/v1/audio/speech`, `/v1/audio/transcriptions` | Media OpenAI |
| `POST /v1/search`, `/v1/web/fetch` | Pencarian dan pengambilan halaman web |
| `GET /v1/models` | Model yang bisa dipakai |

## Pengaturan

| Variabel | Bawaan | Kegunaan |
|---|---|---|
| `PORT` | `20128` | Port yang dipakai |
| `HOSTNAME` | `127.0.0.1` | Alamat yang dipakai. Nama komputer sendiri diabaikan, karena beberapa shell mengisinya otomatis |
| `DATA_DIR` | `~/.9flow-go` | Tempat menyimpan database |
| `INITIAL_PASSWORD` | `123456` | Kata sandi dashboard sampai Anda menggantinya |
| `API_KEY_SECRET` | dibuat saat pertama dijalankan | Membuat API key untuk aplikasi Anda sulit ditebak |
| `LOG_LEVEL` | `info` | `debug` mencatat setiap permintaan |
| `FLOWGO_NO_ANIMATION` | | Isi apa saja supaya semua animasi di terminal mati |
| `UPDATE_CHECK_URL` | rilis GitHub | `off` mematikan pengecekan versi baru |

Selebihnya diatur di dashboard. Semua variabel dan rute API ada di [referensi teknis](docs/referensi.md).

<details>
<summary>Perintah</summary>

| Perintah | Kegunaan |
|---|---|
| `9flow-go` | Menyalakan 9FlowGo dan menampilkan menu |
| `9flow-go serve` | Menjalankan tanpa menu, untuk server dan layanan |
| `9flow-go --port 20200` | Memakai port lain |
| `9flow-go tray` | Menjalankan dengan ikon di system tray |
| `9flow-go menu` | Mengatur gateway yang berjalan dari terminal |
| `9flow-go connect <url>` | Mengarahkan alat koding di komputer ini ke server 9FlowGo |
| `9flow-go reset-password` | Kembali ke kata sandi dashboard pertama |
| `9flow-go import-9router` | Memindahkan data dari 9Router |
| `9flow-go tools` | Memasang, memperbarui, atau menghapus alat koding lewat menu, atau dengan `tools install claude`, `tools update`, `tools remove claude` |
| `9flow-go doctor` | Mencari masalah pada akun, combo, alat koding, dan koneksi, lalu memberi tahu cara memperbaikinya. Tidak mengubah apa pun |
| `9flow-go uninstall` | Menghapus 9FlowGo dari komputer ini |
| `9flow-go --help` | Semua perintah |

</details>

### Pindah dari 9Router

```bash
9flow-go import-9router
```

Akun, combo, key, dan riwayat pemakaian Anda disalin, sedangkan data 9Router tetap utuh. File backup bisa dipulihkan di kedua aplikasi.

## Keamanan dan privasi

- 9FlowGo berjalan di komputer Anda dan hanya menerima sambungan dari `127.0.0.1`, kecuali Anda mengubah `HOSTNAME` atau menyalakan tunnel.
- Permintaan dikirim ke provider yang Anda hubungkan. Ketentuan dan kebijakan privasi mereka berlaku, dan sebagian tidak mengizinkan akunnya dipakai lewat aplikasi lain. Periksa lebih dulu.
- Paling sering sekali per jam selama dipakai, 9FlowGo menanyakan nomor versi terbaru ke GitHub. Tidak ada data tentang Anda yang dikirim, dan update hanya dipasang kalau Anda memilihnya. `UPDATE_CHECK_URL=off` mematikannya.
- Database dan file backup menyimpan kredensial provider sebagai teks biasa. Jaga kerahasiaannya.
- Menemukan masalah keamanan? Laporkan secara [tertutup](https://github.com/keyzerra/9FlowGo/security/advisories/new), bukan lewat issue publik.

## Tanya jawab

### Apakah 9FlowGo alternatif untuk 9Router?

Ya. 9FlowGo adalah penulisan ulang 9Router dalam Go, dan dashboard-nya berawal dari dashboard yang sama. 9FlowGo tidak membutuhkan Node.js, memakai lebih sedikit memori, dan melayani lebih banyak permintaan sekaligus ([benchmark](docs/benchmark.md)). `9flow-go import-9router` membawa akun, combo, dan key Anda. 9Router lebih lama ada, komunitasnya jauh lebih besar, dan sudah berjalan di macOS.

### Bagaimana memakai Claude Code dengan model GPT, Gemini, atau DeepSeek?

Hubungkan provider-nya di **Providers**, buka **CLI Tools → Claude Code**, pilih model untuk tiap tingkat Claude, lalu tekan **Apply**. 9FlowGo menerjemahkan antara format Anthropic dan format provider. Codex, Cline, dan alat lain caranya sama.

### Apa yang terjadi kalau sebuah akun mencapai batas?

9FlowGo mencoba akun berikutnya di provider itu. Dengan combo, ia lalu pindah ke model berikutnya, termasuk dari provider lain. Alat Anda tetap memakai alamat dan key yang sama.

### Apakah gratis?

9FlowGo gratis dan sumbernya terbuka. Harga model ditentukan oleh provider. Beberapa punya tingkat gratis, seperti Gemini, OpenRouter, NVIDIA NIM, dan Cloudflare, dengan batas yang mereka tentukan.

### Apa bedanya dengan OpenRouter?

OpenRouter adalah layanan online dengan tagihannya sendiri. 9FlowGo berjalan di komputer atau server Anda, dan memakai akun serta key yang sudah Anda punya. OpenRouter bisa menjadi salah satunya.

### Bisa dijalankan di server untuk satu tim?

Bisa, dengan `9flow-go serve` atau [Docker](DOCKER.md). Beri tiap orang API key dengan model dan anggarannya sendiri, dan lindungi dashboard dengan kata sandi, OIDC, atau SAML. Bila Anda izinkan, mereka bisa masuk dengan key itu untuk melihat pemakaian, batas, dan modelnya saja.

## Pengembangan

```bash
go test ./...             # tes backend
go run ./cmd/9flow-go     # backend di :20128
make dev-ui               # dashboard dengan muat ulang otomatis di :20127, di samping backend
make build                # dashboard dan program
```

Untuk merilis versi, ubah nomornya di `web-ui/package.json`, jelaskan di `CHANGELOG.md`, lalu push tag seperti `v0.2.0`. GitHub Actions membuat program untuk Linux dan Windows, memasang dan memakainya di sana, lalu menerbitkannya hanya kalau semuanya berfungsi. `v0.2.0-rc1` membuat rilis percobaan yang tidak ditawarkan sebagai update.

Pemeriksaan itu ada di `.github/scripts/check.py`, dan juga berjalan untuk setiap perubahan di `main`. Yang hanya bisa dinilai orang ada di [docs/pengujian.md](docs/pengujian.md).

| Folder | Isi |
|---|---|
| `cmd/9flow-go` | Program dan perintahnya |
| `internal/domain`, `internal/application` | Aturan routing dan alur kerja |
| `internal/adapter` | API HTTP, provider, penerjemah, SQLite |
| `web-ui` | Dashboard (Next.js, diekspor dan ditanam di dalam program) |
| `bench` | Benchmark terhadap 9Router |

Ada yang tidak berfungsi? `9flow-go doctor` mencari penyebabnya; laporannya tidak memuat key dan menyamarkan alamat email, jadi bisa disertakan di issue. Laporan bug, ide, dan pull request diterima di [Issues](https://github.com/keyzerra/9FlowGo/issues). Untuk perubahan besar, mohon buka issue lebih dulu.

Konfigurasi alat yang ditulis 9FlowGo memakai kunci `9flowgo`. Pengaturan yang dibuat dengan 9Router (kunci `9router`) tetap dikenali, dan pindah ke nama baru pada Apply berikutnya.

## Dukung

Kalau 9FlowGo membantu pekerjaan Anda, Anda bisa mendukung pengembangannya di [Saweria](https://saweria.co/keyzerra), atau memberi bintang pada repositori ini.

## Kredit dan lisensi

9FlowGo dikembangkan dari [9Router](https://github.com/decolua/9router) karya decolua dan para kontributornya, dan dashboard-nya berawal dari milik mereka. Proyek ini terpisah, dan tidak berafiliasi dengan 9Router maupun provider mana pun.

Dirilis dengan [Lisensi MIT](LICENSE). Lisensi 9Router ada di [LICENSE-9ROUTER](LICENSE-9ROUTER), dan bagian yang berasal darinya disebutkan di [NOTICE](NOTICE).

<div align="center">

<br>

<img src="docs/images/9flow-go.gif" width="620" alt="Tulisan 9FLOW-GO dari huruf blok yang terisi air">

Dibuat dengan ❤️ oleh [Keyzerra](https://keyzerra.com)

</div>
