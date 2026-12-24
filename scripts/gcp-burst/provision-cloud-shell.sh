#!/usr/bin/env bash
# Provision the on-demand FES Google Cloud burst host (`fes-gcp-burst`) and a
# least-privilege wake-only service account. Designed to be pasted or run
# directly inside Google Cloud Shell.
#
# Defaults to Frankfurt (europe-west3-a), the closest C3D region to Sofia, BG.
# Override defaults with environment variables if desired:
#   PROJECT_ID=my-project ZONE=europe-west3-a bash provision-cloud-shell.sh
set -euo pipefail

INSTANCE="${INSTANCE:-fes-gcp-burst}"
if [ "$INSTANCE" != "fes-gcp-burst" ]; then
  echo "ERROR: INSTANCE must be 'fes-gcp-burst' (got '$INSTANCE')." >&2
  echo "FES Quartus lease pools (quartus_tools.py), quartus_jobs.py, and sim_jobs.py" >&2
  echo "all key on the fixed burst host identity 'fes-gcp-burst'." >&2
  exit 1
fi
ZONE="${ZONE:-europe-west3-a}"
REGION="${ZONE%-*}"
NETWORK="${NETWORK:-default}"
MACHINE_TYPE="${MACHINE_TYPE:-c3d-standard-16}"
DISK_SIZE="${DISK_SIZE:-400GB}"
DISK_TYPE="${DISK_TYPE:-pd-balanced}"
SA_NAME="${SA_NAME:-fes-burst-waker}"
ROLE_ID="${ROLE_ID:-fesBurstWaker}"

PROJECT_ID="${PROJECT_ID:-$(gcloud config get-value project 2>/dev/null || true)}"
if [ -z "$PROJECT_ID" ] || [ "$PROJECT_ID" = "(unset)" ]; then
  echo "ERROR: No active Google Cloud project is selected." >&2
  echo "Select a project in the top-left bar of Cloud Console, or run:" >&2
  echo "  gcloud config set project YOUR_PROJECT_ID" >&2
  exit 1
fi

echo "==> Project:      $PROJECT_ID"
echo "==> Instance:     $INSTANCE ($MACHINE_TYPE, $DISK_SIZE $DISK_TYPE, private IP via Cloud NAT)"
echo "==> Zone/Region:  $ZONE ($REGION)"

gcloud config set project "$PROJECT_ID" --quiet

echo "==> Checking billing link..."
BILLING_ENABLED=$(gcloud billing projects describe "$PROJECT_ID" --format='value(billingEnabled)' 2>/dev/null || echo "")
if [ "$BILLING_ENABLED" != "True" ]; then
  echo "ERROR: Billing is not enabled on project $PROJECT_ID." >&2
  echo "Link your billing account at https://console.cloud.google.com/billing/linkedaccount?project=$PROJECT_ID" >&2
  exit 1
fi

echo "==> Enabling Compute Engine, IAM, and IAP APIs (first run can take ~60s)..."
gcloud services enable compute.googleapis.com iam.googleapis.com iap.googleapis.com --project="$PROJECT_ID"

echo "==> Ensuring Cloud Router + Cloud NAT exist in $REGION (outbound internet with no public VM IP)..."
ROUTER_NAME="fes-burst-router"
NAT_NAME="fes-burst-nat"
if ! gcloud compute routers describe "$ROUTER_NAME" --region="$REGION" --project="$PROJECT_ID" >/dev/null 2>&1; then
  gcloud compute routers create "$ROUTER_NAME" \
    --project="$PROJECT_ID" \
    --region="$REGION" \
    --network="$NETWORK" --quiet
fi
if ! gcloud compute routers nats describe "$NAT_NAME" --router="$ROUTER_NAME" --region="$REGION" --project="$PROJECT_ID" >/dev/null 2>&1; then
  gcloud compute routers nats create "$NAT_NAME" \
    --project="$PROJECT_ID" \
    --router="$ROUTER_NAME" \
    --region="$REGION" \
    --nat-all-subnet-ip-ranges \
    --auto-allocate-nat-external-ips --quiet
fi

echo "==> Ensuring IAP SSH firewall rule exists (browser SSH without a public IP)..."
FW_NAME="allow-fes-burst-iap-ssh"
if ! gcloud compute firewall-rules describe "$FW_NAME" --project="$PROJECT_ID" >/dev/null 2>&1; then
  gcloud compute firewall-rules create "$FW_NAME" \
    --project="$PROJECT_ID" \
    --network="$NETWORK" \
    --direction=INGRESS \
    --action=ALLOW \
    --rules=tcp:22 \
    --source-ranges=35.235.240.0/20 \
    --target-tags=fes-burst --quiet
