# Gym & Nutrition Tracker — Backend (Go)

REST API personal untuk aplikasi mobile **Gym & Nutrition Tracker**, di-deploy di
Ubuntu VPS di belakang Nginx + MySQL 8.0. Status pengerjaan bertahap:

- [x] **Bagian 1** — Struktur proyek, `schema.sql`, `.env.example`, Nginx + systemd
- [x] **Bagian 2** — `main.go`, `auth_handler.go`, `session_middleware.go`, `sync_handler.go`, `gemini_service.go` (+ config/model/repository/service/nutrition handler pendukung)
- [ ] **Bagian 3** — Skrip deploy VPS / panduan rilis *(menyusul bila diminta)*

## Keputusan stack (Bagian 1)

| Aspek | Pilihan |
|---|---|
| Bahasa & router | Go 1.22+, `net/http` stdlib `ServeMux` (metode + pola path Go 1.22) — tanpa framework |
| Database | MySQL 8.0.16+ via `github.com/go-sql-driver/mysql` + `database/sql` (pool `sql.DB`) |
| Auth Google | `google.golang.org/api/idtoken` — `idtoken.Validate(ctx, token, GOOGLE_CLIENT_ID)` |
| Whitelist | Email hasil validasi harus **persis sama** dengan `ALLOWED_EMAIL`, selain itu `403` |
| Session | Token acak 32-byte hex; di DB disimpan **hash SHA-256**-nya (`user_sessions.token_hash`); sliding 7 hari |
| AI foto | Gemini Developer API free tier via REST `net/http`, model `gemini-3.8-flash` |
| Batas foto | 2 MB (`http.MaxBytesReader` di Go **dan** `client_max_body_size 2m` di Nginx) |
| Rate limit AI | In-memory **20 request/hari** per sesi di Go + zona `gymrat_gemini` di Nginx |
| Reverse proxy | Nginx (TLS via Certbot), app hanya bind `127.0.0.1:8080` |

## Struktur folder (Clean Architecture)

```
be-gymrat/
├── .env.example                 # semua variabel environment (tanpa nilai asli)
├── .gitignore
├── Makefile                     # build / run / tidy / vet / migrate-up
├── README.md
├── go.mod                       # module gymrat (go 1.22); go.sum dibuat `go mod tidy`
├── schema.sql                   # skema lengkap — untuk `mysql ... < schema.sql` sekali pasang di VPS
├── cmd/
│   └── server/                  # main.go: wiring + routing + graceful shutdown
├── internal/
│   ├── config/                  # config.go: parsing .env/environment + validasi secret wajib
│   ├── handler/                 # auth_handler.go, sync_handler.go, nutrition_handler.go, response.go
│   ├── middleware/              # session_middleware.go (sliding 7 hari), rate_limit.go (20/hari), logging.go
│   ├── model/                   # model.go (entitas+DTO), session.go (hash token), id.go (UUID)
│   ├── repository/mysql/        # db.go, user_repository.go, sync_repository.go, nutrition_repository.go
│   └── service/                 # auth_service.go (Google ID token), gemini_service.go (REST Gemini)
├── migrations/
│   └── 001_init.sql             # sama persis dengan schema.sql (titik awal migrasi berurutan)
├── deploy/
│   ├── nginx/
│   │   ├── 00-rate-limit.conf   # WAJIB di http{}: limit_req_zone + limit_conn_zone
│   │   └── gymrat.conf          # server block 80->443, proxy, 2 MB, timeout, header keamanan
│   └── systemd/
│       └── gymrat.service       # unit systemd + hardening
└── scripts/                     # (kosong — skrip deploy menyusul)
```

## Skema database (`schema.sql`)

Tabel: `users`, `user_sessions`, `splits`, `workout_days`, `exercises`,
`workout_sessions`, `set_logs`, `food_presets`, `nutrition_logs`.

Konvensi sync di semua tabel data:

