#!/usr/bin/env bash
# ============================================================================
# Gym & Nutrition Tracker - deploy/update aplikasi di VPS yang sudah
# di-bootstrap (scripts/bootstrap-vps.sh). Jalankan sebagai root:
#
#   sudo bash scripts/deploy.sh
#   sudo SKIP_TLS=1 bash scripts/deploy.sh        # mode HTTP-only (uji awal)
#
# Alur (semua tahap kritis bersifat atomik / bisa diulang):
#   1. Salin source terbaru ke /opt/gymrat (bila dijalankan dari folder lain)
#   2. go vet + build binary baru ke file sementara  (server lama belum mati)
#   3. Terapkan schema.sql dan migrasi database yang belum tercatat
#   4. Pasang unit systemd + konfigurasi Nginx, uji nginx -t
#   5. Backup binary lama ke backups/, lalu ganti binary secara atomik (mv)
#   6. Restart service dan tunggu GET /health di 127.0.0.1:8080
#   7. Bila health-check gagal: otomatis rollback ke binary backup,
#      restart, dan keluar dengan status error.
#
# Deploy ini TIDAK membuat database/user MySQL dan TIDAK mengambil
# sertifikat TLS; itu tugas bootstrap-vps.sh. Untuk TLS, sertifikat
# /etc/letsencrypt/live/$DEPLOY_DOMAIN harus sudah ada.
# ============================================================================
set -euo pipefail

APP_DIR="${APP_DIR:-/opt/gymrat}"
APP_USER="${APP_USER:-gymrat}"
SKIP_TLS="${SKIP_TLS:-0}"
REPO_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)"
ENV_FILE="$APP_DIR/.env"
BACKUP_FILE=""
MIGRATION_APPLIED_THIS_DEPLOY=0

log()  { printf '\n==> %s\n' "$*"; }
warn() { printf 'WARNING: %s\n' "$*" >&2; }
die()  { printf 'ERROR: %s\n' "$*" >&2; exit 1; }

get_env_value() {
    local file="$1" key="$2"
    [ -f "$file" ] || return 0
    awk -F= -v k="$key" '$1==k{val=substr($0,length(k)+2)} END{print val}' "$file"
}

password_from_dsn() {
    local rest="${1#*:}"
    printf '%s' "${rest%%@tcp*}"
}

require_root() {
    [ "$(id -u)" -eq 0 ] || die "Jalankan dengan sudo: sudo bash scripts/deploy.sh"
}

require_command() {
    command -v "$1" >/dev/null 2>&1 || die "Perintah wajib tidak ditemukan: $1. Jalankan dulu scripts/bootstrap-vps.sh."
}

sync_source_to_app_dir() {
    mkdir -p "$APP_DIR"
    if [ "$REPO_DIR" != "$APP_DIR" ]; then
        log "Menyalin source $REPO_DIR -> $APP_DIR (file .env di server tidak ditimpa)"
        require_command rsync
        rsync -a --exclude='.git/' --exclude='.env' --exclude='bin/' --exclude='backups/' "$REPO_DIR"/ "$APP_DIR"/
    fi
}

prepare_env_file() {
    if [ ! -f "$ENV_FILE" ]; then
        warn "$ENV_FILE belum ada. Dibuat dari .env.example (chmod 600)."
        cp "$APP_DIR/.env.example" "$ENV_FILE"
        chmod 0600 "$ENV_FILE"
        chown "$APP_USER:$APP_USER" "$ENV_FILE" 2>/dev/null || true
        die "Isi dulu rahasia di $ENV_FILE (MYSQL_DSN, GOOGLE_CLIENT_ID, GEMINI_API_KEY), lalu jalankan deploy lagi."
    fi
    chmod 0600 "$ENV_FILE"
    chown "$APP_USER:$APP_USER" "$ENV_FILE" 2>/dev/null || true
}

check_env_complete() {
    local key value missing=""
    for key in MYSQL_DSN GOOGLE_CLIENT_ID GEMINI_API_KEY; do
        value="$(get_env_value "$ENV_FILE" "$key")"
        case "$value" in
            ""|*ganti*|email-kamu@gmail.com)
                missing="${missing} ${key}";;
        esac
    done
    [ -z "$missing" ] || die "Variabel wajib .env masih kosong/placeholder:${missing}. Isi $ENV_FILE lalu deploy lagi."
}

build_binary() {
    log "go vet + build binary baru"
    mkdir -p "$APP_DIR/bin" "$APP_DIR/backups"
    TMP_BINARY="$(mktemp "$APP_DIR/bin/.gymrat-server.new.XXXXXX")"
    trap 'rm -f "${TMP_BINARY:-}"' EXIT
    (cd "$APP_DIR" && go vet ./...)
    (cd "$APP_DIR" && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o "$TMP_BINARY" ./cmd/server)
    chmod 0755 "$TMP_BINARY"
}

