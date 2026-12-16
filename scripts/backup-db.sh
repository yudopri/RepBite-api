#!/usr/bin/env bash
# ============================================================================
# Gym & Nutrition Tracker - backup database MySQL (mysqldump + gzip).
#
#   sudo bash scripts/backup-db.sh
#
# Password dibaca dari MYSQL_DSN di /opt/gymrat/.env (chmod 600), atau dari
# environment MYSQL_PWD bila di-set. Hasil: backups/db/gymrat-db-<stamp>.sql.gz
# (izin 600), terverifikasi dengan gzip -t sebelum dianggap selesai.
# File lebih tua dari BACKUP_RETENTION_DAYS (default 7) dihapus otomatis.
#
# Jadwalkan harian via cron (sebagai root):
#   echo '0 2 * * * root /opt/gymrat/scripts/backup-db.sh >> /var/log/gymrat-backup.log 2>&1' \
#     | sudo tee /etc/cron.d/gymrat-backup
#
# Restore manual:
#   gunzip -c backups/db/gymrat-db-*.sql.gz | \
#     MYSQL_PWD=... mysql -h127.0.0.1 -ugymrat gymrat
# ============================================================================
set -euo pipefail

APP_DIR="${APP_DIR:-/opt/gymrat}"
APP_USER="${APP_USER:-gymrat}"
ENV_FILE="$APP_DIR/.env"
BACKUP_DIR="${BACKUP_DIR:-$APP_DIR/backups/db}"
RETENTION_DAYS="${BACKUP_RETENTION_DAYS:-7}"

die() { printf 'ERROR: %s\n' "$*" >&2; exit 1; }

get_env_value() {
    local file="$1" key="$2"
    [ -f "$file" ] || return 0
    awk -F= -v k="$key" '$1==k{val=substr($0,length(k)+2)} END{print val}' "$file"
}

password_from_dsn() {
    local rest="${1#*:}"
    printf '%s' "${rest%%@tcp*}"
}

command -v mysqldump >/dev/null 2>&1 || die "mysqldump tidak ditemukan (install mysql-client / mysql-server)."
command -v gzip >/dev/null 2>&1 || die "gzip tidak ditemukan."
[ -f "$ENV_FILE" ] || die "File $ENV_FILE tidak ditemukan."

host="$(get_env_value "$ENV_FILE" MYSQL_HOST)"; host="${host:-127.0.0.1}"
port="$(get_env_value "$ENV_FILE" MYSQL_PORT)"; port="${port:-3306}"
user="$(get_env_value "$ENV_FILE" MYSQL_USER)"; user="${user:-gymrat}"
db="$(get_env_value "$ENV_FILE" MYSQL_DB)";     db="${db:-gymrat}"

if [ -n "${MYSQL_PWD:-}" ]; then
    db_password="$MYSQL_PWD"
else
    db_password="$(password_from_dsn "$(get_env_value "$ENV_FILE" MYSQL_DSN)")"
    case "$db_password" in
        ""|ganti-*) die "Password MySQL kosong/placeholder di MYSQL_DSN (.env). Isi dulu sebelum backup." ;;
    esac
fi

umask 077
mkdir -p "$BACKUP_DIR"
stamp="$(date +%Y%m%d-%H%M%S)"
final_file="$BACKUP_DIR/gymrat-db-${stamp}.sql.gz"
tmp_file="${final_file}.tmp"
trap 'rm -f "$tmp_file"' EXIT

MYSQL_PWD="$db_password" mysqldump \
    --single-transaction --quick --routines --triggers --events \
    -h "$host" -P "$port" -u "$user" "$db" | gzip -9 > "$tmp_file"

gzip -t "$tmp_file" || die "Hasil backup rusak (gzip -t gagal), file tidak dipasang."
mv "$tmp_file" "$final_file"
trap - EXIT
chmod 0600 "$final_file"

if [ "$(id -u)" -eq 0 ] && id "$APP_USER" >/dev/null 2>&1; then
    chown "$APP_USER:$APP_USER" "$BACKUP_DIR" "$final_file" 2>/dev/null || true
fi

if [ "$RETENTION_DAYS" -ge 0 ] 2>/dev/null; then
    find "$BACKUP_DIR" -maxdepth 1 -type f -name 'gymrat-db-*.sql.gz' -mtime "+${RETENTION_DAYS}" -delete
fi

printf 'Backup selesai: %s (%s)\n' "$final_file" "$(du -h "$final_file" | awk '{print $1}')"
