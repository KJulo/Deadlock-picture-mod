#!/usr/bin/env bash
# One-time setup of an Oracle Cloud Always Free VM (Ubuntu 24.04, arm64 or x86). Run from your PC:
#   ORACLE_HOST=ubuntu@1.2.3.4 make oracle-setup
# (it pipes this script to `sudo bash` on the VM). Safe to run again.
set -euo pipefail
[ "$(id -u)" = 0 ] || { echo "run as root (sudo)"; exit 1; }
USER_NAME="${SUDO_USER:-ubuntu}"
export DEBIAN_FRONTEND=noninteractive

# Oracle's Ubuntu images ship an iptables policy that REJECTs everything except SSH, on top of the
# VCN security list. Open 80/443 (443/udp = HTTP/3) in the saved rules and in the live table.
# Done BEFORE installing Docker so its own chains never end up in rules.v4.
echo "==> firewall: open 80/tcp, 443/tcp, 443/udp"
RULES=/etc/iptables/rules.v4
open_port() { # proto port
  local rule="-p $1 -m state --state NEW -m $1 --dport $2 -j ACCEPT"
  if [ -f "$RULES" ] && ! grep -qF -- "-A INPUT $rule" "$RULES"; then
    sed -i "0,/^-A INPUT -j REJECT/s//-A INPUT $rule\n&/" "$RULES"
  fi
  iptables -C INPUT $rule 2>/dev/null || iptables -I INPUT 1 $rule
}
open_port tcp 80
open_port tcp 443
open_port udp 443

echo "==> packages"
apt-get update -q
apt-get upgrade -yq
apt-get install -yq docker.io docker-compose-v2 docker-buildx rsync unattended-upgrades

# Rotate container logs, or a long-lived API fills the 47 GB boot volume over months.
echo "==> docker: log rotation"
mkdir -p /etc/docker
cat > /etc/docker/daemon.json <<'JSON'
{ "log-driver": "json-file", "log-opts": { "max-size": "10m", "max-file": "3" } }
JSON
systemctl enable --now docker
systemctl restart docker
usermod -aG docker "$USER_NAME"

# Security updates install themselves (Ubuntu's default, made explicit).
echo "==> unattended security upgrades"
cat > /etc/apt/apt.conf.d/20auto-upgrades <<'CONF'
APT::Periodic::Update-Package-Lists "1";
APT::Periodic::Unattended-Upgrade "1";
CONF

mkdir -p "/home/$USER_NAME/catmod"
chown "$USER_NAME:$USER_NAME" "/home/$USER_NAME/catmod"
echo "done. Next, from your PC: ORACLE_HOST=... API_DOMAIN=... ALLOWED_ORIGINS=... make deploy-oracle"
