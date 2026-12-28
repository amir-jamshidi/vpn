#!/usr/bin/env bash
# Probes the actually-served TLS certificate on an IP:port endpoint (P0-02).
# Exits 0 if healthy (>=72h remaining), 1 for warning (<72h), 2 for critical/page (<24h) or probe failure.
#
# Usage: ./check-tls-cert.sh <IP> [PORT]
set -euo pipefail

if [ "$#" -lt 1 ]; then
  echo "Usage: $0 <IP> [PORT]"
  exit 2
fi

IP="$1"
PORT="${2:-2096}"
WARN_HOURS="${WARN_HOURS:-72}"
CRIT_HOURS="${CRIT_HOURS:-24}"

CERT_PEM="$(echo | openssl s_client -connect "${IP}:${PORT}" -verify_ip "${IP}" -verify_return_error 2>/dev/null | openssl x509 2>/dev/null || true)"
if [[ -z "$CERT_PEM" ]]; then
  echo "CRITICAL: Failed TLS handshake or IP SAN verification on https://${IP}:${PORT}"
  exit 2
fi

END_DATE="$(echo "$CERT_PEM" | openssl x509 -noout -enddate | cut -d= -f2)"
END_EPOCH="$(date -d "$END_DATE" +%s)"
NOW_EPOCH="$(date +%s)"
REM_HOURS=$(( (END_EPOCH - NOW_EPOCH) / 3600 ))

echo "Served TLS certificate on ${IP}:${PORT} expires at ${END_DATE} (${REM_HOURS}h remaining)"

if (( REM_HOURS < CRIT_HOURS )); then
  echo "CRITICAL: Certificate expires in ${REM_HOURS}h (< ${CRIT_HOURS}h) — PAGE ON-CALL"
  exit 2
fi

if (( REM_HOURS < WARN_HOURS )); then
  echo "WARNING: Certificate expires in ${REM_HOURS}h (< ${WARN_HOURS}h)"
  exit 1
fi

echo "OK: Certificate chain and IP SAN valid (${REM_HOURS}h remaining)"
exit 0