resolve_migrate_password() {
    if [ -n "${MYSQL_PWD:-}" ]; then
        MIGRATE_PASSWORD="$MYSQL_PWD"
        return 0
    fi
    local pass
    pass="$(password_from_dsn "$(get_env_value "$ENV_FILE" MYSQL_DSN)")"
    case "$pass" in ""|ganti-*) pass="" ;; esac
    if [ -n "$pass" ]; then
        MIGRATE_PASSWORD="$pass"
        return 0
    fi
    [ -t 0 ] || die "Password MySQL tidak bisa dibaca dari MYSQL_DSN dan stdin bukan terminal. Atur MYSQL_PWD atau perbaiki MYSQL_DSN di .env."
    read -r -s -p "Password MySQL user gymrat untuk migrasi: " MIGRATE_PASSWORD || true
    printf '\n'
    [ -n "$MIGRATE_PASSWORD" ] || die "Password migrasi kosong."
}

migrate_database() {
    resolve_migrate_password
    local host port user db
    host="$(get_env_value "$ENV_FILE" MYSQL_HOST)"; host="${host:-127.0.0.1}"
    port="$(get_env_value "$ENV_FILE" MYSQL_PORT)"; port="${port:-3306}"
    user="$(get_env_value "$ENV_FILE" MYSQL_USER)"; user="${user:-gymrat}"
    db="$(get_env_value "$ENV_FILE" MYSQL_DB)";     db="${db:-gymrat}"
    log "Terapkan schema.sql ke MySQL ($db di $host:$port)"
    MYSQL_PWD="$MIGRATE_PASSWORD" mysql -h "$host" -P "$port" -u "$user" "$db" < "$APP_DIR/schema.sql"
    local applied
    applied="$(MYSQL_PWD="$MIGRATE_PASSWORD" mysql -N -B -h "$host" -P "$port" -u "$user" "$db" \
        -e "SELECT COUNT(*) FROM schema_migrations WHERE version = '002_user_data_ownership'")"
    if [ "$applied" != "1" ]; then
        if systemctl is-active --quiet gymrat; then
            log "Menghentikan gymrat selama migrasi ownership"
            systemctl stop gymrat
        fi
        log "Terapkan migrasi 002_user_data_ownership"
        MYSQL_PWD="$MIGRATE_PASSWORD" mysql -h "$host" -P "$port" -u "$user" "$db" \
            < "$APP_DIR/migrations/002_user_data_ownership.sql"
        MIGRATION_APPLIED_THIS_DEPLOY=1
    fi
}

install_configs() {
    log "Pasang unit systemd dan konfigurasi Nginx"
    install -m 0644 "$APP_DIR/deploy/systemd/gymrat.service" /etc/systemd/system/gymrat.service
    systemctl daemon-reload
    systemctl enable gymrat >/dev/null

    install -m 0644 "$APP_DIR/deploy/nginx/00-rate-limit.conf" /etc/nginx/conf.d/00-gymrat-rate-limit.conf

    local domain="${DEPLOY_DOMAIN:-}"
    [ -n "$domain" ] || domain="$(get_env_value "$ENV_FILE" DEPLOY_DOMAIN)"
    DEPLOY_DOMAIN_VALUE="$domain"

    if [ "$SKIP_TLS" = "1" ]; then
        warn "Mode HTTP-only (SKIP_TLS=1): server block HTTPS tidak dipasang."
        if [ -n "$domain" ]; then
            case "$domain" in *[!A-Za-z0-9.-]*) die "DEPLOY_DOMAIN tidak valid: $domain" ;; esac
        else
            domain="_"
        fi
        sed "s/gym\.example\.com/${domain}/g" "$APP_DIR/deploy/nginx/gymrat-http.conf" > /etc/nginx/sites-available/gymrat
    else
        [ -n "$domain" ] || die "DEPLOY_DOMAIN wajib diisi di .env (atau DEPLOY_DOMAIN=... saat menjalankan skrip ini)."
        case "$domain" in
            *[!A-Za-z0-9.-]*) die "DEPLOY_DOMAIN tidak valid: $domain" ;;
            gym.example.com)  die "DEPLOY_DOMAIN masih placeholder. Isi domain asli di .env." ;;
        esac
        [ -f "/etc/letsencrypt/live/${domain}/fullchain.pem" ] \
            || die "Sertifikat untuk $domain belum ada. Jalankan dulu: sudo DEPLOY_DOMAIN=$domain CERTBOT_EMAIL=email-kamu@domain.com bash scripts/bootstrap-vps.sh"
        sed "s/gym\.example\.com/${domain}/g" "$APP_DIR/deploy/nginx/gymrat.conf" > /etc/nginx/sites-available/gymrat
    fi
    chmod 0644 /etc/nginx/sites-available/gymrat
    ln -sf /etc/nginx/sites-available/gymrat /etc/nginx/sites-enabled/gymrat

    if ! nginx -t; then
        die "nginx -t gagal. Binary baru BELUM dipasang; perbaiki konfigurasi lalu deploy lagi."
    fi
    systemctl reload-or-restart nginx
}

