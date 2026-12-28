#!/usr/bin/env bash
# Hardened Ubuntu 24.04 bootstrap script for France Control Plane/Exit and Iran Edge servers (P0-03 & P1-10).
# - Removes broad openings for 8080, 8443, 2087, and 8444.
# - Enforces source IP restrictions in BOTH UFW and DOCKER-USER iptables chain.
# - Does NOT force host-wide MTU 1380 unless FORCE_MTU is explicitly specified after path MTU testing.
#
# Examples:
#   sudo CONTROL_PLANE_IP=198.51.100.10 EDGE_NODE_IPS="203.0.113.20" ADMIN_ALLOW_CIDR="192.0.2.5/32" ./setup-ubuntu24.sh france
#   sudo CONTROL_PLANE_IP=198.51.100.10 ./setup-ubuntu24.sh iran
set -euo pipefail

ROLE="${1:-}"
if [[ "$ROLE" != "france" && "$ROLE" != "iran" ]]; then
  echo "Usage: sudo $0 <france|iran>"
  exit 1
fi

CONTROL_PLANE_IP="${CONTROL_PLANE_IP:-}"
EDGE_NODE_IPS="${EDGE_NODE_IPS:-}"
EXIT_NODE_IPS="${EXIT_NODE_IPS:-}"
ADMIN_ALLOW_CIDR="${ADMIN_ALLOW_CIDR:-}"
SUB_HTTPS_PORT="${SUB_HTTPS_PORT:-2096}"
EXTRA_ROUTE_PORTS="${EXTRA_ROUTE_PORTS:-}"     # Comma-separated explicit VLESS route ports, e.g. "2053,2083"
FORWARD_TUNNEL_PORTS="${FORWARD_TUNNEL_PORTS:-}" # Comma-separated exit carrier ports (e.g. "19443/tcp,19445/udp")
REVERSE_TUNNEL_PORTS="${REVERSE_TUNNEL_PORTS:-}" # Comma-separated edge reverse carrier ports (restricted to EXIT_NODE_IPS)

echo "[1/5] Updating system and enabling TCP BBR + PMTUD..."
apt-get update -y
apt-get install -y ca-certificates curl gnupg ufw openssl iptables-persistent

cat > /etc/sysctl.d/99-atlasvpn.conf <<EOF
net.core.default_qdisc = fq
net.ipv4.tcp_congestion_control = bbr
net.ipv4.tcp_fastopen = 3
net.ipv4.tcp_mtu_probing = 1
net.core.rmem_max = 16777216
net.core.wmem_max = 16777216
EOF
sysctl --system

# Only apply explicit MTU override if operator explicitly measured and requested FORCE_MTU (P1-10)
if [[ -n "${FORCE_MTU:-}" ]]; then
  PRIMARY_IFACE=$(ip route get 1.1.1.1 | awk '{for(i=1;i<=NF;i++) if($i=="dev") print $(i+1)}' | head -1)
  if [[ -n "$PRIMARY_IFACE" ]]; then
    echo "Applying explicit FORCE_MTU=${FORCE_MTU} on ${PRIMARY_IFACE}..."
    ip link set dev "$PRIMARY_IFACE" mtu "$FORCE_MTU"
  fi
fi

echo "[2/5] Installing Docker CE & Docker Compose..."
if ! command -v docker >/dev/null 2>&1; then
  curl -fsSL https://get.docker.com | sh
  systemctl enable --now docker
fi

