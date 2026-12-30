[README](../README.id.md) · [Analisis domain](analisis-domain.md) · **Arsitektur hexagonal** · [Refactoring ke Go](refactoring-golang.md)

# Arsitektur Hexagonal

9FlowGo memakai arsitektur hexagonal, atau *ports and adapters*. Aturan bisnis berada di tengah dan tidak mengenal HTTP, SQL, atau provider mana pun. Semua hubungan dengan dunia luar melewati antarmuka yang ditentukan dari dalam.

## 1. Alasan memilihnya

| Kebutuhan | Yang diberikan arsitektur ini |
|---|---|
| Puluhan provider dengan protokol berbeda | Setiap provider adalah adapter di balik satu port |
| Aturan pindah akun harus benar | Diuji tanpa jaringan, database, atau jam sungguhan |
| Satu inti, beberapa pintu masuk: API, dashboard, terminal | Semuanya memanggil layanan yang sama |
| Satu berkas program untuk beberapa sistem operasi | Perbedaan sistem berhenti di adapter |

## 2. Gambaran

```mermaid
flowchart LR
    subgraph Masuk[Adapter masuk]
        H1[HTTP /v1]
        H2[HTTP /api dan dashboard]
        H3[Terminal dan tray]
    end
    subgraph App[Application]
        UC[Use case]
        P((Port))
    end
    subgraph Dom[Domain]
        D[Aturan bisnis]
    end
    subgraph Keluar[Adapter keluar]
        DB[(SQLite)]
        UP[Provider AI]
        TR[Penerjemah format]
        OA[OAuth, OIDC, SAML]
        PL[Tunnel, pembaruan]
    end
    H1 --> UC
    H2 --> UC
    H3 --> UC
    UC --> D
    UC --> P
    DB -.memenuhi.-> P
    UP -.memenuhi.-> P
    TR -.memenuhi.-> P
    OA -.memenuhi.-> P
    PL -.memenuhi.-> P
```

Ketergantungan selalu mengarah ke dalam: `adapter → application → domain`.

## 3. Lapisan

| Lapisan | Isi | Baris kode |
|---|---|---:|
| `internal/domain` | Aturan bisnis, 12 paket | 3.143 |
| `internal/application` | Use case dan port | 23.088 |
| `internal/adapter/inbound` | HTTP, terminal, tray | 15.667 |
| `internal/adapter/outbound` | SQLite, provider, OAuth, tunnel, dan lainnya | 81.112 |
| `cmd/9flow-go` | Merakit semuanya | 2.057 |

Angka per Desember 2026, tanpa tes dan dashboard. Adapter keluar paling besar karena memuat katalog dan protokol setiap provider. Kerumitan yang berasal dari luar memang tertahan di tepi, dan domain tetap kecil.

```
internal/
├── domain/
│   ├── shared/       format, jenis kesalahan, jam
│   ├── catalog/      provider, model, node kustom
│   ├── connection/   akun, lock, backoff
│   ├── routing/      penilaian galat, pemilihan akun, giliran combo
│   ├── combo/        combo dan strateginya
│   ├── access/       API key, izin, batas
│   ├── usage/        token, harga, riwayat
│   └── …             auth, settings, proxypool, injection, arena
├── application/
│   ├── port/         antarmuka ke dunia luar
│   ├── gateway/      menjalankan permintaan AI
│   ├── management/   mengelola akun, combo, key, pemakaian
│   └── …             dashauth, oauthflow, tunnel, clitools, tokensaver, doctor
└── adapter/
    ├── inbound/      http, cli, tray
    └── outbound/     sqlite, upstream, translator, catalog, oauth, …
```

## 4. Port

Port ditulis di `application/port` menurut kebutuhan use case, bukan menurut kemampuan database atau provider.

```go
type ConnectionRepository interface {
	List(ctx context.Context) ([]*connection.Connection, error)
	ListByProvider(ctx context.Context, provider string) ([]*connection.Connection, error)
	Get(ctx context.Context, id string) (*connection.Connection, error)
	Save(ctx context.Context, c *connection.Connection) error
	Delete(ctx context.Context, id string) error
}

type UpstreamExecutor interface {
	Execute(ctx context.Context, call UpstreamCall) (*UpstreamResponse, error)
}
```

