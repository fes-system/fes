#!/usr/bin/env bash
# Set up a rented Ubuntu 24.04 server as a FES build host. Run as root on the
# server. Both steps are safe to run again. See docs/hetzner-build-host.md.
#
#   provision.sh base    packages, build user, key-only SSH, firewall, Tailscale
#   provision.sh lock    from the build user's login: turn root login off
set -euo pipefail

BUILD_USER="${BUILD_USER:-deano}"
wan=$(ip -4 route show default | awk '{print $5; exit}')
[ "$(id -u)" -eq 0 ] || { echo "run as root" >&2; exit 1; }

base() {
  [ -s /root/.ssh/authorized_keys ] || { echo "no SSH key for root; add one before passwords are turned off" >&2; exit 1; }
  export DEBIAN_FRONTEND=noninteractive
  apt-get update
  # The same build packages as fes-gcp-burst (scripts/gcp-burst/provision-cloud-shell.sh).
  apt-get install -y \
    autoconf bison flex g++ gcc g++-14 gcc-14 make cmake help2man libfl-dev zlib1g-dev \
    strace binutils mtools yosys ripgrep jq git curl rsync tmux python3 python3-venv \
    libtcmalloc-minimal4 libncurses6 libxtst6 libxi6 libfreetype6 libsm6 libxrender1 \
    libglib2.0-0 libxext6 libx11-6 locales ca-certificates ufw unattended-upgrades
  # What `make toolchain-check` asks for on top of those, to build the pinned Yosys here.
  apt-get install -y \
    build-essential ninja-build perl pkg-config python3-dev libboost-dev \
    libboost-filesystem-dev libboost-iostreams-dev libboost-program-options-dev \
    libboost-thread-dev libeigen3-dev libffi-dev libftdi1-dev liblzma-dev \
    libreadline-dev libusb-1.0-0-dev tcl-dev
  locale-gen en_US.UTF-8

  id "$BUILD_USER" >/dev/null 2>&1 || adduser --disabled-password --gecos "" "$BUILD_USER"
  home=$(getent passwd "$BUILD_USER" | cut -d: -f6)
  install -d -m 0700 -o "$BUILD_USER" -g "$BUILD_USER" "$home/.ssh" "$home/.altera.quartus"
  touch "$home/.ssh/authorized_keys"
  sort -u /root/.ssh/authorized_keys "$home/.ssh/authorized_keys" -o "$home/.ssh/authorized_keys"
  chown "$BUILD_USER:$BUILD_USER" "$home/.ssh/authorized_keys"
  chmod 0600 "$home/.ssh/authorized_keys"
  # The prune timer installer needs passwordless sudo, as on fes-gcp-burst.
  echo "$BUILD_USER ALL=(ALL) NOPASSWD:ALL" > /etc/sudoers.d/90-fes-build
  chmod 0440 /etc/sudoers.d/90-fes-build
  visudo -cf /etc/sudoers.d/90-fes-build

  cat > /etc/ssh/sshd_config.d/00-fes.conf <<'SSH'
PasswordAuthentication no
KbdInteractiveAuthentication no
PermitRootLogin prohibit-password
SSH
  sshd -t
  systemctl reload ssh 2>/dev/null || systemctl restart ssh

  install -d -o "$BUILD_USER" -g "$BUILD_USER" /data /data/altera_pro /data/projects \
    /data/projects/fes-quartus /data/projects/fes-sim /data/fes-vendor /data/fes-verilator \
    /data/fes-verilator-build "$home/intelFPGA_lite" "$home/fes-toolchain-cache"

  ufw default deny incoming
  ufw default allow outgoing
  ufw allow OpenSSH
  # Tailscale probes its peers' home addresses. Sent out of the public port,
  # that looks like a network scan to the hosting company.
  for net in 10.0.0.0/8 172.16.0.0/12 192.168.0.0/16; do
    ufw deny out on "$wan" to "$net"
  done
  ufw --force enable

  command -v tailscale >/dev/null 2>&1 || curl -fsSL https://tailscale.com/install.sh | sh
  install -m 0755 -o "$BUILD_USER" -g "$BUILD_USER" "$0" "$home/provision.sh"
  echo "Next: log in as $BUILD_USER and run: sudo ./provision.sh lock"
  echo "NIC ID for the Altera licence: $(tr -d ':' < "/sys/class/net/$wan/address")"
}

lock() {
  # Only from the build user's own login: that proves root is no longer needed.
  [ "${SUDO_USER:-}" = "$BUILD_USER" ] || { echo "run as: ssh $BUILD_USER@SERVER sudo ./provision.sh lock" >&2; exit 1; }
  echo "PermitRootLogin no" > /etc/ssh/sshd_config.d/00-fes-root.conf
  sed -i '/^PermitRootLogin/d' /etc/ssh/sshd_config.d/00-fes.conf
  sshd -t
  systemctl reload ssh 2>/dev/null || systemctl restart ssh
  sshd -T | grep -E '^(permitrootlogin|passwordauthentication|kbdinteractiveauthentication)'
}

case "${1:-}" in
  base) base ;;
  lock) lock ;;
  *) sed -n '2,7p' "$0" >&2; exit 2 ;;
esac
