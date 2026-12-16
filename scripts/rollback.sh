#!/usr/bin/env bash
# ============================================================================
# Gym & Nutrition Tracker - rollback binary ke backup terakhir.
#
#   sudo bash scripts/rollback.sh                      # backup terbaru
#   sudo bash scripts/rollback.sh /opt/gymrat/backups/gymrat-server.20260101-120000
#
# deploy.sh sebenarnya sudah melakukan rollback otomatis bila health-check
# gagal; skrip ini untuk rollback manual setelah deploy yang "sukses" pun
# ternyata bermasalah saat dipakai. Konfigurasi Nginx/systemd dan skema DB
# TIDAK ikut di-rollback (schema.sql bersifat idempotent ke depan).
# ============================================================================
set -euo pipefail

APP_DIR="${APP_DIR:-/opt/gymrat}"
APP_USER="${APP_USER:-gymrat}"
BACKUP_DIR="$APP_DIR/backups"
TARGET="${1:-}"

log()  { printf '\n==> %s\n' "$*"; }
warn() { printf 'WARNING: %s\n' "$*" >&2; }
die()  { printf 'ERROR: %s\n' "$*" >&2; exit 1; }

[ "$(id -u)" -eq 0 ] || die "Jalankan dengan sudo: sudo bash scripts/rollback.sh"
command -v curl >/dev/null 2>&1 || die "curl tidak ditemukan."
systemctl cat gymrat >/dev/null 2>&1 || die "Service gymrat belum terpasang. Jalankan bootstrap + deploy dulu."

if [ -z "$TARGET" ]; then
    TARGET="$(find "$BACKUP_DIR" -maxdepth 1 -type f -name 'gymrat-server.*' -printf '%T@ %p\n' 2>/dev/null \
        | sort -n | tail -n 1 | cut -d' ' -f2-)"
fi
[ -n "$TARGET" ] || die "Tidak ada file backup di $BACKUP_DIR. Deploy pertama belum punya cadangan."
[ -f "$TARGET" ] || die "File backup tidak ditemukan: $TARGET"

log "Rollback binary ke: $TARGET"
tmp_binary="$(mktemp "$APP_DIR/bin/.rollback.XXXXXX")"
trap 'rm -f "$tmp_binary"' EXIT
cp -a "$TARGET" "$tmp_binary"
chmod 0755 "$tmp_binary"
mv "$tmp_binary" "$APP_DIR/bin/gymrat-server"
trap - EXIT
chown "$APP_USER:$APP_USER" "$APP_DIR/bin/gymrat-server" 2>/dev/null || true

systemctl restart gymrat

for _ in $(seq 1 15); do
    if curl -fsS --max-time 3 http://127.0.0.1:8080/health >/dev/null 2>&1; then
        log "Rollback selesai dan health-check lolos."
        exit 0
    fi
    sleep 1
done

warn "Health-check gagal setelah rollback. Log terakhir service:"
journalctl -u gymrat -n 50 --no-pager >&2 || true
die "Rollback dipasang tetapi aplikasi tidak sehat. Periksa journalctl -u gymrat -f"
