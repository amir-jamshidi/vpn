#!/usr/bin/env bash
# Ubuntu 24.04 bootstrap script for both Iran Edge and Foreign Exit servers.
# Enables TCP BBR, installs Docker CE + Compose plugin, and configures UFW firewall.
set -euo pipefail

ROLE="${1:-}"
if [[ "$ROLE" != "france" && "$ROLE" != "iran" ]]; then
  echo "Usage: sudo $0 <france|iran>"
  exit 1
fi

echo "[1/4] Updating system and enabling TCP BBR..."
apt-get update -y
apt-get install -y ca-certificates curl gnupg ufw openssl

cat > /etc/sysctl.d/99-atlasvpn.conf <<EOF
net.core.default_qdisc = fq
net.ipv4.tcp_congestion_control = bbr
net.ipv4.tcp_fastopen = 3
net.ipv4.tcp_mtu_probing = 1
net.core.rmem_max = 16777216
net.core.wmem_max = 16777216
EOF
sysctl --system

# Prevent PMTUD blackholes on international/Iran datacenter routes
PRIMARY_IFACE=$(ip route get 1.1.1.1 | awk '{for(i=1;i<=NF;i++) if($i=="dev") print $(i+1)}' | head -1)
if [[ -n "$PRIMARY_IFACE" ]]; then
  ip link set dev "$PRIMARY_IFACE" mtu 1380 || true
  iptables -t mangle -C POSTROUTING -p tcp --tcp-flags SYN,RST SYN -j TCPMSS --clamp-mss-to-pmtu 2>/dev/null || \
    iptables -t mangle -A POSTROUTING -p tcp --tcp-flags SYN,RST SYN -j TCPMSS --clamp-mss-to-pmtu
fi

echo "[2/4] Installing Docker CE & Docker Compose..."
if ! command -v docker >/dev/null 2>&1; then
  curl -fsSL https://get.docker.com | sh
  systemctl enable --now docker
fi

echo "[3/4] Configuring UFW Firewall for role: $ROLE..."
ufw default deny incoming
ufw default allow outgoing
ufw allow 22/tcp comment 'SSH default'
# Detect custom SSH ports from sshd_config so we never lock ourselves out
for sshp in $(grep -E '^\s*Port\s+[0-9]+' /etc/ssh/sshd_config /etc/ssh/sshd_config.d/*.conf 2>/dev/null | awk '{print $2}' | sort -u); do
  ufw allow "${sshp}/tcp" comment 'SSH custom'
done
if [[ -n "${SSH_PORT:-}" ]]; then
  ufw allow "${SSH_PORT}/tcp" comment 'SSH explicit'
fi
ufw allow 443/tcp comment 'Xray VLESS Reality'
ufw allow 8443/tcp comment 'AtlasVPN Node Agent mTLS'

if [[ "$ROLE" == "france" ]]; then
  ufw allow 8080/tcp comment 'AtlasVPN Admin Panel'
  ufw allow 2087/tcp comment 'AtlasVPN Trojan TLS Backbone'
else
  ufw allow 2096/tcp comment 'AtlasVPN Public Sub Proxy'
fi

ufw --force enable
echo "[4/4] Ubuntu 24.04 setup complete for $ROLE!"
