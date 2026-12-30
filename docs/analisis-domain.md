[README](../README.id.md) · **Analisis domain** · [Arsitektur hexagonal](arsitektur-hexagonal.md) · [Refactoring ke Go](refactoring-golang.md)

# Analisis Domain-Driven Design

Dokumen ini menguraikan domain 9FlowGo: masalah yang diselesaikan, istilah yang dipakai, batas antarbagiannya, dan aturan yang harus selalu benar. Hasilnya menjadi dasar [arsitektur](arsitektur-hexagonal.md) dan [penulisan ulang ke Go](refactoring-golang.md).

## 1. Masalah yang diselesaikan

Alat koding dan aplikasi AI masing-masing meminta provider, format, dan API key sendiri. Akibatnya:

- Mengganti provider berarti mengatur ulang setiap alat.
- Saat satu akun mencapai batasnya, pekerjaan berhenti walaupun akun lain masih tersedia.
- Alat yang hanya mengenal satu format tidak bisa memakai provider dengan format lain.
- Pemakaian dan biaya tersebar di banyak tempat.

9FlowGo berdiri di tengah. Klien mengenal satu alamat dan satu key. Pemilihan provider, akun, format, dan cadangan menjadi urusan gateway.

## 2. Subdomain

| Subdomain | Jenis | Alasan |
|---|---|---|
| Routing dan ketahanan: pemilihan akun, combo, jeda, perpindahan saat gagal | **Core** | Pembeda utama. Kesalahan di sini langsung terasa oleh pengguna |
| Penerjemahan format | **Core** | Membuat semua klien bisa memakai semua provider |
| Katalog provider dan model | Supporting | Datanya banyak, aturannya sederhana |
| Kredensial: akun, OAuth, pembaruan token | Supporting | Diperlukan, tetapi polanya umum |
| Akses: API key lokal, izin model, batas pemakaian | Supporting | Membuat gateway bisa dipakai bersama |
| Pemakaian dan biaya | Supporting | Mencatat, tidak memutuskan |
| Login dashboard, tunnel, pembaruan program, tray | Generic | Masalah umum dengan pola yang sudah mapan |

Pembagian ini menentukan tempat usaha dicurahkan. Aturan di *core* ditulis sebagai kode domain yang bisa diuji tanpa jaringan dan database. Bagian *generic* memakai pustaka yang sudah ada bila tersedia.

## 3. Bahasa bersama

Istilah berikut dipakai dengan arti yang sama di kode, dashboard, dan dokumentasi.

| Istilah | Arti | Di kode |
|---|---|---|
| Provider | Layanan AI beserta cara menghubunginya | `catalog.Provider` |
| Model reference | Penunjuk model konkret, `provider/model` | `catalog.ModelRef` |
| Provider node | Endpoint kustom milik pengguna dengan prefix sendiri | `catalog.ProviderNode` |
| Connection | Satu akun atau API key pada satu provider | `connection.Connection` |
| Cooldown, lock | Masa sebuah akun tidak dipakai, untuk satu model atau semuanya | `Connection.Locks` |
| Backoff level | Tingkat jeda yang membesar bila batas tercapai berulang kali | `Connection.BackoffLevel` |
| Combo | Beberapa model di balik satu nama | `combo.Combo` |
| Combo strategy | Cara memakai anggota combo: `fallback`, `round-robin`, `fastest`, `smart`, `fusion` | `routing.ComboStrategy` |
| Account strategy | Cara memilih akun: `fill-first` atau `round-robin` | `routing.AccountStrategy` |
| Credential error | Kegagalan karena akunnya; akun lain layak dicoba | `FallbackDecision.ShouldFallback` |
| Request error | Kegagalan karena permintaannya; akun tetap sehat | `FallbackDecision.RequestScoped` |
| Format | Dialek API: OpenAI, Responses, Claude, Gemini, dan lainnya | `shared.Format` |

Dua istilah kegagalan itu yang paling berpengaruh. Tanpa pembedaan ini, permintaan yang salah akan ikut menjeda akun yang sebenarnya sehat.

## 4. Bounded context

```mermaid
flowchart LR
    subgraph Core
        GW[Routing]
        TR[Penerjemahan]
    end
    subgraph Supporting
        CAT[Katalog]
        CRED[Kredensial]
        ACC[Akses]
        USE[Pemakaian]
    end
    subgraph Generic
        IAM[Login dashboard]
        PLAT[Integrasi platform]
    end
    ACC -->|boleh memakai model ini?| GW
    GW -->|minta akun yang sehat| CRED
    GW -->|baca definisi provider| CAT
    GW -->|ubah format| TR
    GW -->|catat hasil| USE
    IAM -.->|menjaga pengelolaan| CRED
```

| Context | Tanggung jawab | Paket |
|---|---|---|
| Routing | Memecah combo, memilih akun, menilai kegagalan, menentukan jeda | `domain/routing`, `domain/combo`, `application/gateway` |
| Penerjemahan | Mengubah permintaan, jawaban, dan stream antarformat | `adapter/outbound/translator` di balik port `Translator` |
| Katalog | Daftar provider, model, alias, dan node kustom | `domain/catalog`, `adapter/outbound/catalog` |
| Kredensial | Siklus hidup akun dan token | `domain/connection`, `application/oauthflow` |
| Akses | Memeriksa key, izin model, dan batasnya | `domain/access` |
| Pemakaian | Token, biaya, dan riwayat | `domain/usage` |
| Login dashboard | Kata sandi, OIDC, SAML, sesi | `domain/auth`, `application/dashauth` |