- `id` UUID teks `CHAR(36)` dibuat client (SQLite HP), dinormalkan lowercase oleh aplikasi Go — kunci UPSERT.
- `updated_at` `DATETIME(6)` UTC dari client; push hanya menang bila `>=` milik server (Last-Writer-Wins).
- `deleted_at` = tombstone soft-delete agar pull bisa memberi tahu HP untuk ikut menghapus.
- `meta JSON` menampung field aplikasi yang belum dimodelkan kolom.
- Index `updated_at` di tiap tabel untuk `GET /api/sync/pull?since=...`.
- MySQL tidak punya partial unique index: keunikan baris aktif ditegakkan generated column `active_*` (NULL bila sudah terhapus) + `UNIQUE KEY`.

Detail lengkap + alasan tiap keputusan ada sebagai komentar di dalam `schema.sql`.

## Kontrak API (diimplementasikan di Bagian 2)

| Method | Endpoint | Auth | Keterangan |
|---|---|---|---|
| POST | `/api/auth/google` | — | Body `{"id_token":"..."}` → `{"session_token":"...","expires_at":"..."}`; email di luar whitelist → `403` |
| POST | `/api/sync/push` | Bearer | Batch UPSERT `splits, workout_days, exercises, workout_sessions, set_logs, food_presets, nutrition_logs` |
| GET | `/api/sync/pull?since=<ISO8601>` | Bearer | Semua baris dengan `updated_at > since` (termasuk tombstone) |
| POST | `/api/nutrition/analyze-photo` | Bearer | `multipart/form-data` field `image` ≤2 MB → Gemini JSON → simpan `nutrition_logs` → kembalikan JSON |
| GET | `/health` | — | Health-check untuk Nginx/systemd |

Setiap respons sukses dari endpoint ber-auth disertai header `X-Session-Extended: true`
karena sesi baru saja diperpanjang 7 hari oleh middleware.

## Persiapan VPS (ringkasan Bagian 1)

```bash
# 1. MySQL + database/user (sekali ini login sebagai root)
sudo mysql -u root -p
# Di prompt mysql>, jalankan:
#   CREATE DATABASE gymrat CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_ai_ci;
#   CREATE USER 'gymrat'@'127.0.0.1' IDENTIFIED BY 'password-kuat';
#   GRANT ALL PRIVILEGES ON gymrat.* TO 'gymrat'@'127.0.0.1';
#   FLUSH PRIVILEGES;
# Lalu terapkan skema (password diminta interaktif):
mysql -h127.0.0.1 -ugymrat -p gymrat < schema.sql

# 2. Environment aplikasi
cp .env.example .env && chmod 600 .env   # isi GOOGLE_CLIENT_ID, ALLOWED_EMAIL, GEMINI_API_KEY

# 3. Nginx (rate-limit di http{} lalu server block)
sudo cp deploy/nginx/00-rate-limit.conf /etc/nginx/conf.d/00-gymrat-rate-limit.conf
sudo cp deploy/nginx/gymrat.conf /etc/nginx/sites-available/gymrat
sudo ln -s /etc/nginx/sites-available/gymrat /etc/nginx/sites-enabled/
sudo nginx -t && sudo systemctl reload nginx
sudo certbot --nginx -d gym.example.com   # ganti dengan domain asli
```

> Mengganti `gym.example.com`: sesuaikan `server_name` + path sertifikat di
> `deploy/nginx/gymrat.conf` dengan domain VPS kamu, lalu `nginx -t`.

## Menjalankan lokal / build (Bagian 2)

```bash
go mod tidy   # generate go.sum + dependensi indirect (mysql driver, google api)
cp .env.example .env   # isi MYSQL_DSN, GOOGLE_CLIENT_ID, ALLOWED_EMAIL, GEMINI_API_KEY
make migrate-up        # terapkan schema.sql ke MySQL (password diminta interaktif)
make run               # development lokal (development membaca .env di folder ini)
make build             # binary statis production di bin/gymrat-server
```

Di VPS, binary yang sama dijalankan systemd (`deploy/systemd/gymrat.service`)
dengan `EnvironmentFile=/opt/gymrat/.env`; skema diterapkan sekali dengan
`schema.sql` seperti pada bagian Persiapan VPS di atas.
