#!/usr/bin/env bash
# Generates scoped internal mTLS certificates with IP SANs and short-lived leaves (P0-03).
# - Separates CA private key into a protected directory (never mounted into containers).
# - Separates management (control-plane, exit-node, edge-node), bridge (exit bridge), and origin/sub-proxy certs.
# - Supports --rotate to overlap old and new CA certificates in ca.crt during zero-downtime CA rotation.
#
# Usage:
#   ./gen-certs.sh <FRANCE_IP> <IRAN_IP>
#   ./gen-certs.sh <FRANCE_IP> <IRAN_IP> --rotate
set -euo pipefail

if [ "$#" -lt 2 ]; then
  echo "Usage: $0 <FRANCE_IP> <IRAN_IP> [--rotate]"
  exit 1
fi

FRANCE_IP="$1"
IRAN_IP="$2"
ROTATE="${3:-}"
LEAF_DAYS="${LEAF_DAYS:-90}"
CA_DAYS="${CA_DAYS:-1095}"

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
CA_DIR="${CA_DIR:-${SCRIPT_DIR}/../france/ca-private}"
OUT_FR="${SCRIPT_DIR}/../france/certs"
OUT_IR="${SCRIPT_DIR}/../iran/certs"
TMP_DIR="$(mktemp -d)"
trap 'rm -rf "$TMP_DIR"' EXIT

umask 077
mkdir -p "$CA_DIR" \
  "$OUT_FR/ca" "$OUT_FR/control-plane" "$OUT_FR/exit-node" "$OUT_FR/bridge" "$OUT_FR/origin" "$OUT_FR/link" \
  "$OUT_IR/ca" "$OUT_IR/edge-node" "$OUT_IR/sub-proxy" "$OUT_IR/link"
chmod 700 "$CA_DIR"

OLD_CA_PEM=""
if [[ "$ROTATE" == "--rotate" && -f "$CA_DIR/ca.crt" ]]; then
  echo "[0/6] Archiving previous CA for overlapping trust bundle..."
  cp "$CA_DIR/ca.crt" "$TMP_DIR/prev-ca.crt"
  OLD_CA_PEM="$TMP_DIR/prev-ca.crt"
  rm -f "$CA_DIR/ca.key" "$CA_DIR/ca.crt" "$CA_DIR/ca.srl"
fi

if [[ ! -f "$CA_DIR/ca.key" || ! -f "$CA_DIR/ca.crt" ]]; then
  echo "[1/6] Generating Protected Internal Root CA (valid ${CA_DAYS}d)..."
  openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -sha256 -days "$CA_DAYS" -nodes \
    -keyout "$CA_DIR/ca.key" -out "$CA_DIR/ca.crt" \
    -subj "/CN=AtlasVPN-Internal-CA"
  chmod 600 "$CA_DIR/ca.key"
else
  echo "[1/6] Reusing existing Internal Root CA from $CA_DIR..."
fi

# Build CA trust bundle (new CA + previous CA if rotating)
if [[ -n "$OLD_CA_PEM" ]]; then
  cat "$CA_DIR/ca.crt" "$OLD_CA_PEM" > "$TMP_DIR/ca-bundle.crt"
else
  cp "$CA_DIR/ca.crt" "$TMP_DIR/ca-bundle.crt"
fi
cp "$TMP_DIR/ca-bundle.crt" "$OUT_FR/ca/ca.crt"
cp "$TMP_DIR/ca-bundle.crt" "$OUT_IR/ca/ca.crt"

issue_client_cert() {
  local NAME="$1"
  local DEST_CRT="$2"
  local DEST_KEY="$3"
  cat > "$TMP_DIR/${NAME}.ext" <<EOF
basicConstraints = CA:FALSE
keyUsage = digitalSignature
extendedKeyUsage = clientAuth
EOF
  openssl req -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes \
    -keyout "$DEST_KEY" -out "$TMP_DIR/${NAME}.csr" \
    -subj "/CN=atlasvpn-${NAME}"
  openssl x509 -req -in "$TMP_DIR/${NAME}.csr" \
    -CA "$CA_DIR/ca.crt" -CAkey "$CA_DIR/ca.key" -CAcreateserial \
    -out "$DEST_CRT" -days "$LEAF_DAYS" -sha256 -extfile "$TMP_DIR/${NAME}.ext"
  chmod 600 "$DEST_KEY"
}

issue_server_cert() {
  local NAME="$1"
  local IP="$2"
  local DEST_CRT="$3"
  local DEST_KEY="$4"
  cat > "$TMP_DIR/${NAME}.ext" <<EOF
basicConstraints = CA:FALSE
keyUsage = digitalSignature, keyEncipherment
extendedKeyUsage = serverAuth
subjectAltName = IP:${IP},IP:127.0.0.1
EOF
  openssl req -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes \
    -keyout "$DEST_KEY" -out "$TMP_DIR/${NAME}.csr" \
    -subj "/CN=atlasvpn-${NAME}"
  openssl x509 -req -in "$TMP_DIR/${NAME}.csr" \
    -CA "$CA_DIR/ca.crt" -CAkey "$CA_DIR/ca.key" -CAcreateserial \
    -out "$DEST_CRT" -days "$LEAF_DAYS" -sha256 -extfile "$TMP_DIR/${NAME}.ext"
  chmod 600 "$DEST_KEY"
}

