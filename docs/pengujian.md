# Pengujian di semua sistem

## Otomatis

`.github/workflows/check.yml` membangun 9FlowGo dan memakainya seperti pengguna baru di Linux dan Windows (macOS hanya bila diminta lewat tombol Run workflow, karena sering mengantre), masing-masing
pada prosesor biasa dan ARM. Rilis sementara hanya mencakup Linux dan Windows (`macos: false` di `release.yml`), karena
GitHub belum punya Mac yang kosong. Alurnya berjalan setiap ada perubahan di `main`, untuk pull request, dan sebelum setiap rilis.
Bisa juga dijalankan sendiri dari halaman *Actions → Check → Run workflow*.

Yang diperiksa `.github/scripts/check.py`, berurutan:

1. Pasang versi lama dengan skrip pasang, lalu panggil `9flow-go` dari terminal baru
2. Nyalakan, buka halaman login, dan masuk
3. Sambungkan provider tiruan, buat API key, kirim permintaan berformat OpenAI dan Anthropic
4. Atur Claude Code dan mulai otomatis saat login
5. Nyalakan ulang: akun, key, dan pengaturan tetap ada
6. Update ke versi baru
7. Masuk lewat browser dan buka halaman utama tanpa galat JavaScript
8. Menu di terminal (Linux dan macOS)
9. System tray: hanya memberi peringatan bila gagal, karena mesin GitHub belum tentu punya desktop
10. Uninstall, lalu pasang lagi: datanya kembali

Hasilnya ada di ringkasan tiap proses. Foto halaman dashboard ada di bagian *Artifacts*.

Di Linux, pemeriksaan yang sama bisa dijalankan di komputer sendiri. Ia memakai folder home sementara. Susunan folder yang
dibutuhkannya tertulis di awal skrip.

`.github/workflows/docker.yml` membangun image Docker untuk amd64 dan arm64, lalu `.github/scripts/check-image.sh` memakainya:
masuk dengan `INITIAL_PASSWORD`, membuka dashboard, menjalankan perintah di dalamnya, dan memastikan data tetap ada setelah
container diganti. Saat rilis, image itu diterbitkan ke GHCR setelah programnya terbit.

## Oleh orang

Yang ini tidak bisa dinilai mesin. Mintalah satu pengguna Windows mencobanya, dan satu pengguna Mac setelah macOS ikut dirilis,
sekitar 10 menit.

Linux, dan macOS nanti, di terminal:

```bash
curl -fsSL https://raw.githubusercontent.com/keyzerra/9FlowGo/main/install.sh | sh
```

Windows, di PowerShell:

```powershell
irm https://raw.githubusercontent.com/keyzerra/9FlowGo/main/install.ps1 | iex
```

| Yang dicoba | Yang diharapkan |
|---|---|
| Pasang dengan perintah di atas | Selesai tanpa pesan merah. Catat kalau ada peringatan dari Windows, macOS, atau antivirus |
| Buka terminal baru, ketik `9flow-go` | Robot K terisi air, tersenyum, lalu logo K dan menunya tampil rapi dan airnya bergerak. Saat keluar, robot mengedip (Leave) atau tertidur (Exit, Stop) |
| Tombol panah, Enter, Esc | Pindah dan memilih dengan benar |
| *Open the dashboard* | Browser terbuka sendiri. Masuk dengan `123456` |
| Buka tiap menu di dashboard | Tidak ada tampilan yang rusak |
| Halaman *Terminal*: jalankan perintah, lalu Ctrl+C pada `ping -t 127.0.0.1` | Shell terbuka (PowerShell di Windows), dan Ctrl+C hanya menghentikan perintahnya |
| Sambungkan satu provider, kirim satu permintaan | Jawabannya datang dan muncul di Usage |
| *Hide to the system tray*, lalu tutup terminal | Ikon K muncul di tray. *Open dashboard* dan *Quit* berfungsi |
| Aktifkan *Start at login*, lalu restart komputer | 9FlowGo menyala sendiri. Di Windows tidak ada jendela terminal yang tertinggal |
| `9flow-go uninstall` | Animasinya tampil, dan setelah itu perintahnya tidak ada lagi |

Untuk mencoba rilis percobaan, isi `FLOWGO_VERSION` dengan nomornya sebelum memasang.

Kalau ada yang gagal, minta foto layar, versi sistemnya, dan keluaran `9flow-go serve`.