Hubungan antarcontext:

- **Shared kernel.** `domain/shared` hanya berisi format, jenis kesalahan, dan jam. Isinya sengaja sedikit, karena perubahan di sana mengenai semua context.
- **Anti-corruption layer.** Setiap provider punya skema JSON dan keanehannya sendiri. Penerjemah dan executor menahannya di luar, sehingga aturan routing tidak mengenal nama field milik provider mana pun.
- **Conformist.** Routing menerima definisi katalog apa adanya dan tidak mengubahnya.

## 5. Model taktis

### Aggregate

| Aggregate | Yang dijaga |
|---|---|
| `Connection` | Milik tepat satu provider. Lock seluruh akun mengalahkan lock per model. Tingkat backoff antara 0 dan 15. Keberhasilan menghapus lock model itu, dan status galat baru hilang setelah tidak ada lock yang tersisa |
| `Combo` | Nama tidak kosong dan tidak mengandung `/`, supaya tidak tertukar dengan model reference. Strategi harus dikenal |
| `APIKey` | Key yang nonaktif atau kedaluwarsa ditolak. Key terbatas hanya menerima combo dan model yang didaftarkan |
| `Pool` | Alamat proxy sah, dan kredensialnya disamarkan saat ditampilkan |
| `ProviderNode` | Prefix, format, dan alamat sah |

Perubahan pada aggregate hanya lewat metodenya. Contohnya `Connection`:

```go
// CoolDown mengunci akun untuk satu model, atau seluruh akun bila model kosong.
func (c *Connection) CoolDown(model string, until time.Time, newBackoffLevel, status int, reason string, now time.Time)

// MarkSuccess menghapus lock milik model yang baru saja berhasil.
func (c *Connection) MarkSuccess(model string, now time.Time) bool

// IsLockedFor menjawab apakah akun tidak boleh melayani model ini sekarang.
func (c *Connection) IsLockedFor(model string, now time.Time) bool
```

Waktu selalu diberikan sebagai argumen. Aturan yang bergantung pada waktu jadi bisa diuji tanpa menunggu.

### Value object

- `ModelRef{Provider, Model}` dibandingkan menurut isinya.
- `TokenUsage` memisahkan token masuk, keluar, dan cache, karena harganya berbeda.
- `Limit` menghitung sendiri awal dan akhir periodenya.
- `FallbackDecision` adalah hasil penilaian sebuah kegagalan. Isinya keputusan, bukan tindakan.

### Domain service

| Service | Tugas |
|---|---|
| `ErrorClassifier` | Menilai kegagalan menurut daftar `ErrorRule` |
| `AccountSelector` | Memilih akun yang sehat menurut strategi |
| `ComboPlanner` | Mengurutkan anggota combo dan menyimpan giliran |

`ErrorClassifier` bekerja dari aturan berupa data, dibaca dari atas ke bawah:

```go
type ErrorRule struct {
	Provider    string        // kosong berarti semua provider
	Text        string        // potongan pesan galat
	Status      int           // atau kode HTTP
	Cooldown    time.Duration
	Backoff     bool          // jeda yang membesar, bukan jeda tetap
	ModelScoped bool
}
```

Menambah perilaku untuk provider baru cukup dengan menambah satu baris aturan.

## 6. Satu permintaan dalam bahasa domain

```mermaid
flowchart TD
    A[Permintaan datang] --> B{Key sah dan boleh memakai model ini?}
    B -->|tidak| X[Tolak]
    B -->|ya| C{Combo?}
    C -->|ya| D[ComboPlanner mengurutkan anggota]
    C -->|tidak| E[AccountSelector memilih akun]
    D --> E
    E -->|tidak ada akun yang sehat| Y["Anggota berikutnya, atau galat dengan waktu coba lagi"]
    E --> F[Terjemahkan dan kirim]
    F -->|berhasil| G[MarkSuccess, catat pemakaian]
    F -->|gagal| H[ErrorClassifier menilai]
    H -->|salah permintaannya| Z["Kembalikan galat, combo boleh lanjut"]
    H -->|salah akunnya| I[CoolDown akun ini]
    I --> E
```

Batas pentingnya: perpindahan akun hanya mungkin sebelum potongan jawaban pertama dikirim ke klien. Setelah itu, jawaban dari akun lain tidak bisa disambungkan dengan benar.

## 7. Keputusan dan batasannya

- **Combo tidak wajib berisi, dan boleh menyebut dirinya.** Aturan awalnya lebih ketat. Dalam pemakaian nyata, combo dibuat dulu lalu diisi, dan combo boleh memuat combo lain. Pencegahan putaran karena itu dilakukan saat permintaan dijalankan.
- **Tidak ada domain event.** Semula `RequestCompleted` direncanakan sebagai event. Penerimanya ternyata hanya satu, yaitu pencatat pemakaian, sehingga panggilan langsung lebih sederhana dan mudah dilacak.
- **Beberapa tipe domain memuat tag JSON.** `Settings` dan `Limit`, misalnya, disimpan dan dikirim dalam bentuk yang sama. Pemisahan penuh akan menambah tipe kembar tanpa aturan baru. Ini kompromi, bukan bentuk DDD yang murni.
- **`Settings` berukuran besar.** Isinya pilihan dari banyak context dalam satu baris, mengikuti bentuk yang dibutuhkan dashboard. Bila terus tumbuh, bagian inilah yang pertama perlu dipecah.
