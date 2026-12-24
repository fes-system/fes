#!/usr/bin/env bash
# Install the burst VM's monthly hour limit. Run on Powerboat, from a checkout.
# The VM counts its own hours and stops itself; Powerboat holds back the wake
# config on every caller while the month is over the limit.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
vm=${FES_BURST_HOST:-fes-gcp-burst}

tar -C "$here" -cf - burst_hours.py systemd/fes-burst-hours{,-shutdown}.service systemd/fes-burst-hours.timer |
  ssh -o BatchMode=yes "$vm" 'set -e
    d=$(mktemp -d); tar -C "$d" -xf -
    sudo install -D -m 0755 "$d/burst_hours.py" /usr/local/lib/fes/burst_hours.py
    sudo install -m 0644 "$d"/systemd/fes-burst-hours* /etc/systemd/system/
    rm -r "$d"
    sudo systemctl daemon-reload
    sudo systemctl enable --now fes-burst-hours.timer fes-burst-hours-shutdown.service
    sudo systemctl start fes-burst-hours.service
    python3 /usr/local/lib/fes/burst_hours.py status'

install -D -m 0755 "$here/burst_hours.py" "$HOME/.local/lib/fes-burst-hours/burst_hours.py"
mkdir -p "$HOME/.config/systemd/user"
install -m 0644 "$here"/systemd/fes-burst-hours-watch.* "$HOME/.config/systemd/user/"
systemctl --user daemon-reload
systemctl --user enable --now fes-burst-hours-watch.timer
systemctl --user start fes-burst-hours-watch.service
python3 "$HOME/.local/lib/fes-burst-hours/burst_hours.py" status
