#!/usr/bin/env bash
# Install fes-quartus-prune.timer on fes-gcp-burst.
#
# Copies the Quartus job modules and the unit files, then enables the timer
# as the SSH user so prune reads that user's ~/.config/fes/quartus-pool.toml.
# Needs passwordless sudo on the host. --dry-run prints the action and stops.
#
#   bash scripts/gcp-burst/install-quartus-prune-timer.sh [--dry-run] [HOST]
set -euo pipefail

HOST="fes-gcp-burst"
DRY_RUN=0
POSITIONALS=0

usage() {
  echo "usage: install-quartus-prune-timer.sh [--dry-run] [HOST]" >&2
}

while [ $# -gt 0 ]; do
  case "$1" in
    --dry-run) DRY_RUN=1; shift ;;
    --help|-h) usage; exit 0 ;;
    --) shift; break ;;
    -*)
      echo "install-quartus-prune-timer: unknown option: $1" >&2
      usage
      exit 2
      ;;
    *)
      POSITIONALS=$((POSITIONALS + 1))
      if [ "$POSITIONALS" -gt 1 ]; then
        echo "install-quartus-prune-timer: only one host argument is accepted" >&2
        usage
        exit 2
      fi
      HOST=$1
      shift
      ;;
  esac
done

REPO_ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
if [ "$DRY_RUN" -eq 1 ]; then
  echo "dry-run: would install fes-quartus-prune.timer on $HOST"
  exit 0
fi

STAGE="fes-quartus-prune-stage"
ssh -o BatchMode=yes -o ConnectTimeout=10 "$HOST" "rm -rf ~/$STAGE && mkdir -p ~/$STAGE/scripts ~/$STAGE/units"
rsync -a \
  "$REPO_ROOT/sources/misteross/scripts/quartus_jobs.py" \
  "$REPO_ROOT/sources/misteross/scripts/quartus_tools.py" \
  "$REPO_ROOT/sources/misteross/scripts/quartus_workloads.py" \
  "$REPO_ROOT/sources/misteross/scripts/gcp_burst.py" \
  "$REPO_ROOT/sources/misteross/scripts/quartus-workload-measurements.toml" \
  "$HOST:~/$STAGE/scripts/"
rsync -a \
  "$REPO_ROOT/scripts/gcp-burst/systemd/fes-quartus-prune.service" \
  "$REPO_ROOT/scripts/gcp-burst/systemd/fes-quartus-prune.timer" \
  "$HOST:~/$STAGE/units/"

remote_user="$(ssh -o BatchMode=yes "$HOST" whoami)"
ssh -o BatchMode=yes "$HOST" "sudo -n bash -s -- $(printf '%q' "$remote_user")" <<'REMOTE'
set -euo pipefail
user=$1
if [ -z "$user" ] || [ "$user" = root ]; then
  echo "install-quartus-prune-timer: refusing to run the timer as root" >&2
  exit 1
fi
home="$(getent passwd "$user" | cut -d: -f6)"
stage="$home/fes-quartus-prune-stage"
install -d -m 0755 /usr/local/lib/fes/misteross/scripts
install -m 0644 "$stage/scripts/quartus_jobs.py" \
  "$stage/scripts/quartus_tools.py" \
  "$stage/scripts/quartus_workloads.py" \
  "$stage/scripts/gcp_burst.py" \
  "$stage/scripts/quartus-workload-measurements.toml" \
  /usr/local/lib/fes/misteross/scripts/
install -m 0644 "$stage/units/fes-quartus-prune.service" /etc/systemd/system/fes-quartus-prune.service
install -m 0644 "$stage/units/fes-quartus-prune.timer" /etc/systemd/system/fes-quartus-prune.timer
install -d /etc/systemd/system/fes-quartus-prune.service.d
printf '[Service]\nUser=%s\n' "$user" > /etc/systemd/system/fes-quartus-prune.service.d/user.conf
systemctl daemon-reload
systemctl enable --now fes-quartus-prune.timer
rm -rf "$stage"
echo "fes-quartus-prune.timer enabled for $user"
REMOTE
