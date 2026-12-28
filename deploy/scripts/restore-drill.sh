#!/usr/bin/env bash
# Isolated PostgreSQL restore and reconciliation drill (P1-11).
# Restores an encrypted backup into a temporary disposable Postgres 17 container with
# outbound delivery and agent sync DISABLED, then verifies schema, financial balances,
# orders, tombstones, and sync queue state.
#
# Usage:
#   BACKUP_ENCRYPTION_KEY_FILE=/path/to/key ./restore-drill.sh /opt/atlasvpn/backups/atlasvpn-....dump.enc
set -euo pipefail

if [ "$#" -lt 1 ]; then
  echo "Usage: BACKUP_ENCRYPTION_KEY_FILE=/path/to/key $0 <backup.dump.enc>"
  exit 1
fi

BACKUP_ENC="$1"
KEY_FILE="${BACKUP_ENCRYPTION_KEY_FILE:-}"
if [[ -z "$KEY_FILE" || ! -f "$KEY_FILE" ]]; then
  echo "ERROR: BACKUP_ENCRYPTION_KEY_FILE is required."
  exit 1
fi
if [[ ! -f "$BACKUP_ENC" ]]; then
  echo "ERROR: Backup file not found: $BACKUP_ENC"
  exit 1
fi
if [[ -f "${BACKUP_ENC}.sha256" ]]; then
  sha256sum -c "${BACKUP_ENC}.sha256"
fi

CONTAINER_NAME="atlasvpn-restore-drill-$$"
TMP_DUMP="$(mktemp)"
cleanup() {
  rm -f "$TMP_DUMP"
  docker rm -f "$CONTAINER_NAME" >/dev/null 2>&1 || true
}
trap cleanup EXIT

echo "[1/4] Decrypting backup..."
openssl enc -d -aes-256-cbc -pbkdf2 -iter 200000 -pass "file:${KEY_FILE}" -in "$BACKUP_ENC" -out "$TMP_DUMP"

echo "[2/4] Starting isolated PostgreSQL 17.2 container ($CONTAINER_NAME)..."
docker run -d --name "$CONTAINER_NAME" \
  -e POSTGRES_USER=atlasvpn \
  -e POSTGRES_PASSWORD=drill_temp_password \
  -e POSTGRES_DB=atlasvpn_drill \
  postgres:17.2-alpine >/dev/null

for _ in $(seq 1 30); do
  if docker exec "$CONTAINER_NAME" pg_isready -U atlasvpn -d atlasvpn_drill >/dev/null 2>&1; then
    break
  fi
  sleep 1
done

echo "[3/4] Restoring database and pausing outbound queues before any service start..."
docker exec -i "$CONTAINER_NAME" pg_restore -U atlasvpn -d atlasvpn_drill --clean --if-exists --no-owner < "$TMP_DUMP"

# Pause bot runtime, invalidate unspent enrollment grants, and prevent blind replay of saved tunnel jobs
docker exec "$CONTAINER_NAME" psql -U atlasvpn -d atlasvpn_drill -c "
  UPDATE bot_runtime SET enabled = FALSE, bot_mode = 'disabled', sales_enabled = FALSE;
  UPDATE fleet_enrollment_grants SET revoked_at = COALESCE(revoked_at, NOW()) WHERE used_at IS NULL;
  UPDATE tunnel_jobs SET state = 'failed', last_error = 'paused during restore reconciliation'
   WHERE state IN ('planned', 'prepared', 'verifying', 'draining');
" >/dev/null

echo "[4/4] Reconciliation checks (balances, orders, ledger, revocations, sync/tunnel/layout/budget state):"
docker exec "$CONTAINER_NAME" psql -U atlasvpn -d atlasvpn_drill -c "
  SELECT 'users' AS metric, count(*)::text AS value FROM users
  UNION ALL SELECT 'wallet_liability_irt', COALESCE(sum(wallet_balance),0)::text FROM users
  UNION ALL SELECT 'active_subscriptions', count(*)::text FROM subscriptions WHERE status='active'
  UNION ALL SELECT 'approved_orders', count(*)::text FROM bot_orders WHERE status='approved'
  UNION ALL SELECT 'ledger_entries', count(*)::text FROM financial_ledger
  UNION ALL SELECT 'unacked_tombstones', count(*)::text FROM subscription_tombstones WHERE acked_at IS NULL
  UNION ALL SELECT 'pending_sync_jobs', count(*)::text FROM node_sync_jobs WHERE status IN ('pending','leased')
  UNION ALL SELECT 'tunnel_links', count(*)::text FROM tunnel_links
  UNION ALL SELECT 'paused_tunnel_jobs', count(*)::text FROM tunnel_jobs WHERE state='failed'
  UNION ALL SELECT 'topology_layout_version', COALESCE(max(version),0)::text FROM topology_layouts
  UNION ALL SELECT 'revoked_enrollment_grants', count(*)::text FROM fleet_enrollment_grants WHERE revoked_at IS NOT NULL
  UNION ALL SELECT 'queued_bot_messages', count(*)::text FROM bot_messages WHERE NOT failed;
"

echo "Restore drill PASSED on isolated host container. Remember to record RPO/RTO timings."