fi

STARTUP_SCRIPT=$(mktemp)
trap 'rm -f "$STARTUP_SCRIPT"' EXIT

{
  printf '#!/usr/bin/env bash\n'
  printf 'BURST_INSTANCE=%q\n' "$INSTANCE"
} > "$STARTUP_SCRIPT"

cat >> "$STARTUP_SCRIPT" <<'STARTUP_EOF'
set -euo pipefail
export DEBIAN_FRONTEND=noninteractive

hostnamectl set-hostname "$BURST_INSTANCE" || true
printf '%s\n' "$BURST_INSTANCE" > /etc/fes-burst-instance

# Install fes-burst-finish and idle-poweroff units BEFORE the slow apt bootstrap
# so SSHing in right after VM creation can immediately run `fes-burst-finish`
# and wait cleanly on /var/lib/fes-burst-bootstrap.done.
cat > /usr/local/bin/fes-burst-finish <<'FINISH_EOF'
#!/usr/bin/env bash
# Run once interactively on the burst VM after first boot.
set -euo pipefail

INSTANCE_NAME=$(cat /etc/fes-burst-instance 2>/dev/null || hostname -s)

echo "==> Waiting for startup package install to finish (if still running)..."
while [ ! -f /var/lib/fes-burst-bootstrap.done ]; do
  sleep 3
done

echo "==> Preparing /data and home directories for $USER..."
sudo chown -R "$USER:$USER" /data
mkdir -p "$HOME/intelFPGA_lite" "$HOME/fes-toolchain-cache" "$HOME/.altera.quartus"
chmod 700 "$HOME/.altera.quartus"

echo "==> Connecting Tailscale as $INSTANCE_NAME (open the URL below in your desktop browser)..."
sudo tailscale up --ssh --hostname="$INSTANCE_NAME"

IFACE=$(ip route show default | awk '{print $5; exit}')
MAC=$(tr -d ':' < "/sys/class/net/$IFACE/address")
echo ""
echo "=================================================================="
echo "$INSTANCE_NAME is ready on Tailscale!"
echo "NIC Host ID (MAC) for Altera Self-Service Agilex 5 E-Series license:"
echo "  $MAC"
echo "Save the generated license file on this VM at:"
echo "  $HOME/.altera.quartus/quartus2_lic.dat   (chmod 600)"
echo "=================================================================="
FINISH_EOF
chmod 0755 /usr/local/bin/fes-burst-finish

cat > /usr/local/sbin/fes-idle-poweroff.sh <<'IDLE_EOF'
#!/usr/bin/env bash
set -euo pipefail

STATE_FILE="/run/fes-idle-strikes"
UPTIME_SEC=$(awk '{print int($1)}' /proc/uptime)
busy_reason=""

# 1. Boot grace period (20 min) or explicit keepawake / wake-in-progress stamps.
# A keepawake stamp counts for 4 h, so one left by an interrupted sync cannot
# keep the VM running. Touch it again to extend it.
if [ "$UPTIME_SEC" -lt 1200 ]; then
  busy_reason="boot-grace (${UPTIME_SEC}s)"
elif [ -n "$(find /tmp -maxdepth 1 -name 'fes-keepawake' -mmin -240 2>/dev/null)" ]; then
  busy_reason="recent /tmp/fes-keepawake"
elif [ -n "$(find /tmp -maxdepth 1 -name 'fes-burst-waking' -mmin -5 2>/dev/null)" ]; then
  busy_reason="recent wake stamp"
fi

