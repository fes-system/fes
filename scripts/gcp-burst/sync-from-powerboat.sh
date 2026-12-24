#!/usr/bin/env bash
# Run on powerboat after fes-gcp-burst has joined Tailscale (`fes-burst-finish`).
# Mirrors the exact Quartus Pro 26.3 + Lite 17.0.2 trees, the misteross
# toolchain installs pinned by this checkout's toolchain.lock files (never
# legacy slots/), and the DE25 Terasic resource zip named by vendor.lock.toml.
# Then builds pinned Verilator 5.054 once on fes-gcp-burst.
#
#   sync-from-powerboat.sh [--prune] [--prune-min-age DAYS] [--dry-run] [--vendor-archive PATH] [HOST]
#
# --prune is prune-only. It does not sync Quartus, the toolchain cache, or
# the vendor archive, and it does not create or remove /tmp/fes-keepawake.
# It removes unpinned tools/<tool>/<key> directories on the VM that are older
# than --prune-min-age days (default 14, or FES_BURST_PRUNE_MIN_AGE_DAYS) and
# that no process has open. It never deletes a pinned key or slots/. A failed
# or incomplete ready.json snapshot aborts the prune and deletes nothing.
# --dry-run only prints what would be removed. With --prune it does not print
# or perform a sync. Without --prune, --dry-run prints the sync's remote
# writes (rm, mkdir, rsync, chmod) and does not change the VM.
# FES_DE25_VENDOR_ARCHIVE overrides the source zip; --vendor-archive wins.
set -euo pipefail

HOST="fes-gcp-burst"
PRUNE=0
DRY_RUN=0
POSITIONALS=0
PRUNE_MIN_AGE="${FES_BURST_PRUNE_MIN_AGE_DAYS:-14}"
VENDOR_SRC="${FES_DE25_VENDOR_ARCHIVE:-}"
DEFAULT_VENDOR_DIR="/home/deano/hil-assets/de25-kit-software-base/build-20261121/cache"

usage() {
  echo "usage: sync-from-powerboat.sh [--prune] [--prune-min-age DAYS] [--dry-run] [--vendor-archive PATH] [HOST]" >&2
}

while [ $# -gt 0 ]; do
  case "$1" in
    --prune) PRUNE=1; shift ;;
    --prune-min-age)
      shift
      if [ $# -eq 0 ]; then
        echo "sync-from-powerboat: --prune-min-age needs a number of days" >&2
        exit 2
      fi
      PRUNE_MIN_AGE=$1
      shift
      ;;
    --dry-run) DRY_RUN=1; shift ;;
    --vendor-archive)
      shift
      if [ $# -eq 0 ]; then
        echo "sync-from-powerboat: --vendor-archive needs a path" >&2
        exit 2
      fi
      VENDOR_SRC=$1
      shift
      ;;
    --help|-h) usage; exit 0 ;;
    --) shift; break ;;
    -*)
      echo "sync-from-powerboat: unknown option: $1" >&2
      usage
      exit 2
      ;;
    *)
      POSITIONALS=$((POSITIONALS + 1))
      if [ "$POSITIONALS" -gt 1 ]; then
        echo "sync-from-powerboat: only one host argument is accepted" >&2
        usage
        exit 2
      fi
      HOST=$1
      shift
      ;;
  esac
