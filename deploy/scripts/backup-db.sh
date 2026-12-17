#!/usr/bin/env bash
set -euo pipefail
mkdir -p /opt/atlasvpn/backups
TS=$(date +%Y%m%d-%H%M)
docker exec france-postgres-1 pg_dump -U atlasvpn atlasvpn | gzip > "/opt/atlasvpn/backups/atlasvpn-${TS}.sql.gz"
find /opt/atlasvpn/backups -name "atlasvpn-*.sql.gz" -mtime +14 -delete
