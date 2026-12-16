#!/usr/bin/env bash
# ============================================================================
# Gym & Nutrition Tracker - bootstrap VPS Ubuntu (SEKALI saja di VPS baru)
#
# Apa yang dilakukan skrip ini:
#   1. Install dependensi sistem: nginx, MySQL 8, certbot, ufw, git, curl
#   2. Install Go >= 1.22 (tarball resmi + verifikasi SHA-256) bila perlu
#   3. Buat system user "gymrat" dan folder /opt/gymrat/{bin,backups}
#   4. Buat database + user MySQL "gymrat" (bind localhost saja)
#   5. Buat /opt/gymrat/.env dari .env.example (chmod 600) dan isi password DB
#   6. Aktifkan firewall UFW: hanya SSH + Nginx (8080/3306 TIDAK dibuka)
#   7. Bila domain diberikan: ambil sertifikat Let's Encrypt via webroot,
#      lalu pasang konfigurasi Nginx HTTPS production
#
# Skrip ini SENGAJA tidak melakukan deploy aplikasi. Setelah bootstrap,
# isi secret Google/Gemini di .env, lalu jalankan scripts/deploy.sh.
#
# Cara pakai (DNS domain harus sudah mengarah ke VPS ini):
#   sudo DEPLOY_DOMAIN=gym.example.com CERTBOT_EMAIL=email-kamu@domain.com \
#        bash scripts/bootstrap-vps.sh
# Tanpa TLS dulu (uji dari IP lokal / domain belum siap):
#   sudo SKIP_TLS=1 bash scripts/bootstrap-vps.sh
#
# Password MySQL: atur lewat MYSQL_PASSWORD (tidak di-echo) atau biarkan
# skrip menanyakannya; bila dikosongkan, password acak dibuat dan hanya
# disimpan di .env (chmod 600).
# Jalankan sebagai root (sudo). Aman diulang: langkah bersifat idempotent.
# ============================================================================
set -euo pipefail

APP_DIR="${APP_DIR:-/opt/gymrat}"
APP_USER="${APP_USER:-gymrat}"
DOMAIN="${DEPLOY_DOMAIN:-}"
CERTBOT_EMAIL="${CERTBOT_EMAIL:-}"
SKIP_TLS="${SKIP_TLS:-0}"
GO_VERSION="${GO_VERSION:-1.22.12}"
REPO_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)"

log()  { printf '\n==> %s\n' "$*"; }
warn() { printf 'WARNING: %s\n' "$*" >&2; }
die()  { printf 'ERROR: %s\n' "$*" >&2; exit 1; }

require_root() {
    [ "$(id -u)" -eq 0 ] || die "Jalankan dengan sudo: sudo bash scripts/bootstrap-vps.sh"
}

check_ubuntu() {
    if [ -r /etc/os-release ]; then
        # shellcheck disable=SC1091
        . /etc/os-release
        if [ "${ID:-}" != "ubuntu" ] && [ "${ALLOW_NON_UBUNTU:-0}" != "1" ]; then
            die "Skrip ini ditargetkan Ubuntu (terdeteksi: ${ID:-tidak dikenal}). Pakai ALLOW_NON_UBUNTU=1 untuk memaksa."
        fi
    fi
}

# get_env_value FILE KEY -> nilai terakhir KEY= di file (tanpa men-source file)
get_env_value() {
    local file="$1" key="$2"
    [ -f "$file" ] || return 0
    awk -F= -v k="$key" '$1==k{val=substr($0,length(k)+2)} END{print val}' "$file"
}

# set_env_value FILE KEY VALUE -> perbarui/append KEY=VALUE, isi lain utuh
set_env_value() {
    local file="$1" key="$2" value="$3" tmp
    tmp="$(mktemp)"
    awk -v k="$key" -v v="$value" 'BEGIN{found=0} index($0,k"=")==1{print k"="v;found=1;next}{print}END{if(!found)print k"="v}' "$file" > "$tmp"
    cat "$tmp" > "$file"
    rm -f "$tmp"
}

password_from_dsn() {
    local rest="${1#*:}"
    printf '%s' "${rest%%@tcp*}"
}

sync_source_to_app_dir() {
    mkdir -p "$APP_DIR"
    if [ "$REPO_DIR" != "$APP_DIR" ]; then
        log "Menyalin source $REPO_DIR -> $APP_DIR"
        command -v rsync >/dev/null 2>&1 || die "rsync tidak ditemukan (install lewat apt-get install rsync)."
        rsync -a --exclude='.git/' --exclude='.env' --exclude='bin/' --exclude='backups/' "$REPO_DIR"/ "$APP_DIR"/
    fi
}

