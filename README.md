# Gym & Nutrition Tracker — Backend (Go)

REST API multi-user untuk aplikasi mobile **Gym & Nutrition Tracker**, di-deploy di
Ubuntu VPS di belakang Nginx + MySQL 8.0. Status pengerjaan bertahap:

- [x] **Bagian 1** — Struktur proyek, `schema.sql`, `.env.example`, Nginx + systemd
- [x] **Bagian 2** — `main.go`, `auth_handler.go`, `session_middleware.go`, `sync_handler.go`, `gemini_service.go` (+ config/model/repository/service/nutrition handler pendukung)
- [x] **Bagian 3** — Skrip deploy VPS: `bootstrap-vps.sh`, `deploy.sh`, `rollback.sh`, `backup-db.sh`

## Keputusan stack (Bagian 1)

| Aspek | Pilihan |
|---|---|
| Bahasa & router | Go 1.22+, `net/http` stdlib `ServeMux` (metode + pola path Go 1.22) — tanpa framework |
| Database | MySQL 8.0.16+ via `github.com/go-sql-driver/mysql` + `database/sql` (pool `sql.DB`) |
| Auth Google | `google.golang.org/api/idtoken` — `idtoken.Validate(ctx, token, GOOGLE_CLIENT_ID)` |
| Pendaftaran | Google ID token dengan email terverifikasi; akun dibuat otomatis saat login pertama |
| Session | Token acak 32-byte hex; di DB disimpan **hash SHA-256**-nya (`user_sessions.token_hash`); sliding 7 hari |
| Kepemilikan data | Semua tabel sync dan hasil analisis foto dibatasi ke `user_id` dari sesi login |
| AI foto | Gemini Developer API free tier via REST `net/http`, model `gemini-3.8-flash` |
| Batas foto | 2 MB (`http.MaxBytesReader` di Go **dan** `client_max_body_size 2m` di Nginx) |
| Rate limit AI | In-memory **20 request/hari** per sesi di Go + zona `gymrat_gemini` di Nginx |
| Reverse proxy | Nginx (TLS via Certbot), app hanya bind `127.0.0.1:8080` |

## Struktur folder (Clean Architecture)

```
be-gymrat/
├── .env.example                 # semua variabel environment aplikasi + deploy
├── .gitignore
├── Makefile                     # build / run / tidy / vet / migrate-up
├── README.md
├── go.mod                       # module gymrat (go 1.22); go.sum dibuat `go mod tidy`
├── schema.sql                   # skema dasar — migration 002 menambah ownership per user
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
│   ├── 001_init.sql             # skema dasar
│   └── 002_user_data_ownership.sql # backfill data lama + isolasi data per user
├── deploy/
│   ├── nginx/
│   │   ├── 00-rate-limit.conf   # WAJIB di http{}: limit_req_zone + limit_conn_zone
│   │   ├── gymrat.conf          # server block HTTPS production (deploy.sh mengganti domain placeholder)
│   │   └── gymrat-http.conf     # server block HTTP-only untuk mode SKIP_TLS=1
│   └── systemd/
│       └── gymrat.service       # unit systemd + hardening
└── scripts/
    ├── bootstrap-vps.sh         # sekali di VPS baru: deps, Go, MySQL, firewall, TLS
    ├── deploy.sh                # update rutin: build, migrate, pasang, restart, rollback bila gagal
    ├── rollback.sh              # rollback binary manual ke backup terakhir
    └── backup-db.sh             # mysqldump terkompresi + retensi (untuk cron harian)
```

## Skema database (`schema.sql`)

Tabel: `users`, `user_sessions`, `splits`, `workout_days`, `exercises`,
`workout_sessions`, `set_logs`, `food_presets`, `nutrition_logs`.

Migration `002_user_data_ownership.sql` menambahkan `user_id` ke seluruh tabel
data, membatasi relasi antarbaris ke akun yang sama, dan mengaitkan data lama
dengan akun Google yang paling baru login (akun yang sebelumnya diizinkan).
Ambil backup database sebelum deploy migration ini. Skrip deploy menerapkan
migrasi satu kali melalui tabel `schema_migrations`.
`ALLOWED_EMAIL` tidak lagi dibaca; jika masih ada di `.env` lama, boleh dihapus
setelah migration selesai.
Pada deploy pertama yang menjalankan migrasi ini, layanan dihentikan sementara.
Jika pemeriksaan pasca-deploy gagal, deploy tidak akan mengaktifkan binary lama
karena binary tersebut belum memisahkan data per user.

Konvensi sync di semua tabel data:

- `id` UUID teks `CHAR(36)` dibuat client (SQLite HP), dinormalkan lowercase oleh aplikasi Go — kunci UPSERT.
- `user_id` diisi backend dari sesi login (tidak dipercaya dari payload client); push, pull, dan relasi foreign key dibatasi ke user yang sama.
- `updated_at` `DATETIME(6)` UTC dari client; push hanya menang bila `>=` milik server (Last-Writer-Wins).
- `deleted_at` = tombstone soft-delete agar pull bisa memberi tahu HP untuk ikut menghapus.
- `meta JSON` menampung field aplikasi yang belum dimodelkan kolom.
- Index `updated_at` di tiap tabel untuk `GET /api/sync/pull?since=...`.
- MySQL tidak punya partial unique index: keunikan baris aktif ditegakkan generated column `active_*` (NULL bila sudah terhapus) + `UNIQUE KEY`.

Detail lengkap + alasan tiap keputusan ada sebagai komentar di dalam `schema.sql`.

## Kontrak API (diimplementasikan di Bagian 2)