# 2. Active Quartus flock leases (read non-contending from /proc/locks)
if [ -z "$busy_reason" ]; then
  for lock in /tmp/fes-quartus-*.lock /tmp/lander-quartus-*.lock; do
    [ -e "$lock" ] || continue
    maj=$((16#$(stat -c '%t' "$lock")))
    min=$((16#$(stat -c '%T' "$lock")))
    ino=$(stat -c '%i' "$lock")
    key=$(printf '%02x:%02x:%s' "$maj" "$min" "$ino")
    if awk -v k="$key" '$2=="FLOCK" && $4=="WRITE" && $6==k {found=1} END{exit !found}' /proc/locks; then
      busy_reason="held lease $lock"
      break
    fi
  done
fi

# 3. Active EDA/sim/build processes, interactive logins, or 5m CPU load > 0.35
if [ -z "$busy_reason" ]; then
  if pgrep -f 'quartus_jobs\.py|/quartus/bin/|verilator|yosys|nextpnr|sim_fes_|ci_verilator|rsync' >/dev/null 2>&1; then
    busy_reason="active build/sim process"
  elif [ -n "$(who)" ]; then
    busy_reason="interactive login session"
  elif awk '{exit !($2 > 0.35)}' /proc/loadavg; then
    busy_reason="5m loadavg > 0.35"
  fi
fi

if [ -n "$busy_reason" ]; then
  rm -f "$STATE_FILE"
  logger -t fes-idle-poweroff "busy: $busy_reason"
  exit 0
fi

strikes=$(cat "$STATE_FILE" 2>/dev/null || echo 0)
strikes=$((strikes + 1))
echo "$strikes" > "$STATE_FILE"
logger -t fes-idle-poweroff "idle check $strikes/3"

if [ "$strikes" -ge 3 ]; then
  logger -t fes-idle-poweroff "idle for ~15m; powering off VM to stop GCE billing"
  rm -f "$STATE_FILE"
  /usr/bin/systemctl poweroff
fi
IDLE_EOF
chmod 0755 /usr/local/sbin/fes-idle-poweroff.sh

cat > /etc/systemd/system/fes-idle-poweroff.service <<'SVC_EOF'
[Unit]
Description=Check if FES burst host is idle and power off

[Service]
Type=oneshot
ExecStart=/usr/local/sbin/fes-idle-poweroff.sh
SVC_EOF

cat > /etc/systemd/system/fes-idle-poweroff.timer <<'TMR_EOF'
[Unit]
Description=Run FES idle poweroff check every 5 minutes

[Timer]
OnBootSec=10min
OnUnitActiveSec=5min
AccuracySec=15s

[Install]
WantedBy=timers.target
TMR_EOF

cat > /etc/systemd/system/fes-quartus-prune.service <<'PRUNE_SVC'
[Unit]
Description=Prune completed Quartus runs and aged ad-hoc build directories

[Service]
Type=oneshot
Nice=19
TimeoutStartSec=30min
ExecStart=/usr/bin/python3 /usr/local/lib/fes/misteross/scripts/quartus_jobs.py prune --slim
PRUNE_SVC

cat > /etc/systemd/system/fes-quartus-prune.timer <<'PRUNE_TMR'
[Unit]
Description=Hourly Quartus prune on the burst host

[Timer]
OnBootSec=2min
OnCalendar=hourly
Persistent=true
AccuracySec=1min

[Install]
WantedBy=timers.target
PRUNE_TMR

systemctl daemon-reload
systemctl enable --now fes-idle-poweroff.timer
# The timer stays off until the installer has copied quartus_jobs.py and
# written the User= drop-in. A boot before that must not fail the unit.
if [ -f /usr/local/lib/fes/misteross/scripts/quartus_jobs.py ] \
    && [ -f /etc/systemd/system/fes-quartus-prune.service.d/user.conf ]; then
  systemctl enable --now fes-quartus-prune.timer
fi

if [ ! -f /var/lib/fes-burst-bootstrap.done ]; then
  apt-get update
  apt-get install -y \
    autoconf bison flex g++ gcc g++-14 gcc-14 make cmake help2man libfl-dev zlib1g-dev \
    strace binutils mtools yosys ripgrep jq git curl rsync tmux python3 python3-venv \
    libtcmalloc-minimal4 libncurses6 libxtst6 libxi6 libfreetype6 libsm6 libxrender1 \
    libglib2.0-0 libxext6 libx11-6 locales ca-certificates
  locale-gen en_US.UTF-8

  if ! command -v tailscale >/dev/null 2>&1; then
    curl -fsSL https://tailscale.com/install.sh | sh
  fi

  mkdir -p /data/altera_pro /data/projects/fes-quartus /data/projects/fes-sim \
           /data/fes-verilator /data/fes-verilator-build
  chmod 1777 /data /data/altera_pro /data/projects /data/projects/fes-quartus \
             /data/projects/fes-sim /data/fes-verilator /data/fes-verilator-build

  touch /var/lib/fes-burst-bootstrap.done
fi
STARTUP_EOF

if gcloud compute instances describe "$INSTANCE" --zone="$ZONE" --project="$PROJECT_ID" >/dev/null 2>&1; then
  echo "==> Instance $INSTANCE already exists in $ZONE; updating startup-script metadata..."
  gcloud compute instances add-metadata "$INSTANCE" \
    --zone="$ZONE" --project="$PROJECT_ID" \
    --metadata-from-file="startup-script=$STARTUP_SCRIPT"
else
  echo "==> Creating VM $INSTANCE ($MACHINE_TYPE, $DISK_SIZE $DISK_TYPE, no public IP) in $ZONE..."
  gcloud compute instances create "$INSTANCE" \
    --project="$PROJECT_ID" \
    --zone="$ZONE" \
    --machine-type="$MACHINE_TYPE" \
    --network="$NETWORK" \
    --no-address \
    --tags=fes-burst \
    --image-family=ubuntu-2404-lts-amd64 \
    --image-project=ubuntu-os-cloud \
    --boot-disk-size="$DISK_SIZE" \
    --boot-disk-type="$DISK_TYPE" \
    --boot-disk-device-name="${INSTANCE}-root" \
    --no-boot-disk-auto-delete \
    --maintenance-policy=MIGRATE \
    --metadata-from-file="startup-script=$STARTUP_SCRIPT"
fi

echo "==> Creating least-privilege custom role ($ROLE_ID: instances.get + instances.start only)..."
if gcloud iam roles describe "$ROLE_ID" --project="$PROJECT_ID" >/dev/null 2>&1; then
  gcloud iam roles update "$ROLE_ID" --project="$PROJECT_ID" \
    --permissions=compute.instances.get,compute.instances.start --quiet
else
  gcloud iam roles create "$ROLE_ID" --project="$PROJECT_ID" \
    --title="FES Burst VM Waker" \
    --description="Read status and start $INSTANCE only" \
    --permissions=compute.instances.get,compute.instances.start \
    --stage=GA --quiet
fi

SA_EMAIL="${SA_NAME}@${PROJECT_ID}.iam.gserviceaccount.com"
if ! gcloud iam service-accounts describe "$SA_EMAIL" --project="$PROJECT_ID" >/dev/null 2>&1; then
  echo "==> Creating service account $SA_EMAIL..."
  gcloud iam service-accounts create "$SA_NAME" \
    --project="$PROJECT_ID" \
    --display-name="FES Burst VM Waker"
  sleep 5
fi

echo "==> Binding $ROLE_ID directly to instance $INSTANCE only..."
gcloud compute instances add-iam-policy-binding "$INSTANCE" \
  --project="$PROJECT_ID" \
  --zone="$ZONE" \
  --member="serviceAccount:$SA_EMAIL" \
  --role="projects/$PROJECT_ID/roles/$ROLE_ID" --quiet >/dev/null

BUNDLE_DIR="$HOME/fes-gcp-burst-bundle"
mkdir -p "$BUNDLE_DIR"
chmod 700 "$BUNDLE_DIR"

KEY_PATH="$BUNDLE_DIR/gcp-burst-waker.json"
ROTATE_KEY="${ROTATE_KEY:-0}"
FREE_KEY_SLOT="${FREE_KEY_SLOT:-0}"
EXISTING_KEYS=$(gcloud iam service-accounts keys list \
  --iam-account="$SA_EMAIL" --project="$PROJECT_ID" \
  --managed-by=user --sort-by=validAfterTime \
  --format='value(name)')
EXISTING_KEY_IDS=()
while IFS= read -r key_name; do
  [ -n "$key_name" ] || continue
  EXISTING_KEY_IDS+=("${key_name##*/}")
done <<< "$EXISTING_KEYS"

REUSE_KEY=0
if [ "$ROTATE_KEY" != "1" ] && [ -s "$KEY_PATH" ] && [ "${#EXISTING_KEY_IDS[@]}" -gt 0 ]; then
  LOCAL_KEY_ID=$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1])).get("private_key_id",""))' "$KEY_PATH" 2>/dev/null || true)
  if [ -n "$LOCAL_KEY_ID" ] && printf '%s\n' "${EXISTING_KEY_IDS[@]}" | grep -Fxq "$LOCAL_KEY_ID"; then
    REUSE_KEY=1
    echo "==> Reusing existing active service-account key ($LOCAL_KEY_ID); set ROTATE_KEY=1 to rotate."
  fi