install_packages() {
    log "Install dependensi sistem (nginx, mysql-server, certbot, ufw, ...)"
    apt-get update
    DEBIAN_FRONTEND=noninteractive apt-get install -y \
        ca-certificates curl git rsync ufw \
        nginx mysql-server certbot python3-certbot-nginx openssl
}

go_version_ok() {
    command -v go >/dev/null 2>&1 || return 1
    local cur
    cur="$(go env GOVERSION 2>/dev/null || true)"
    [ -n "$cur" ] || return 1
    [ "$(printf 'go1.22\n%s\n' "$cur" | sort -V | head -n 1)" = "go1.22" ]
}

install_go() {
    if go_version_ok; then
        log "Go sudah tersedia dan cukup baru: $(go version)"
        return 0
    fi
    local arch_file tmpdir expected actual
    case "$(uname -m)" in
        x86_64|amd64) arch_file="amd64" ;;
        aarch64|arm64) arch_file="arm64" ;;
        *) die "Arsitektur CPU tidak didukung skrip ini: $(uname -m)" ;;
    esac
    log "Install Go $GO_VERSION (linux-$arch_file) dari go.dev"
    tmpdir="$(mktemp -d)"
    curl -fsSL -o "$tmpdir/go.tgz" "https://go.dev/dl/go${GO_VERSION}.linux-${arch_file}.tar.gz"
    curl -fsSL -o "$tmpdir/go.tgz.sha256" "https://go.dev/dl/go${GO_VERSION}.linux-${arch_file}.tar.gz.sha256"
    expected="$(awk '{print $1}' "$tmpdir/go.tgz.sha256")"
    actual="$(sha256sum "$tmpdir/go.tgz" | awk '{print $1}')"
    if [ -z "$expected" ] || [ "$expected" != "$actual" ]; then
        die "Checksum tarball Go tidak cocok (expected=$expected actual=$actual). Dibatalkan."
    fi
    rm -rf /usr/local/go
    tar -C /usr/local -xzf "$tmpdir/go.tgz"
    rm -rf "$tmpdir"
    ln -sf /usr/local/go/bin/go /usr/local/bin/go
    ln -sf /usr/local/go/bin/gofmt /usr/local/bin/gofmt
    hash -r || true
    go version
}

setup_app_user() {
    log "Siapkan system user $APP_USER dan folder aplikasi"
    if ! id "$APP_USER" >/dev/null 2>&1; then
        useradd --system --create-home --home-dir "$APP_DIR" --shell /usr/sbin/nologin "$APP_USER"
    fi
    mkdir -p "$APP_DIR/bin" "$APP_DIR/backups"
    chown "$APP_USER:$APP_USER" "$APP_DIR/bin" "$APP_DIR/backups"
    chmod 0755 "$APP_DIR"
}

prepare_env_file() {
    log "Siapkan $APP_DIR/.env"
    if [ ! -f "$APP_DIR/.env" ]; then
        cp "$APP_DIR/.env.example" "$APP_DIR/.env"
        log "File .env baru dibuat dari .env.example — wajib diisi secret aslinya sebelum deploy."
    fi
    chmod 0600 "$APP_DIR/.env"
    chown "$APP_USER:$APP_USER" "$APP_DIR/.env"
    if [ -n "$DOMAIN" ]; then
        set_env_value "$APP_DIR/.env" DEPLOY_DOMAIN "$DOMAIN"
    fi
    if [ -n "$CERTBOT_EMAIL" ]; then
        set_env_value "$APP_DIR/.env" CERTBOT_EMAIL "$CERTBOT_EMAIL"
    fi
    chmod 0600 "$APP_DIR/.env"
    chown "$APP_USER:$APP_USER" "$APP_DIR/.env"
}

