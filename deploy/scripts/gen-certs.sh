#!/usr/bin/env bash
# Generates a private Certificate Authority + mTLS certificates with IP SANs (no domain needed!).
# Usage: ./gen-certs.sh <FRANCE_IP> <IRAN_IP>
set -euo pipefail

if [ "$#" -lt 2 ]; then
  echo "Usage: $0 <FRANCE_IP> <IRAN_IP>"
  exit 1
fi

FRANCE_IP="$1"
IRAN_IP="$2"

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
OUT_FR="${SCRIPT_DIR}/../france/certs"
OUT_IR="${SCRIPT_DIR}/../iran/certs"
TMP_DIR="$(mktemp -d)"
trap 'rm -rf "$TMP_DIR"' EXIT

mkdir -p "$OUT_FR" "$OUT_IR"

echo "[1/4] Generating Private Root CA..."
openssl req -x509 -newkey rsa:4096 -sha256 -days 3650 -nodes \
  -keyout "$TMP_DIR/ca.key" -out "$TMP_DIR/ca.crt" \
  -subj "/CN=AtlasVPN-Internal-CA"

echo "[2/4] Generating Control Plane Client Certificate..."
openssl req -newkey rsa:2048 -nodes \
  -keyout "$TMP_DIR/control-plane.key" -out "$TMP_DIR/control-plane.csr" \
  -subj "/CN=atlasvpn-control-plane"
openssl x509 -req -in "$TMP_DIR/control-plane.csr" \
  -CA "$TMP_DIR/ca.crt" -CAkey "$TMP_DIR/ca.key" -CAcreateserial \
  -out "$TMP_DIR/control-plane.crt" -days 3650 -sha256

gen_node_cert() {
  local NAME="$1"
  local IP="$2"
  local DEST="$3"
  cat > "$TMP_DIR/${NAME}.ext" <<EOF
subjectAltName = IP:${IP},IP:127.0.0.1
extendedKeyUsage = serverAuth
EOF
  openssl req -newkey rsa:2048 -nodes \
    -keyout "$DEST/node.key" -out "$TMP_DIR/${NAME}.csr" \
    -subj "/CN=atlasvpn-${NAME}"
  openssl x509 -req -in "$TMP_DIR/${NAME}.csr" \
    -CA "$TMP_DIR/ca.crt" -CAkey "$TMP_DIR/ca.key" -CAcreateserial \
    -out "$DEST/node.crt" -days 3650 -sha256 -extfile "$TMP_DIR/${NAME}.ext"
  cp "$TMP_DIR/ca.crt" "$DEST/ca.crt"
}

echo "[3/4] Generating France Exit Node Certificate (IP: $FRANCE_IP)..."
gen_node_cert "france" "$FRANCE_IP" "$OUT_FR"
cp "$TMP_DIR/control-plane.crt" "$TMP_DIR/control-plane.key" "$OUT_FR/"

echo "[4/4] Generating Iran Edge Node Certificate (IP: $IRAN_IP)..."
gen_node_cert "iran" "$IRAN_IP" "$OUT_IR"

chmod 600 "$OUT_FR"/*.key "$OUT_IR"/*.key
echo "Done! Certificates created in:"
echo "  France: $OUT_FR"
echo "  Iran:   $OUT_IR"
echo "Copy $OUT_IR to your Iran server's deploy/iran/certs/ directory."