fi

if [ "$REUSE_KEY" -eq 0 ]; then
  PRIOR_KEY_IDS=()
  if [ "${#EXISTING_KEY_IDS[@]}" -gt 0 ]; then
    PRIOR_KEY_IDS=("${EXISTING_KEY_IDS[@]}")
  fi

  if [ "${#PRIOR_KEY_IDS[@]}" -ge 10 ]; then
    if [ "$FREE_KEY_SLOT" != "1" ]; then
      echo "ERROR: $SA_EMAIL already has ${#PRIOR_KEY_IDS[@]} user-managed keys (GCP limit is 10)." >&2
      echo "Refusing to revoke active keys before creating a replacement." >&2
      echo "Delete an unused key manually, or re-run with FREE_KEY_SLOT=1 to delete only the single oldest key (${PRIOR_KEY_IDS[0]}) to free a slot:" >&2
      echo "  gcloud iam service-accounts keys list --iam-account=$SA_EMAIL --project=$PROJECT_ID --managed-by=user" >&2
      exit 1
    fi
    OLDEST_KEY_ID="${PRIOR_KEY_IDS[0]}"
    echo "==> Service account at 10-key limit; freeing one slot by deleting oldest key ($OLDEST_KEY_ID)..."
    gcloud iam service-accounts keys delete "$OLDEST_KEY_ID" \
      --iam-account="$SA_EMAIL" --project="$PROJECT_ID" --quiet
    PRIOR_KEY_IDS=("${PRIOR_KEY_IDS[@]:1}")
  fi

  NEW_KEY_PATH="$BUNDLE_DIR/gcp-burst-waker.json.new"
  rm -f "$NEW_KEY_PATH"
  echo "==> Generating replacement service-account key..."
  if ! (umask 077 && gcloud iam service-accounts keys create "$NEW_KEY_PATH" \
    --iam-account="$SA_EMAIL" --project="$PROJECT_ID"); then
    rm -f "$NEW_KEY_PATH"
    exit 1
  fi
  chmod 600 "$NEW_KEY_PATH"

  NEW_KEY_ID=$(python3 - "$NEW_KEY_PATH" "$SA_EMAIL" <<'PY'
import json, sys
with open(sys.argv[1], encoding="utf-8") as f:
    data = json.load(f)
key_id = data.get("private_key_id", "")
priv = data.get("private_key", "")
email = data.get("client_email", "")
if not key_id or "BEGIN PRIVATE KEY" not in priv or email != sys.argv[2]:
    sys.exit(1)
print(key_id)
PY
  ) || {
    echo "ERROR: Generated service-account key failed validation; keeping existing keys intact." >&2
    rm -f "$NEW_KEY_PATH"
    exit 1
  }

  mv -f "$NEW_KEY_PATH" "$KEY_PATH"

  if [ "${#PRIOR_KEY_IDS[@]}" -gt 0 ]; then
    echo "==> Revoking prior user-managed key(s) on $SA_EMAIL..."
    for key_id in "${PRIOR_KEY_IDS[@]}"; do
      [ -n "$key_id" ] && [ "$key_id" != "$NEW_KEY_ID" ] || continue
      if ! gcloud iam service-accounts keys delete "$key_id" \
        --iam-account="$SA_EMAIL" --project="$PROJECT_ID" --quiet; then
        echo "WARNING: Failed to revoke prior key $key_id; delete it manually." >&2
      fi
    done
  fi
