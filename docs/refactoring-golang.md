[README](../README.id.md) · [Analisis domain](analisis-domain.md) · [Arsitektur hexagonal](arsitektur-hexagonal.md) · **Refactoring ke Go**

# Refactoring dan Penulisan Ulang ke Go

9FlowGo berawal dari [9Router](https://github.com/decolua/9router), gateway AI berbasis JavaScript dan Next.js. Dokumen ini menjelaskan alasan servernya ditulis ulang dalam Go, perubahan strukturnya, cara menjaga perilakunya, dan hasil yang terukur.

## 1. Titik awal

9Router berfungsi baik. Yang ingin diperbaiki adalah struktur dan kebutuhan sumber dayanya:

| Pengamatan | Akibat |
|---|---|
| Alur utama membaca pengaturan, memilih akun, memperbarui token, dan menulis log dalam satu rangkaian | Sulit diuji tanpa database dan jaringan |
| Aturan jeda akun tersebar di beberapa berkas | Tidak ada satu tempat untuk memeriksa kebenarannya |
| Penanganan provider tertentu berada di jalur umum | Provider baru menambah cabang di alur inti |
| Lock per model disimpan sebagai field dengan nama dinamis | Bentuk datanya tidak dijaga |
| Giliran combo disimpan di variabel modul | State tersembunyi, sulit diuji terpisah |
| Membutuhkan Node.js dan ratusan berkas saat dijalankan | Pemasangan dan memori lebih besar |

Server JavaScript, dashboard, dan peluncurnya berjumlah sekitar 197 ribu baris.

## 2. Refactoring atau menulis ulang

*Refactoring* mengubah struktur tanpa mengubah perilaku. Biasanya dilakukan sedikit demi sedikit pada kode yang sama. Di sini bahasanya ikut berganti, sehingga secara teknis ini penulisan ulang. Prinsip refactoring tetap menjadi syaratnya: **dilihat dari luar, perilakunya harus sama**.

Risiko penulisan ulang adalah hilangnya perilaku kecil yang tidak tertulis di mana pun. Tiga pilihan dibuat untuk menekannya:

1. **Dashboard tidak ditulis ulang.** Antarmukanya dipertahankan dan hanya tampilannya yang diubah. Dashboard sekaligus menjadi penguji: bila bentuk jawaban API berbeda, halamannya rusak.
2. **Kode asal menjadi acuan.** Bila ragu, jawabannya dicari di sana, bukan ditebak.
3. **Bertahap.** Gateway inti dulu, lalu impor data, format tambahan, OAuth, provider khusus, media, dan integrasi.

## 3. Alasan memilih Go

| Kebutuhan | Go |
|---|---|
| Banyak stream berjalan bersamaan | Goroutine murah dan bisa memakai semua inti prosesor |
| Mudah dipasang | Satu berkas program, dashboard ikut di dalamnya |
| Kesalahan bentuk data ketahuan lebih awal | Tipe diperiksa saat kompilasi |
| Sedikit ketergantungan | Server HTTP, TLS, dan JSON ada di pustaka standar |
| Beberapa sistem operasi | Kompilasi silang; SQLite memakai versi Go murni tanpa CGO |

Yang dikorbankan: JSON yang bentuknya bebas lebih ringkas ditangani di JavaScript. Karena skema provider lebar dan sering berubah, penerjemah tetap mengolah isi permintaan sebagai `map[string]any`, dan field yang tidak dikenal diteruskan apa adanya.

## 4. Perubahan struktur

### Field dinamis menjadi bagian dari aggregate

Semula, lock sebuah model adalah field di objek akun yang namanya disusun saat berjalan:

```js
export const MODEL_LOCK_PREFIX = "modelLock_";
// akun["modelLock_gpt-5"] = "2026-12-27T10:00:00Z"
```

Sekarang lock punya tempat dan tabel sendiri, dan hanya berubah lewat metode akun:

```go
type Connection struct {
	// Locks memetakan model (atau AllModels) ke waktu berakhirnya.
	Locks map[string]time.Time
	// …
}

func (c *Connection) CoolDown(model string, until time.Time, …)
```

Batas nilai backoff dan arti lock seluruh akun kini dijaga di satu tempat.

### State global menjadi objek

```js
// Sebelum: hidup selama modul dimuat, dipakai bersama
const comboRotationState = new Map();
```

```go
// Sesudah: dibuat saat perakitan, aman dipakai bersamaan
type ComboPlanner struct {
	mu    sync.Mutex
	state map[string]rotation
}
```

Setiap tes membuat `ComboPlanner` sendiri. Kunci `sync.Mutex` diperlukan karena di Go beberapa permintaan benar-benar berjalan pada saat yang sama, sedangkan di JavaScript potongan kode ini tidak pernah terpotong.

### Cabang provider menjadi pendaftaran

```go
// Setiap executor mendaftarkan dirinya dari berkasnya sendiri.
func init() { customExecutors[catalog.ExecutorCopilot] = (*HTTPExecutor).executeCopilot }
```

Cara mengirim dicari menurut jenis executor di katalog, sehingga protokol baru tidak menambah cabang di alur utama. Pemindahan ini belum tuntas: `application/gateway` masih memuat sekitar 27 pemeriksaan khusus provider, terutama untuk menyiapkan permintaan Claude.

### Aturan menjadi data

Penilaian galat bekerja dari daftar `ErrorRule`. Aturannya bisa dibaca sebagai tabel dan diuji satu per satu. Lihat [analisis domain](analisis-domain.md#domain-service).

### Ringkasan pemetaan

| Tanggung jawab | 9Router | 9FlowGo |
|---|---|---|
| Menjalankan permintaan | `src/sse/handlers/chat.js`, `open-sse/handlers/chatCore.js` | `application/gateway/chat_service.go` |
| Menilai galat dan menjeda akun | `open-sse/services/accountFallback.js` | `domain/routing/classifier.go`, `domain/connection` |
| Memilih akun | `src/sse/services/auth.js` | `domain/routing/selector.go` |
| Giliran combo | `open-sse/services/combo.js` | `domain/routing/planner.go` |
| Penerjemah | `open-sse/translator/` | `adapter/outbound/translator` |
| Pengirim per provider | `open-sse/executors/` | `adapter/outbound/upstream` |
| Database | `src/lib/db/` | `adapter/outbound/sqlite` |

## 5. Menjaga perilaku tetap sama

Membaca kode ternyata tidak cukup, karena perbedaan kecil mudah terlewat. Yang paling banyak menemukan masalah adalah membandingkan kedua program secara langsung:

```mermaid
flowchart LR
    T[Skrip penguji] -->|permintaan sama| A[9Router]
    T -->|permintaan sama| B[9FlowGo]
    A --> R[Provider tiruan yang merekam]
    B --> R
    A --> C{Bandingkan}
    B --> C
    R --> C
    C --> S[Status, isi jawaban, dan permintaan yang sampai ke provider]
```

- **Berdampingan.** Status, isi jawaban, dan permintaan yang diterima provider dibandingkan.
- **Data uji dari kode asal.** Untuk protokol yang rumit, masukan dan keluaran yang benar dihasilkan dengan menjalankan kode JavaScript aslinya, lalu dipakai sebagai acuan tes Go.
- **Format key dan backup dipertahankan.** Key lama tetap berlaku, dan berkas backup bisa dipulihkan di kedua aplikasi.
- **Dicoba lewat browser.** Sebagian masalah hanya muncul saat formulirnya benar-benar dipakai.

Perbedaan tetap dibuat bila perilaku lama kurang aman. Contohnya, mengganti kata sandi kini mengakhiri sesi lain, dan respons SAML hanya bisa dipakai sekali.

## 6. Hasil

Diukur pada komputer, permintaan, dan provider tiruan yang sama. Angkanya median tiga putaran:

| | 9Router | 9FlowGo |
|---|---:|---:|
| Mulai sampai menjawab | 335 ms | 17 ms |
| Memori saat diam | 144 MB | 48 MB |
| Memori setelah beban | 626 MB | 123 MB |
| Chat, 64 permintaan bersamaan | 619/detik | 2.671/detik |
| Total pemakaian dari 8.600 permintaan | **28 ms** | 33 ms |
| Unduhan pertama halaman Providers | **1,2 MB** | 1,5 MB |

Manfaatnya ada pada memori, waktu mulai, dan banyak permintaan bersamaan. Untuk satu orang yang mengirim satu permintaan setiap kali, kecepatannya hampir tidak terasa berbeda, karena sebagian besar waktu dihabiskan menunggu model. Dua baris terakhir menunjukkan bagian yang masih lebih baik di 9Router. Metode dan hasil lengkapnya ada di [benchmark](benchmark.md).

## 7. Pelajaran

- **Batas domain lebih penting daripada bahasanya.** Pemisahan aturan dari jaringan bisa juga dilakukan di JavaScript. Go membantu menegakkannya, karena impor yang melingkar antarpaket ditolak kompiler.
- **Perilaku yang tidak tertulis adalah biaya terbesar.** Menulis fitur sering lebih cepat daripada memastikan semua kasus pinggirnya sama.
- **Aturan yang terlalu ketat ikut diperbaiki.** Rancangan awal mewajibkan combo berisi minimal satu model. Pemakaian nyata menunjukkan sebaliknya, dan aturannya dilonggarkan.
- **Kode tidak otomatis lebih sedikit.** Server Go berisi sekitar 125 ribu baris tanpa tes dan dashboard. Angka ini tidak sebanding langsung dengan 197 ribu baris di atas, yang mencakup dashboard. Yang berubah adalah letak kerumitannya.

## 8. Yang belum selesai

- Versi macOS belum dirilis karena belum teruji di Mac.
- Sebagian provider yang memakai login akun belum dicoba dengan akun sungguhan.
- Pemeriksaan khusus provider yang tersisa di `application/gateway` bisa dipindahkan ke adapter atau katalog.
- `Settings` masih memuat pilihan dari banyak bagian dan layak dipecah.