echo "[2/6] Issuing Control Plane mTLS client cert (${LEAF_DAYS}d)..."
issue_client_cert "control-plane" "$OUT_FR/control-plane/control-plane.crt" "$OUT_FR/control-plane/control-plane.key"

echo "[3/6] Issuing France Exit Agent cert + separate Bridge cert (IP: $FRANCE_IP)..."
issue_server_cert "exit-agent" "$FRANCE_IP" "$OUT_FR/exit-node/node.crt" "$OUT_FR/exit-node/node.key"
issue_server_cert "exit-bridge" "$FRANCE_IP" "$OUT_FR/bridge/bridge.crt" "$OUT_FR/bridge/bridge.key"

echo "[4/6] Issuing France Public-Only Origin cert (IP: $FRANCE_IP)..."
issue_server_cert "france-origin" "$FRANCE_IP" "$OUT_FR/origin/origin.crt" "$OUT_FR/origin/origin.key"

echo "[5/6] Issuing Iran Edge Agent cert (IP: $IRAN_IP)..."
issue_server_cert "iran-edge" "$IRAN_IP" "$OUT_IR/edge-node/node.crt" "$OUT_IR/edge-node/node.key"

echo "[6/7] Issuing Iran Sub-Proxy mTLS client cert..."
issue_client_cert "iran-sub-proxy" "$OUT_IR/sub-proxy/sub-proxy.crt" "$OUT_IR/sub-proxy/sub-proxy.key"

echo "[7/7] Generating Dedicated Link Trust Domain (offline Link CA + bidirectional edge/exit link leaves)..."
OLD_LINK_CA=""
if [[ "$ROTATE" == "--rotate" && -f "$CA_DIR/link-ca.crt" ]]; then
  cp "$CA_DIR/link-ca.crt" "$TMP_DIR/prev-link-ca.crt"
  OLD_LINK_CA="$TMP_DIR/prev-link-ca.crt"
  rm -f "$CA_DIR/link-ca.key" "$CA_DIR/link-ca.crt" "$CA_DIR/link-ca.srl"
fi
if [[ ! -f "$CA_DIR/link-ca.key" || ! -f "$CA_DIR/link-ca.crt" ]]; then
  openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -sha256 -days "$CA_DAYS" -nodes \
    -keyout "$CA_DIR/link-ca.key" -out "$CA_DIR/link-ca.crt" \
    -subj "/CN=AtlasVPN-Link-CA"
  chmod 600 "$CA_DIR/link-ca.key"
fi
if [[ -n "$OLD_LINK_CA" ]]; then
  cat "$CA_DIR/link-ca.crt" "$OLD_LINK_CA" > "$TMP_DIR/link-ca-bundle.crt"
else
  cp "$CA_DIR/link-ca.crt" "$TMP_DIR/link-ca-bundle.crt"
fi
cp "$TMP_DIR/link-ca-bundle.crt" "$OUT_FR/link/link-ca.crt"
cp "$TMP_DIR/link-ca-bundle.crt" "$OUT_IR/link/link-ca.crt"

issue_link_peer_cert() {
  local NAME="$1"
  local IP="$2"
  local DEST_CRT="$3"
  local DEST_KEY="$4"
  cat > "$TMP_DIR/${NAME}.ext" <<EOF
basicConstraints = CA:FALSE
keyUsage = digitalSignature
extendedKeyUsage = serverAuth, clientAuth
subjectAltName = IP:${IP},IP:127.0.0.1
EOF
  openssl req -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes \
    -keyout "$DEST_KEY" -out "$TMP_DIR/${NAME}.csr" \
    -subj "/CN=atlasvpn-link-${NAME}"
  openssl x509 -req -in "$TMP_DIR/${NAME}.csr" \
    -CA "$CA_DIR/link-ca.crt" -CAkey "$CA_DIR/link-ca.key" -CAcreateserial \
    -out "$DEST_CRT" -days "$LEAF_DAYS" -sha256 -extfile "$TMP_DIR/${NAME}.ext"
  chmod 600 "$DEST_KEY"
}
issue_link_peer_cert "exit" "$FRANCE_IP" "$OUT_FR/link/link.crt" "$OUT_FR/link/link.key"
issue_link_peer_cert "edge" "$IRAN_IP" "$OUT_IR/link/link.crt" "$OUT_IR/link/link.key"

echo "Done! Scoped certificates created (leaf validity: ${LEAF_DAYS} days):"
echo "  CA private keys (KEEP OFF CONTAINERS): $CA_DIR/{ca.key,link-ca.key}"
echo "  France mounts: $OUT_FR/{ca,control-plane,exit-node,bridge,origin,link}"
echo "  Iran mounts:   $OUT_IR/{ca,edge-node,sub-proxy,link}"
echo "Copy $OUT_IR to your Iran server's deploy/iran/certs/ directory."