replace_binary_with_backup() {
    log "Backup binary lama + pasang binary baru"
    local stamp
    stamp="$(date +%Y%m%d-%H%M%S)"
    if [ -x "$APP_DIR/bin/gymrat-server" ]; then
        BACKUP_FILE="$APP_DIR/backups/gymrat-server.${stamp}"
        cp -a "$APP_DIR/bin/gymrat-server" "$BACKUP_FILE"
        log "Backup lama: $BACKUP_FILE"
    fi
    mv "$TMP_BINARY" "$APP_DIR/bin/gymrat-server"
    trap - EXIT
    chown "$APP_USER:$APP_USER" "$APP_DIR/bin/gymrat-server" 2>/dev/null || true
    chmod 0755 "$APP_DIR/bin/gymrat-server"
}

health_ok() {
    curl -fsS --max-time 3 http://127.0.0.1:8080/health >/dev/null 2>&1
}

rollback_on_failure() {
    if [ "$MIGRATION_APPLIED_THIS_DEPLOY" = "1" ]; then
        warn "Skema ownership sudah dimigrasikan; binary lama tidak aman untuk dijalankan. Servis dibiarkan berhenti untuk pemeriksaan manual."
        systemctl stop gymrat
        return 1
    fi
    warn "Deploy gagal pada health-check. Mencoba rollback otomatis..."
    journalctl -u gymrat -n 50 --no-pager >&2 || true
    if [ -n "$BACKUP_FILE" ] && [ -f "$BACKUP_FILE" ]; then
        cp -a "$BACKUP_FILE" "$APP_DIR/bin/gymrat-server"
        chown "$APP_USER:$APP_USER" "$APP_DIR/bin/gymrat-server" 2>/dev/null || true
        systemctl restart gymrat || true
        for _ in $(seq 1 15); do
            if health_ok; then
                warn "Rollback berhasil ke $BACKUP_FILE. Aplikasi jalan lagi dengan versi lama."
                return 0
            fi
            sleep 1
        done
        warn "Rollback juga gagal melakukan health-check. Periksa manual: journalctl -u gymrat -f"
        return 1
    fi
    warn "Tidak ada binary backup (deploy pertama). Servis dihentikan; perbaiki penyebabnya lalu deploy lagi."
    systemctl stop gymrat || true
    return 1
}

restart_and_check() {
    log "Restart service gymrat"
    systemctl restart gymrat
    for _ in $(seq 1 15); do
        if health_ok; then
            log "Health-check lokal lolos (http://127.0.0.1:8080/health)."
            return 0
        fi
        sleep 1
    done
    return 1
}

external_check() {
    local domain="${DEPLOY_DOMAIN_VALUE:-}"
    [ -n "$domain" ] && [ "$domain" != "_" ] || return 0
    if [ "$SKIP_TLS" = "1" ]; then
        if curl -fsS --max-time 5 --resolve "${domain}:80:127.0.0.1" "http://${domain}/health" >/dev/null 2>&1; then
            log "Health-check via Nginx (HTTP) lolos untuk $domain."
        else
            warn "Health-check via Nginx gagal untuk $domain (cek nginx -t dan DNS)."
        fi
    else
        if curl -fsS --max-time 5 --resolve "${domain}:443:127.0.0.1" "https://${domain}/health" >/dev/null 2>&1; then
            log "Health-check via Nginx (HTTPS) lolos untuk $domain."
        else
            warn "Health-check via Nginx gagal untuk $domain (cek nginx -t, sertifikat, dan DNS)."
        fi
    fi
}

main() {
    require_root
    id "$APP_USER" >/dev/null 2>&1 || die "System user $APP_USER belum ada. Jalankan dulu scripts/bootstrap-vps.sh."
    sync_source_to_app_dir
    prepare_env_file

    require_command go
    require_command mysql
    require_command curl
    require_command systemctl
    require_command nginx

    check_env_complete
    build_binary
    migrate_database
    install_configs
    replace_binary_with_backup

    if ! restart_and_check; then
        rollback_on_failure || true
        die "Deploy GAGAL. Lihat log di atas (journalctl -u gymrat -f)."
    fi

    external_check
    log "Deploy selesai. Aplikasi: https://${DEPLOY_DOMAIN_VALUE:-<domain>}/health (sesuaikan mode TLS)"
}

main "$@"
