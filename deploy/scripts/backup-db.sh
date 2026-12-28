#!/usr/bin/env bash
# Encrypted PostgreSQL backup script with off-host transfer support (P1-11).
# Does NOT hardcode container names and encrypts dumps using a recovery key stored separately.
#
# Required env:
#   BACKUP_ENCRYPTION_KEY_FILE  Path to symmetric passphrase file (chmod 600; keep recovery copy off-host)
# Optional env:
#   COMPOSE_DIR                 Default: /opt/atlasvpn/deploy/france
#   BACKUP_DIR                  Default: /opt/atlasvpn/backups
#   BACKUP_RETENTION_DAYS       Default: 14
#   BACKUP_OFFHOST_CMD          Optional upload command receiving "$1" (encrypted file) and "$2" (.sha256)
set -euo pipefail

COMPOSE_DIR="${COMPOSE_DIR:-/opt/atlasvpn/deploy/france}"
BACKUP_DIR="${BACKUP_DIR:-/opt/atlasvpn/backups}"
RETENTION_DAYS="${BACKUP_RETENTION_DAYS:-14}"
KEY_FILE="${BACKUP_ENCRYPTION_KEY_FILE:-}"
PG_USER="${POSTGRES_USER:-atlasvpn}"
PG_DB="${POSTGRES_DB:-atlasvpn}"

if [[ -z "$KEY_FILE" || ! -f "$KEY_FILE" ]]; then
  echo "ERROR: Set BACKUP_ENCRYPTION_KEY_FILE to a readable key file (stored off-host as well)."
  exit 1
fi

umask 077
mkdir -p "$BACKUP_DIR"
TS="$(date -u +%Y%m%d-%H%M%SZ)"
OUT_ENC="${BACKUP_DIR}/atlasvpn-${TS}.dump.enc"
OUT_SHA="${OUT_ENC}.sha256"

echo "[1/3] Streaming consistent pg_dump (custom format) from compose service postgres..."
(
  cd "$COMPOSE_DIR"
  docker compose exec -T postgres pg_dump -U "$PG_USER" -d "$PG_DB" --format=custom --compress=6
) | openssl enc -aes-256-cbc -pbkdf2 -iter 200000 -salt -pass "file:${KEY_FILE}" -out "$OUT_ENC"

sha256sum "$OUT_ENC" > "$OUT_SHA"
echo "[2/3] Encrypted backup created: $OUT_ENC ($(du -h "$OUT_ENC" | awk '{print $1}'))"

if [[ -n "${BACKUP_OFFHOST_CMD:-}" ]]; then
  echo "[3/3] Uploading encrypted backup off-host..."
  $BACKUP_OFFHOST_CMD "$OUT_ENC" "$OUT_SHA"
else
  echo "[3/3] WARNING: BACKUP_OFFHOST_CMD not set; copy $OUT_ENC and $OUT_SHA to off-host storage!"
fi

find "$BACKUP_DIR" -name "atlasvpn-*.dump.enc*" -mtime "+${RETENTION_DAYS}" -delete
echo "Done."