| Method | Endpoint | Auth | Keterangan |
|---|---|---|---|
| POST | `/api/auth/google` | — | Body `{"id_token":"..."}` → `{"session_token":"...","expires_at":"...","user":{"id":"...","email":"...","name":"...","picture_url":"..."}}`; akun Google dengan email terverifikasi dibuat otomatis |
| POST | `/api/sync/push` | Bearer | Batch UPSERT `splits, workout_days, exercises, workout_sessions, set_logs, food_presets, nutrition_logs` |
| GET | `/api/sync/pull?since=<ISO8601>` | Bearer | Semua baris dengan `updated_at > since` (termasuk tombstone) |
| POST | `/api/nutrition/analyze-photo` | Bearer | `multipart/form-data` field `image` ≤2 MB → Gemini JSON → simpan `nutrition_logs` → kembalikan JSON |
| GET | `/health` | — | Health-check untuk Nginx/systemd |

Setiap respons sukses dari endpoint ber-auth disertai header `X-Session-Extended: true`
karena sesi baru saja diperpanjang 7 hari oleh middleware.

## Deploy VPS dengan skrip (Bagian 3)

Alurnya dua tahap: **bootstrap sekali** menyiapkan fondasi VPS, **deploy**
berulang hanya mengganti binary. Keduanya dijalankan sebagai root *di VPS*,
dari salinan source repo (script menyalinnya sendiri ke `/opt/gymrat` bila
dijalankan dari folder lain; `.env` di server tidak pernah ditimpa).

| Skrip | Kapan | Isi |
|---|---|---|
| `scripts/bootstrap-vps.sh` | Sekali di VPS baru | Install nginx/MySQL/certbot/ufw + Go ≥1.22 (tarball resmi terverifikasi SHA-256), user `gymrat`, database+user MySQL (bind localhost), firewall SSH+Nginx saja, sertifikat Let's Encrypt, server block HTTPS |
| `scripts/deploy.sh` | Setiap update kode | `go vet` + build binary sementara → migrate `schema.sql` dan migrasi belum tercatat → pasang systemd+Nginx (`nginx -t`) → backup binary lama → ganti atomik (`mv`) → restart → health-check; gagal = rollback otomatis |
| `scripts/rollback.sh` | Rollback manual | Pasang binary backup terbaru (atau path tertentu), restart, health-check |
| `scripts/backup-db.sh` | Harian via cron | `mysqldump` gzip terverifikasi ke `backups/db/` (600), retensi 7 hari |

```bash
# Pertama kali (DNS domain harus sudah menunjuk ke VPS):
sudo DEPLOY_DOMAIN=gym.example.com CERTBOT_EMAIL=email-kamu@domain.com bash scripts/bootstrap-vps.sh
nano /opt/gymrat/.env   # isi GOOGLE_CLIENT_ID, GEMINI_API_KEY (DB password sudah terisi bootstrap)
sudo bash scripts/deploy.sh
curl https://gym.example.com/health

# Tanpa domain/TLS dulu (uji awal dari IP):
sudo SKIP_TLS=1 bash scripts/bootstrap-vps.sh
sudo SKIP_TLS=1 bash scripts/deploy.sh

# Update berikutnya: perbarui source di VPS (git pull / upload), lalu:
sudo bash scripts/deploy.sh

# Rollback & backup:
sudo bash scripts/rollback.sh
sudo bash scripts/backup-db.sh
echo '0 2 * * * root /opt/gymrat/scripts/backup-db.sh >> /var/log/gymrat-backup.log 2>&1' \
  | sudo tee /etc/cron.d/gymrat-backup
```

Keamanan bawaan skrip: `.env` selalu `chmod 600` milik user `gymrat`; password
MySQL tidak pernah ditulis di baris perintah/log (prompt `read -s` atau acak
yang hanya disimpan di `MYSQL_DSN`); binary lama selalu dibackup bertimestamp
sebelum diganti; `nginx -t` wajib lulus sebelum binary baru dipasang.

## Persiapan VPS manual (fallback tanpa skrip)

```bash
# 1. MySQL + database/user (sekali ini login sebagai root)
sudo mysql -u root -p
# Di prompt mysql>, jalankan:
#   CREATE DATABASE gymrat CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_ai_ci;
#   CREATE USER 'gymrat'@'127.0.0.1' IDENTIFIED BY 'password-kuat';
#   GRANT ALL PRIVILEGES ON gymrat.* TO 'gymrat'@'127.0.0.1';
#   FLUSH PRIVILEGES;
# Terapkan skema dasar dan migrasi ownership (password diminta interaktif):
mysql -h127.0.0.1 -ugymrat -p gymrat < schema.sql
mysql -h127.0.0.1 -ugymrat -p gymrat < migrations/002_user_data_ownership.sql

# 2. Environment aplikasi
cp .env.example .env && chmod 600 .env   # isi GOOGLE_CLIENT_ID, GEMINI_API_KEY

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
cp .env.example .env   # isi MYSQL_DSN, GOOGLE_CLIENT_ID, GEMINI_API_KEY
make migrate-up        # terapkan schema.sql + migrasi ownership (password diminta interaktif)
make run               # development lokal (development membaca .env di folder ini)
make build             # binary statis production di bin/gymrat-server
```

Di VPS, `scripts/deploy.sh` membangun binary yang sama langsung di server,
memasangnya di `/opt/gymrat/bin/gymrat-server`, dan menjalankannya lewat
systemd (`deploy/systemd/gymrat.service`) dengan
`EnvironmentFile=/opt/gymrat/.env`. Cara manual tanpa skrip ada di bagian
Persiapan VPS manual di atas.