| Kelompok | Contoh |
|---|---|
| Penyimpanan | `ConnectionRepository`, `ComboRepository`, `APIKeyRepository`, `UsageRepository` |
| Provider | `UpstreamExecutor`, `Translator`, `StreamTranslator`, `ProviderCatalog` |
| Kredensial | `TokenRefresher`, `OAuthClient` |
| Kuota dan jaringan | `QuotaFetcher`, `ProxyTester`, `RelayDeployer` |

Jam juga diberikan dari luar (`shared.Clock`), sehingga jeda lima menit bisa diuji seketika.

Use case dipanggil langsung sebagai struct, tanpa antarmuka di sisi masuk. Implementasinya hanya satu, jadi antarmuka di sana menambah berkas tanpa menambah pilihan.

## 5. Perjalanan sebuah permintaan

```mermaid
sequenceDiagram
    participant K as Klien
    participant H as Adapter HTTP
    participant S as ChatService
    participant D as Domain
    participant P as Adapter keluar
    K->>H: POST /v1/chat/completions
    H->>S: Chat(perintah)
    S->>P: cari key dan akun
    S->>D: boleh? akun mana?
    D-->>S: akun A
    S->>P: terjemahkan, lalu kirim
    P-->>S: 429 dari provider
    S->>D: nilai kegagalan ini
    D-->>S: jeda akun A, coba yang lain
    S->>P: kirim dengan akun B
    P-->>S: jawaban
    S-->>H: hasil
    H-->>K: stream dalam format klien
```

Keputusan selalu datang dari domain. `ChatService` mengatur urutannya, dan adapter menjalankannya.

## 6. Merakit

Hanya `cmd/9flow-go/main.go` yang mengenal semua lapisan. Semua bagian dirangkai di sana dengan tangan, tanpa pustaka *dependency injection*:

```go
chat := gateway.NewChatService(gateway.Deps{
	Connections: conns,    // SQLite
	Translator:  tr,       // penerjemah format
	Executor:    exec,     // pengirim ke provider
	Clock:       clk,
	// …
}, planner)
```

Kompiler menolak bila ada yang tidak cocok, sehingga kesalahan perakitan ketahuan sebelum program berjalan.

## 7. Menambah provider

1. **Kompatibel dengan OpenAI atau Anthropic:** tambahkan satu entri di katalog. Tidak ada kode baru.
2. **Protokol khusus:** tulis executor di `adapter/outbound/upstream` dan daftarkan.
3. **Galat yang khas:** tambahkan satu `ErrorRule`.

Pada ketiga kasus itu `ChatService` umumnya tidak perlu diubah. Ini ukuran praktis bahwa batas antarlapisan bekerja.

## 8. Pengaruhnya pada pengujian

| Lapisan | Cara menguji |
|---|---|
| Domain | Fungsi biasa dengan waktu yang ditentukan |
| Application | Adapter diganti tiruan |
| Adapter | SQLite sementara dan provider tiruan; sebagian memakai data dari aplikasi asal |
| Seluruhnya | Server lengkap di memori, dipanggil lewat HTTP |

Terdapat 550 fungsi tes. Sebagian besar berada di adapter, karena di sanalah perbedaan antarprovider muncul.

## 9. Penyimpangan yang disadari

Arsitektur ini tidak diterapkan secara mutlak:

- **`application/gateway` memakai beberapa fungsi `translator` dan `upstream` secara langsung.** Menyiapkan permintaan membutuhkan aturan format dan provider yang ada di sana. Memindahkannya ke balik port akan menghasilkan port yang sangat lebar dan hanya punya satu implementasi.
- **`application/gateway` masih mengenal beberapa provider dengan namanya,** terutama Claude, yang aturan cache dan berpikirnya memengaruhi urutan penyiapan permintaan.
- **Beberapa handler HTTP mengenal adapter keluar tertentu,** misalnya Terminal dan login lewat situs provider. Fiturnya hanya meneruskan data tanpa aturan bisnis, jadi lapisan perantara tidak menambah apa pun.
- **Port memuat tipe dari `net/http`,** karena hampir semua provider dihubungi lewat HTTP.
- **Domain memakai satu pustaka luar,** `golang.org/x/crypto/bcrypt`, untuk hash kata sandi.

Harganya nyata: perubahan pada fungsi `translator` tersebut bisa mengenai `gateway`. Selama jumlahnya sedikit, itu lebih murah daripada abstraksi yang tidak dipakai.