resolve_db_password() {
    local env_file="$APP_DIR/.env" dsn="" pass=""
    dsn="$(get_env_value "$env_file" MYSQL_DSN)"
    if [ -n "$dsn" ]; then
        pass="$(password_from_dsn "$dsn")"
        case "$pass" in ""|ganti-*) pass="" ;; esac
    fi
    if [ -n "$pass" ]; then
        DB_PASSWORD="$pass"
        log "Memakai password MySQL yang sudah ada di MYSQL_DSN (.env)."
        return 0
    fi

    if [ -n "${MYSQL_PASSWORD:-}" ]; then
        DB_PASSWORD="$MYSQL_PASSWORD"
    elif [ -t 0 ]; then
        local p1="" p2=""
        read -r -s -p "Password MySQL user gymrat (Enter = buat acak): " p1 || true
        printf '\n'
        if [ -n "$p1" ]; then
            read -r -s -p "Ulangi password: " p2 || true
            printf '\n'
            [ "$p1" = "$p2" ] || die "Password tidak cocok."
        fi
        DB_PASSWORD="${p1:-$(openssl rand -base64 24)}"
    else
        DB_PASSWORD="$(openssl rand -base64 24)"
    fi
    case "$DB_PASSWORD" in
        *"'"*|*\\*) die "Password mengandung ' atau \\, yang berisiko di SQL literal. Gunakan password alfanumerik/simbol umum lain." ;;
    esac

    local db_user db_name params
    db_user="$(get_env_value "$env_file" MYSQL_USER)"; db_user="${db_user:-gymrat}"
    db_name="$(get_env_value "$env_file" MYSQL_DB)";   db_name="${db_name:-gymrat}"
    params='parseTime=true&loc=UTC&charset=utf8mb4&collation=utf8mb4_0900_ai_ci&timeout=5s'
    set_env_value "$env_file" MYSQL_DSN "${db_user}:${DB_PASSWORD}@tcp(127.0.0.1:3306)/${db_name}?${params}"
    chmod 0600 "$env_file"
    chown "$APP_USER:$APP_USER" "$env_file"
    log "Password MySQL user $db_user disimpan hanya di $env_file (chmod 600)."
}

setup_mysql() {
    log "Konfigurasi MySQL: bind localhost saja"
    systemctl enable --now mysql
    cat > /etc/mysql/mysql.conf.d/gymrat-localhost.cnf <<'EOF'
[mysqld]
bind-address = 127.0.0.1
mysqlx-bind-address = 127.0.0.1
EOF
    systemctl restart mysql

    resolve_db_password

    local env_file="$APP_DIR/.env" db_user db_name sql_tmp
    db_user="$(get_env_value "$env_file" MYSQL_USER)"; db_user="${db_user:-gymrat}"
    db_name="$(get_env_value "$env_file" MYSQL_DB)";   db_name="${db_name:-gymrat}"
    case "$db_user" in *[!A-Za-z0-9_]*|"") die "MYSQL_USER tidak aman untuk SQL: $db_user" ;; esac
    case "$db_name" in *[!A-Za-z0-9_]*|"") die "MYSQL_DB tidak aman untuk SQL: $db_name" ;; esac

    sql_tmp="$(mktemp)"
    chmod 0600 "$sql_tmp"
    cat > "$sql_tmp" <<SQL
CREATE DATABASE IF NOT EXISTS ${db_name} CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_ai_ci;
CREATE USER IF NOT EXISTS '${db_user}'@'127.0.0.1' IDENTIFIED BY '${DB_PASSWORD}';
ALTER USER '${db_user}'@'127.0.0.1' IDENTIFIED BY '${DB_PASSWORD}';
GRANT ALL PRIVILEGES ON ${db_name}.* TO '${db_user}'@'127.0.0.1';
FLUSH PRIVILEGES;
SQL
    mysql -u root < "$sql_tmp"
    rm -f "$sql_tmp"
    log "Database $db_name dan user MySQL $db_user@127.0.0.1 siap."
}

setup_firewall() {
    log "Firewall UFW: izinkan SSH + Nginx saja (8080 dan 3306 tetap tertutup)"
    if command -v ufw >/dev/null 2>&1; then
        ufw allow OpenSSH
        ufw allow 'Nginx Full'
        ufw --force enable
    else
        warn "ufw tidak ditemukan, firewall dilewati."
    fi
}

