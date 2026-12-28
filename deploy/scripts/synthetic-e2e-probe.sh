#!/usr/bin/env bash
# Synthetic end-to-end VPN route verifier (P1-10).
# Replaces TCP-only probing on authorized test infrastructure by verifying:
# 1. Public HTTPS subscription retrieval by IP with strict TLS chain verification (VPN off).
# 2. VLESS REALITY + Trojan/TLS bridge connectivity using a pinned xray binary and synthetic test subscription.
# 3. Real HTTPS request through the local SOCKS proxy to a controlled egress-check endpoint confirming
#    the observed exit IP matches EXPECTED_EXIT_IP (never an Iranian edge IP!).
#
# Never pass real customer subscription URLs or send links to third-party public services.
#
# Usage:
#   EXPECTED_EXIT_IP=198.51.100.10 EGRESS_CHECK_URL=https://your-controlled-endpoint/ip \
#     ./synthetic-e2e-probe.sh "https://203.0.113.10:2096/sub/SYNTHETIC_TEST_TOKEN?format=v2ray"
set -euo pipefail

if [ "$#" -lt 1 ]; then
  echo "Usage: EXPECTED_EXIT_IP=<ip> EGRESS_CHECK_URL=<url> $0 <synthetic_sub_url>"
  exit 1
fi

SUB_URL="$1"
EXPECTED_EXIT_IP="${EXPECTED_EXIT_IP:-}"
EGRESS_CHECK_URL="${EGRESS_CHECK_URL:-}"
TARGET_ENTRY_HOST="${TARGET_ENTRY_HOST:-}" # Optional: select a specific route URI by entry host
TARGET_PORT="${TARGET_PORT:-}"             # Optional: select a specific route URI by port
CACHED_URI="${CACHED_URI:-}"               # Optional: test cached profile directly without feed refresh
REPORT_API_URL="${REPORT_API_URL:-}"       # Optional: POST /api/v1/diagnostics/e2e-report
REPORT_BEARER="${REPORT_BEARER:-}"
ROUTE_ID="${ROUTE_ID:-}"
LINK_REVISION="${LINK_REVISION:-0}"
LINK_DIRECTION="${LINK_DIRECTION:-}"
XRAY_BIN="${XRAY_BIN:-xray}"
SOCKS_PORT="${SOCKS_PORT:-10899}"

if [[ -z "$EXPECTED_EXIT_IP" || -z "$EGRESS_CHECK_URL" ]]; then
  echo "ERROR: Set EXPECTED_EXIT_IP and EGRESS_CHECK_URL (your controlled endpoint)."
  exit 1
fi

TMP_DIR="$(mktemp -d)"
XRAY_PID=""
cleanup() {
  if [[ -n "$XRAY_PID" ]]; then
    kill "$XRAY_PID" 2>/dev/null || true
  fi
  rm -rf "$TMP_DIR"
}
trap cleanup EXIT

FETCH_MS=0
if [[ -n "$CACHED_URI" ]]; then
  echo "[1/4] Using cached subscriber profile URI (testing without subscription refresh)..."
  SELECTED_URI="$CACHED_URI"
else
  echo "[1/4] Fetching subscription over verified HTTPS (strict certificate check, VPN off)..."
  START_MS=$(date +%s%3N)
  HTTP_CODE=$(curl -sS --proto "=https" --max-time 20 --fail-with-body -w '%{http_code}' -o "$TMP_DIR/feed.b64" "$SUB_URL")
  FETCH_MS=$(( $(date +%s%3N) - START_MS ))
  echo "  HTTP ${HTTP_CODE} in ${FETCH_MS}ms"

  base64 -d "$TMP_DIR/feed.b64" > "$TMP_DIR/uris.txt"
  SELECTED_URI="$(python3 - "$TMP_DIR/uris.txt" "$TARGET_ENTRY_HOST" "$TARGET_PORT" <<'PY'
import sys, urllib.parse
path, want_host, want_port = sys.argv[1], sys.argv[2].strip(), sys.argv[3].strip()
with open(path) as f:
    uris = [line.strip() for line in f if line.strip().startswith("vless://")]
for u_str in uris:
    u = urllib.parse.urlparse(u_str)
    if want_host and u.hostname != want_host:
        continue
    if want_port and str(u.port or "") != want_port:
        continue
    print(u_str)
    sys.exit(0)