echo "[3/5] Configuring strict UFW firewall for role: $ROLE..."
ufw default deny incoming
ufw default allow outgoing
ufw allow 22/tcp comment 'SSH default'
for sshp in $(grep -E '^\s*Port\s+[0-9]+' /etc/ssh/sshd_config /etc/ssh/sshd_config.d/*.conf 2>/dev/null | awk '{print $2}' | sort -u); do
  ufw allow "${sshp}/tcp" comment 'SSH custom'
done
if [[ -n "${SSH_PORT:-}" ]]; then
  ufw allow "${SSH_PORT}/tcp" comment 'SSH explicit'
fi

# Restrict 8443 (Node Agent mTLS) strictly to Control Plane IP (or loopback on France)
if [[ -n "$CONTROL_PLANE_IP" ]]; then
  ufw allow from "$CONTROL_PLANE_IP" to any port 8443 proto tcp comment 'AtlasVPN Agent mTLS (control plane)'
fi

if [[ "$ROLE" == "france" ]]; then
  # Admin panel (8080) stays private on 127.0.0.1 by default; only allow explicit ADMIN_ALLOW_CIDR if set.
  if [[ -n "$ADMIN_ALLOW_CIDR" ]]; then
    ufw allow from "$ADMIN_ALLOW_CIDR" to any port 8080 proto tcp comment 'AtlasVPN Admin Panel (restricted)'
  fi
  # Restrict Trojan/TLS backbone (2087) and mTLS public origin (8444) strictly to authorized Iran Edge IPs.
  IFS=',' read -ra EDGES <<< "$EDGE_NODE_IPS"
  for edge_ip in "${EDGES[@]}"; do
    edge_ip="$(echo "$edge_ip" | xargs)"
    if [[ -n "$edge_ip" ]]; then
      ufw allow from "$edge_ip" to any port 2087 proto tcp comment 'AtlasVPN Bridge (authorized edge)'
      ufw allow from "$edge_ip" to any port 8444 proto tcp comment 'AtlasVPN Origin mTLS (authorized edge)'
      # Optional peer-restricted forward tunnel carrier listeners on Exit
      IFS=',' read -ra FPORTS <<< "$FORWARD_TUNNEL_PORTS"
      for fp in "${FPORTS[@]}"; do
        fp="$(echo "$fp" | xargs)"
        if [[ -n "$fp" ]]; then
          p_num="${fp%%/*}"
          p_proto="${fp##*/}"
          [[ "$p_proto" == "$p_num" ]] && p_proto="tcp"
          ufw allow from "$edge_ip" to any port "$p_num" proto "$p_proto" comment "AtlasVPN Forward Carrier (${fp})"
        fi
      done
    fi
  done
else
  # Iran Edge: public REALITY listener (443), ACME HTTP-01 (80), and Public Sub HTTPS (default 2096)
  ufw allow 443/tcp comment 'Xray VLESS REALITY primary'
  ufw allow 80/tcp comment 'ACME HTTP-01 challenge only'
  ufw allow "${SUB_HTTPS_PORT}/tcp" comment 'AtlasVPN Public Sub HTTPS'

  IFS=',' read -ra PORTS <<< "$EXTRA_ROUTE_PORTS"
  for rp in "${PORTS[@]}"; do
    rp="$(echo "$rp" | xargs)"
    if [[ "$rp" =~ ^[0-9]+$ ]] && (( rp >= 1 && rp <= 65535 )); then
      ufw allow "${rp}/tcp" comment "Xray VLESS REALITY route ${rp}"
    fi
  done

  # Optional peer-restricted reverse/automatic tunnel carrier listeners on Iran Edge (ONLY from authorized EXIT_NODE_IPS!)
  IFS=',' read -ra EXITS <<< "$EXIT_NODE_IPS"
  for exit_ip in "${EXITS[@]}"; do
    exit_ip="$(echo "$exit_ip" | xargs)"
    if [[ -n "$exit_ip" ]]; then
      IFS=',' read -ra RPORTS <<< "$REVERSE_TUNNEL_PORTS"
      for rp in "${RPORTS[@]}"; do
        rp="$(echo "$rp" | xargs)"
        if [[ -n "$rp" ]]; then
          p_num="${rp%%/*}"
          p_proto="${rp##*/}"
          [[ "$p_proto" == "$p_num" ]] && p_proto="tcp"
          ufw allow from "$exit_ip" to any port "$p_num" proto "$p_proto" comment "AtlasVPN Reverse Carrier (${rp})"
        fi
      done
    fi
  done
fi

ufw --force enable

echo "[4/5] Hardening DOCKER-USER chain so Docker port publishing cannot bypass UFW..."
PRIMARY_IFACE=$(ip route get 1.1.1.1 | awk '{for(i=1;i<=NF;i++) if($i=="dev") print $(i+1)}' | head -1)
if [[ -n "$PRIMARY_IFACE" && "$ROLE" == "france" ]]; then
  # Ensure 8444 published by Docker is only reachable from authorized EDGE_NODE_IPS
  iptables -N DOCKER-USER 2>/dev/null || true
  iptables -F DOCKER-USER
  iptables -A DOCKER-USER -m conntrack --ctstate RELATED,ESTABLISHED -j RETURN
  IFS=',' read -ra EDGES <<< "$EDGE_NODE_IPS"
  for edge_ip in "${EDGES[@]}"; do
    edge_ip="$(echo "$edge_ip" | xargs)"
    if [[ -n "$edge_ip" ]]; then
      iptables -A DOCKER-USER -i "$PRIMARY_IFACE" -s "$edge_ip" -p tcp --dport 8444 -j RETURN
    fi
  done
  iptables -A DOCKER-USER -i "$PRIMARY_IFACE" -p tcp --dport 8444 -j DROP
  iptables -A DOCKER-USER -j RETURN
  netfilter-persistent save || true
fi

echo "[5/5] Ubuntu 24.04 hardened setup complete for $ROLE!"
echo "Reminder: Verify listeners and firewall with: ss -tulpn && ufw status verbose && iptables -L DOCKER-USER -n -v"