fi
chmod 600 "$KEY_PATH"

cat > "$BUNDLE_DIR/gcp-burst.toml" <<TOML_EOF
project = "$PROJECT_ID"
zone = "$ZONE"
instance = "$INSTANCE"
ssh_host = "$INSTANCE"
key_file = "gcp-burst-waker.json"
wake_timeout_seconds = 180
TOML_EOF
chmod 600 "$BUNDLE_DIR/gcp-burst.toml"

ARCHIVE="$HOME/fes-gcp-burst-config.tar.gz"
tar -C "$BUNDLE_DIR" -czf "$ARCHIVE" gcp-burst.toml gcp-burst-waker.json
chmod 600 "$ARCHIVE"

echo ""
echo "=================================================================="
echo "DONE! Created $INSTANCE in $ZONE and packaged wake config:"
echo "  $ARCHIVE"
echo ""
echo "Next steps:"
echo "  1. Download $ARCHIVE (your browser should prompt automatically)."
echo "  2. Open VM SSH in Cloud Console and run:  fes-burst-finish"
echo "  3. On powerboat and chip-30x0-ai-dev, extract into ~/.config/fes/:"
echo "       mkdir -p ~/.config/fes && chmod 700 ~/.config/fes"
echo "       tar -xzf fes-gcp-burst-config.tar.gz -C ~/.config/fes"
echo "  4. On powerboat, run:  bash scripts/gcp-burst/sync-from-powerboat.sh"
echo "=================================================================="

if command -v cloudshell >/dev/null 2>&1; then
  cloudshell download "$ARCHIVE" || true
fi