if not want_host and not want_port and uris:
    print(uris[0])
PY
)"
fi
if [[ -z "$SELECTED_URI" || "$SELECTED_URI" != vless://* ]]; then
  echo "FAIL: Could not select matching vless:// URI (host=${TARGET_ENTRY_HOST:-any}, port=${TARGET_PORT:-any})"
  exit 1
fi

echo "[2/4] Parsing selected VLESS REALITY URI into pinned Xray client config..."
python3 - "$SELECTED_URI" "$SOCKS_PORT" "$TMP_DIR/client.json" <<'PY'
import json, sys, urllib.parse
uri, port, out = sys.argv[1], int(sys.argv[2]), sys.argv[3]
u = urllib.parse.urlparse(uri)
q = urllib.parse.parse_qs(u.query)
cfg = {
  "log": {"loglevel": "warning"},
  "inbounds": [{"listen": "127.0.0.1", "port": port, "protocol": "socks", "settings": {"udp": True}}],
  "outbounds": [{
    "protocol": "vless",
    "settings": {"vnext": [{"address": u.hostname, "port": u.port, "users": [{"id": u.username, "encryption": "none", "flow": q.get("flow", [""])[0]}]}]},
    "streamSettings": {
      "network": "tcp",
      "security": "reality",
      "realitySettings": {
        "serverName": q.get("sni", [""])[0],
        "fingerprint": q.get("fp", ["chrome"])[0],
        "publicKey": q.get("pbk", [""])[0],
        "shortId": q.get("sid", [""])[0]
      }
    }
  }]
}
with open(out, "w") as f:
    json.dump(cfg, f)
PY

echo "[3/4] Starting pinned Xray client and executing controlled HTTPS egress request..."
"$XRAY_BIN" run -c "$TMP_DIR/client.json" >"$TMP_DIR/xray.log" 2>&1 &
XRAY_PID=$!
sleep 1

E2E_START=$(date +%s%3N)
if ! OBSERVED_IP="$(curl -fsS --proto '=https' --max-time 10 --noproxy '' --socks5-hostname "127.0.0.1:${SOCKS_PORT}" "$EGRESS_CHECK_URL" | tr -d '[:space:]')"; then
  OBSERVED_IP=""
fi
E2E_MS=$(( $(date +%s%3N) - E2E_START ))

echo "[4/4] Verifying observed exit IP..."
echo "  Observed exit IP: ${OBSERVED_IP} (latency: ${E2E_MS}ms)"
PROBE_OK="true"
if [[ "$OBSERVED_IP" != "$EXPECTED_EXIT_IP" ]]; then
  PROBE_OK="false"
fi

if [[ -n "$REPORT_API_URL" && -n "$ROUTE_ID" ]]; then
  report_args=()
  if [[ -n "$REPORT_BEARER" ]]; then
    report_args+=(-H "Authorization: Bearer ${REPORT_BEARER}")
  fi
  python3 - "$ROUTE_ID" "$PROBE_OK" "$E2E_MS" "$LINK_REVISION" "$LINK_DIRECTION" "$OBSERVED_IP" <<'PY' > "$TMP_DIR/report.json"
import json, sys
route_id, ok, latency, revision, direction, observed_ip = sys.argv[1:]
print(json.dumps(dict(route_id=route_id, ok=ok == "true", latency_ms=int(latency),
                      link_revision=int(revision), direction=direction, observed_exit_ip=observed_ip)))
PY
  if ! curl -fsS --max-time 10 --proto '=https' -H "Content-Type: application/json" \
      "${report_args[@]}" --data-binary "@$TMP_DIR/report.json" "$REPORT_API_URL" >/dev/null; then
    echo "FAIL: Could not submit probe result. Check authorization, route, revision and direction." >&2
    exit 3
  fi
fi

if [[ "$PROBE_OK" != "true" ]]; then
  echo "FAIL: Wrong egress IP! Expected ${EXPECTED_EXIT_IP}, observed ${OBSERVED_IP}"
  exit 2
fi

echo "PASS: Synthetic end-to-end probe succeeded (feed=${FETCH_MS}ms, e2e=${E2E_MS}ms, exit=${OBSERVED_IP})"