done
if [ $# -gt 1 ]; then
  echo "sync-from-powerboat: only one host argument is accepted" >&2
  usage
  exit 2
elif [ $# -eq 1 ]; then
  if [ "$POSITIONALS" -gt 0 ]; then
    echo "sync-from-powerboat: only one host argument is accepted" >&2
    usage
    exit 2
  fi
  HOST=$1
fi

REPO_ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
CACHE="/data/fes-out/cache/misteross-toolchains"
LITE_SHA="71035cc10a244002d1b07bef128c7cd429f34ccd69b417c0a80f47c639d8ab93"
PRO_SHA="06c1bd805bc078d9636015c472e09a054160c405f3f06b7c555e7a4b6f7d3f14"
RSYNC_QUARTUS=(rsync -aHAX --numeric-ids --delete)
RSYNC_CACHE=(rsync -aHAX --info=progress2)

run_rsync() {
  if [ "$DRY_RUN" -eq 1 ]; then
    printf 'dry-run: would'
    printf ' %q' "$@"
    printf '\n'
    return 0
  fi
  "$@"
}

prune_unpinned_cache() {
  if ! python3 - "$PRUNE_MIN_AGE" <<'PY'
import sys
text = sys.argv[1]
try:
    value = float(text)
except ValueError:
    sys.exit(1)
if value < 0 or value != value or value == float("inf"):
    sys.exit(1)
PY
  then
    echo "sync-from-powerboat: --prune-min-age must be a non-negative number of days, not ${PRUNE_MIN_AGE}" >&2
    exit 2
  fi
  echo "==> Prune-only (min age ${PRUNE_MIN_AGE} days): not syncing and not touching /tmp/fes-keepawake"
  echo "==> Checking SSH connectivity to $HOST..."
  ssh -o BatchMode=yes -o ConnectTimeout=10 "$HOST" true

  local probe="$REPO_ROOT/scripts/gcp-burst/cache_prune_probe.py"
  RECORDS="$(mktemp)"
  ELIGIBLE="$(mktemp)"
  REMOTE_DIRS="$(mktemp)"
  REMOTE_READY="$(mktemp -d)"
  REMOTE_READY_FILES="$(mktemp)"
  REMOTE_READY_EXPECTED="$(mktemp)"
  REMOTE_READY_ACTUAL="$(mktemp)"

  echo "==> Probing unpinned toolchain installs on $HOST..."
  if ! ssh -o BatchMode=yes "$HOST" "python3 - probe" <"$probe" >"$RECORDS"; then
    echo "sync-from-powerboat: remote cache probe failed; refusing to prune" >&2
    exit 1
  fi
  cut -f1 "$RECORDS" >"$REMOTE_DIRS"

  if [ -s "$REMOTE_DIRS" ]; then
    # Keep the remote listing outside a conditional: with set -e, a failed
    # SSH/find must stop pruning instead of looking like an empty snapshot.
    ssh -o BatchMode=yes "$HOST" 'cd "$HOME/fes-toolchain-cache" && find tools -mindepth 3 -maxdepth 3 -type f -name ready.json -print0' >"$REMOTE_READY_FILES"
    if [ -s "$REMOTE_READY_FILES" ]; then
      ssh -o BatchMode=yes "$HOST" 'cd "$HOME/fes-toolchain-cache" && tar --null -czf - -T -' \
        <"$REMOTE_READY_FILES" | tar -C "$REMOTE_READY" -xzf -
      sort -z "$REMOTE_READY_FILES" >"$REMOTE_READY_EXPECTED"
      if [ -d "$REMOTE_READY/tools" ]; then
        (cd "$REMOTE_READY" && find tools -mindepth 3 -maxdepth 3 -type f -name ready.json -print0) \
          | sort -z >"$REMOTE_READY_ACTUAL"
      else
        : >"$REMOTE_READY_ACTUAL"
      fi
      if ! cmp -s "$REMOTE_READY_EXPECTED" "$REMOTE_READY_ACTUAL"; then
        echo "sync-from-powerboat: incomplete remote ready.json snapshot; refusing to prune" >&2
        exit 1
      fi
    fi
  fi
  python3 "$REPO_ROOT/scripts/gcp-burst/pinned_cache_paths.py" \
    --repo "$REPO_ROOT" --cache "$REMOTE_READY" --unpinned --dirs-from "$REMOTE_DIRS" >"$UNPINNED"
  # A path that is also pinned must never be deleted.
  if [ -s "$UNPINNED" ] && comm -12 <(sort "$PINNED") <(sort "$UNPINNED") | grep -q .; then
    echo "sync-from-powerboat: refusing to prune a path that is also pinned" >&2
    exit 1
  fi
  local now
  now="$(date +%s)"
  python3 "$probe" select --min-age-days "$PRUNE_MIN_AGE" --now "$now" \
    --records "$RECORDS" --candidates "$UNPINNED" >"$ELIGIBLE"
  if [ "$DRY_RUN" -eq 1 ]; then
    if [ -s "$ELIGIBLE" ]; then
      while IFS= read -r rel; do
        echo "would remove: $rel"
      done <"$ELIGIBLE"
    else
      echo "dry-run: no unpinned toolchain directories to remove"
    fi
    return 0
  fi
  if [ ! -s "$ELIGIBLE" ]; then
    echo "sync-from-powerboat: no unpinned toolchain directories to remove"
    return 0
  fi
  local encoded
  encoded="$(base64 -w0 "$ELIGIBLE")"
  ssh -o BatchMode=yes "$HOST" \
    "FES_PRUNE_PATHS=${encoded} python3 - delete $(printf '%q' "$PRUNE_MIN_AGE") $(printf '%q' "$now")" \
    <"$probe"
}

echo "==> Reading pinned toolchain installs and the DE25 vendor lock..."
PINNED="$(mktemp)"
UNPINNED="$(mktemp)"
REMOTE_DIRS=""
REMOTE_READY=""
REMOTE_READY_FILES=""
REMOTE_READY_EXPECTED=""
REMOTE_READY_ACTUAL=""
RECORDS=""
ELIGIBLE=""
cleanup_local() {
  for path in "$PINNED" "$UNPINNED" "$REMOTE_DIRS" "$REMOTE_READY_FILES" \
      "$REMOTE_READY_EXPECTED" "$REMOTE_READY_ACTUAL" "$RECORDS" "$ELIGIBLE"; do
    if [ -n "$path" ]; then
      rm -f "$path"
    fi
  done
  if [ -n "$REMOTE_READY" ]; then
    rm -rf "$REMOTE_READY"
  fi
}
trap cleanup_local EXIT

if ! python3 "$REPO_ROOT/scripts/gcp-burst/pinned_cache_paths.py" \
    --repo "$REPO_ROOT" --cache "$CACHE" >"$PINNED"; then
  echo "sync-from-powerboat: no toolchain pins; refusing to copy or prune" >&2
  exit 1
fi

# Prune-only: no Quartus rsync, no cache sync, no keepawake stamp.
if [ "$PRUNE" -eq 1 ]; then
  prune_unpinned_cache
  exit $?
fi

VENDOR_PIN="$(PYTHONPATH="$REPO_ROOT/sources/misteross${PYTHONPATH:+:$PYTHONPATH}" python3 - <<'PY'
from scripts.quartus_jobs import load_de25_vendor_archive
name, digest = load_de25_vendor_archive()
print(name)
print(digest)
PY
)"
VENDOR_NAME="${VENDOR_PIN%%$'\n'*}"
VENDOR_SHA="${VENDOR_PIN#*$'\n'}"
if [ -z "$VENDOR_SRC" ]; then
  VENDOR_SRC="$DEFAULT_VENDOR_DIR/$VENDOR_NAME"
fi
VENDOR_DEST="/data/fes-vendor/de25/$VENDOR_NAME"
echo "$VENDOR_SHA  $VENDOR_SRC" | sha256sum -c -

echo "==> Checking SSH connectivity to $HOST..."
ssh -o BatchMode=yes -o ConnectTimeout=10 "$HOST" true

cleanup_remote() {
  if [ "$DRY_RUN" -eq 1 ]; then
    echo "dry-run: would rm -f /tmp/fes-keepawake on $HOST"
  else
    ssh -o BatchMode=yes -o ConnectTimeout=10 "$HOST" 'rm -f /tmp/fes-keepawake' 2>/dev/null || true
  fi
  cleanup_local
}
trap cleanup_remote EXIT

if [ "$DRY_RUN" -eq 1 ]; then
  echo "dry-run: would touch /tmp/fes-keepawake on $HOST"
else
  ssh -o BatchMode=yes "$HOST" 'touch /tmp/fes-keepawake'
fi

echo "==> Syncing Quartus Pro 26.3 (/data/altera_pro/26.3/)..."
run_rsync "${RSYNC_QUARTUS[@]}" /data/altera_pro/26.3/ "$HOST:/data/altera_pro/26.3/"

echo "==> Syncing Quartus Lite 17.0.2 (~/intelFPGA_lite/17.0/)..."
run_rsync "${RSYNC_QUARTUS[@]}" "$HOME/intelFPGA_lite/17.0/" "$HOST:~/intelFPGA_lite/17.0/"

if [ -s "$PINNED" ]; then
  echo "==> Syncing pinned misteross toolchain installs (slots/ excluded)..."
  run_rsync "${RSYNC_CACHE[@]}" -r \
    --files-from="$PINNED" \
    --exclude '/slots/' --exclude 'slots/' --exclude 'slots/**' \
    "$CACHE/" "$HOST:~/fes-toolchain-cache/"
else
  echo "==> No pinned toolchain directories in $CACHE; not copying the cache."
fi

echo "==> Syncing DE25 vendor archive to $VENDOR_DEST..."
if [ "$DRY_RUN" -eq 1 ]; then
  echo "dry-run: would ssh $HOST mkdir -p /data/fes-vendor/de25"
else
  ssh -o BatchMode=yes "$HOST" "mkdir -p /data/fes-vendor/de25"
fi
run_rsync "${RSYNC_CACHE[@]}" "$VENDOR_SRC" "$HOST:/data/fes-vendor/de25/$VENDOR_NAME"
if [ "$DRY_RUN" -eq 0 ]; then
  ssh -o BatchMode=yes "$HOST" "chmod 444 $(printf '%q' "$VENDOR_DEST")"
  ssh -o BatchMode=yes "$HOST" "printf '%s  %s\n' $(printf '%q' "$VENDOR_SHA") $(printf '%q' "$VENDOR_DEST") | sha256sum -c -"
else
  echo "dry-run: would chmod 444 $VENDOR_DEST and check sha256 $VENDOR_SHA"
fi

if [ "$DRY_RUN" -eq 1 ]; then
  echo "dry-run: would install fes-quartus-prune.timer on $HOST"
  echo "dry-run: skipped Quartus digest check and Verilator build"
  echo "Dry run complete."
  exit 0
fi

if ! bash "$REPO_ROOT/scripts/gcp-burst/install-quartus-prune-timer.sh" "$HOST"; then
  echo "sync-from-powerboat: prune timer was not installed; toolchain sync continues" >&2
fi

echo "==> Verifying locked tool SHA-256 digests on $HOST..."
ssh -o BatchMode=yes "$HOST" bash -s -- "$LITE_SHA" "$PRO_SHA" <<'VERIFY'
set -euo pipefail
LITE_SHA=$1
PRO_SHA=$2
printf '%s  %s\n' "$LITE_SHA" "$HOME/intelFPGA_lite/17.0/quartus/bin/quartus_sh" | sha256sum -c -
printf '%s  %s\n' "$PRO_SHA" "/data/altera_pro/26.3/quartus/bin/quartus_sh" | sha256sum -c -
echo "OK: both Lite 17.0.2 and Pro 26.3 digests match quartus.lock."
VERIFY

echo "==> Building pinned Verilator 5.054 on $HOST (/data/fes-verilator)..."
ssh -o BatchMode=yes "$HOST" 'bash -s -- /data/fes-verilator /data/fes-verilator-build' \
  < "$REPO_ROOT/scripts/ci_verilator.sh"

if [ "$HOST" != "fes-gcp-burst" ]; then
  echo "Sync complete. Save the Altera licence at ~/.altera.quartus/quartus2_lic.dat on $HOST."
  exit 0
fi

echo "==> Checking burst wake config and Quartus probe..."
python3 "$REPO_ROOT/sources/misteross/scripts/gcp_burst.py" status
python3 "$REPO_ROOT/sources/misteross/scripts/quartus_jobs.py" pick --edition pro --json
python3 "$REPO_ROOT/scripts/sim_jobs.py" status

echo ""
echo "Sync complete! Once you save ~/.altera.quartus/quartus2_lic.dat on $HOST,"
echo "fes-gcp-burst will handle Quartus Pro/Lite and Verilator overflow for jobs run with --burst."
