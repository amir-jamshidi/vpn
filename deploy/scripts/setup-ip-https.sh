#!/usr/bin/env bash
# Issues and renews a publicly trusted Let's Encrypt short-lived IP SAN certificate (160h)
# using Certbot 5.4+ webroot HTTP-01 on TCP 80 (P0-02).
#
# Usage:
#   sudo ./setup-ip-https.sh <PUBLIC_IP> --staging    # First prove staging issuance
#   sudo ./setup-ip-https.sh <PUBLIC_IP>              # Then issue production IP cert
set -euo pipefail

if [ "$#" -lt 1 ]; then
  echo "Usage: $0 <PUBLIC_IP> [--staging]"
  exit 1
fi

PUBLIC_IP="$1"
STAGING_FLAG=""
CERT_NAME="atlas-ip"
if [[ "${2:-}" == "--staging" ]]; then
  STAGING_FLAG="--staging"
  CERT_NAME="atlas-ip-staging"
  echo "WARNING: Issuing a STAGING certificate. Never distribute staging certificates to customers!"
fi

WEBROOT="${ACME_WEBROOT_DIR:-/var/www/atlas-acme}"
COMPOSE_DIR="${COMPOSE_DIR:-/opt/atlasvpn/deploy/iran}"
EMAIL="${ACME_EMAIL:-}"

mkdir -p "$WEBROOT/.well-known/acme-challenge"
chmod 755 "$WEBROOT"

if ! command -v certbot >/dev/null 2>&1; then
  echo "ERROR: certbot 5.4+ is required (install via snap: snap install --classic certbot)."
  exit 1
fi

EMAIL_ARG="--register-unsafely-without-email"
if [[ -n "$EMAIL" ]]; then
  EMAIL_ARG="--email ${EMAIL}"
fi

# Deploy hook reloads Caddy after each successful renewal
HOOK_SCRIPT="/etc/letsencrypt/renewal-hooks/deploy/reload-atlas-caddy.sh"
mkdir -p "$(dirname "$HOOK_SCRIPT")"
cat > "$HOOK_SCRIPT" <<EOF
#!/usr/bin/env bash
set -euo pipefail
if docker ps --format '{{.Names}}' | grep -q 'sub-proxy'; then
  CID=\$(docker ps --filter 'name=sub-proxy' -q | head -1)
  docker exec "\$CID" caddy reload --config /etc/caddy/Caddyfile
fi
EOF
chmod 755 "$HOOK_SCRIPT"

echo "Requesting short-lived IP certificate for ${PUBLIC_IP} via HTTP-01 webroot ${WEBROOT}..."
certbot certonly \
  --non-interactive \
  --agree-tos \
  $EMAIL_ARG \
  $STAGING_FLAG \
  --webroot -w "$WEBROOT" \
  --preferred-profile shortlived \
  --ip-address "$PUBLIC_IP" \
  --cert-name "$CERT_NAME" \
  --keep-until-expiring

# Install twice-daily renewal + TLS probe systemd timer (or cron fallback)
if [[ -z "$STAGING_FLAG" ]]; then
  cat > /etc/cron.d/atlasvpn-acme-renew <<EOF
# Check Let's Encrypt short-lived IP certificate twice daily and probe served chain
17 */12 * * * root certbot renew --quiet --deploy-hook ${HOOK_SCRIPT}
45 */6 * * * root ${COMPOSE_DIR}/../scripts/check-tls-cert.sh ${PUBLIC_IP} 2096 || logger -t atlasvpn-tls -p daemon.err "TLS cert probe alert for ${PUBLIC_IP}"
EOF
  chmod 644 /etc/cron.d/atlasvpn-acme-renew
  echo "Installed twice-daily renewal and 6-hour TLS probe cron jobs."
fi

echo "Certificate stored under /etc/letsencrypt/live/${CERT_NAME}/"
echo "Verify served certificate with: bash deploy/scripts/check-tls-cert.sh ${PUBLIC_IP} 2096"