setup_nginx_and_tls() {
    log "Pasang konfigurasi Nginx"
    systemctl enable --now nginx
    install -m 0644 "$APP_DIR/deploy/nginx/00-rate-limit.conf" /etc/nginx/conf.d/00-gymrat-rate-limit.conf

    if [ "$SKIP_TLS" = "1" ]; then
        warn "SKIP_TLS=1: sertifikat dilewati. Deploy pertama pakai: sudo SKIP_TLS=1 bash scripts/deploy.sh"
        if nginx -t; then
            systemctl reload nginx || warn "Reload nginx gagal (lanjut, cek manual bila perlu)."
        else
            warn "nginx -t gagal saat ini; deploy.sh akan memvalidasi lagi sebelum memasang binary."
        fi
        return 0
    fi

    [ -n "$DOMAIN" ] || die "DEPLOY_DOMAIN wajib diisi untuk TLS, misalnya: sudo DEPLOY_DOMAIN=gym.example.com CERTBOT_EMAIL=email-kamu@domain.com bash scripts/bootstrap-vps.sh (atau pakai SKIP_TLS=1)"
    case "$DOMAIN" in
        *[!A-Za-z0-9.-]*|"") die "DEPLOY_DOMAIN tidak valid: $DOMAIN" ;;
        gym.example.com)     die "DEPLOY_DOMAIN masih placeholder gym.example.com. Ganti dengan domain asli yang DNS-nya menunjuk ke VPS ini." ;;
    esac
    case "$CERTBOT_EMAIL" in
        *[!A-Za-z0-9@._%+-]*)
            [ -z "$CERTBOT_EMAIL" ] || die "CERTBOT_EMAIL mengandung karakter tidak valid: $CERTBOT_EMAIL"
            ;;
    esac

    log "Ambil sertifikat Let's Encrypt untuk $DOMAIN (DNS harus sudah mengarah ke VPS ini)"
    mkdir -p /var/www/html/.well-known/acme-challenge
    chown -R www-data:www-data /var/www/html/.well-known
    cat > /etc/nginx/sites-enabled/gymrat-bootstrap <<EOF
server {
    listen 80;
    listen [::]:80;
    server_name ${DOMAIN};
    root /var/www/html;
    location /.well-known/acme-challenge/ { try_files \$uri =404; }
    location / { return 404; }
}
EOF
    rm -f /etc/nginx/sites-enabled/gymrat
    nginx -t
    systemctl reload nginx

    local certbot_args=(certonly --webroot -w /var/www/html -d "$DOMAIN"
                        --non-interactive --agree-tos --no-eff-email
                        --keep-until-expiring)
    [ -n "$CERTBOT_EMAIL" ] && certbot_args+=(-m "$CERTBOT_EMAIL")
    if ! certbot "${certbot_args[@]}"; then
        rm -f /etc/nginx/sites-enabled/gymrat-bootstrap
        if nginx -t; then
            systemctl reload nginx || true
        fi
        die "Certbot gagal (cek DNS A/AAAA record $DOMAIN menunjuk ke VPS ini, dan port 80 terbuka). Bootstrap bisa diulang setelah DNS benar."
    fi
    rm -f /etc/nginx/sites-enabled/gymrat-bootstrap

    log "Pasang server block HTTPS production untuk $DOMAIN"
    sed "s/gym\.example\.com/${DOMAIN}/g" "$APP_DIR/deploy/nginx/gymrat.conf" > /etc/nginx/sites-available/gymrat
    chmod 0644 /etc/nginx/sites-available/gymrat
    ln -sf /etc/nginx/sites-available/gymrat /etc/nginx/sites-enabled/gymrat
    nginx -t
    systemctl reload nginx
}

print_next_steps() {
    cat <<EOF

==> Bootstrap selesai. Langkah berikutnya:
  1. Isi rahasia asli di $APP_DIR/.env (chmod 600, pemilik $APP_USER):
       GOOGLE_CLIENT_ID, ALLOWED_EMAIL, GEMINI_API_KEY
     Cek dengan: grep -E '^(GOOGLE_CLIENT_ID|ALLOWED_EMAIL|GEMINI_API_KEY)=' $APP_DIR/.env
  2. Jalankan deploy pertama:
       sudo bash $APP_DIR/scripts/deploy.sh
  3. Cek aplikasi:
       sudo systemctl status gymrat
       journalctl -u gymrat -f
EOF
    if [ "$SKIP_TLS" != "1" ] && [ -n "$DOMAIN" ]; then
        printf '     curl https://%s/health\n' "$DOMAIN"
    fi
}

main() {
    require_root
    check_ubuntu
    sync_source_to_app_dir
    install_packages
    install_go
    setup_app_user
    prepare_env_file
    setup_mysql
    setup_firewall
    setup_nginx_and_tls
    print_next_steps
}

main "$@"
