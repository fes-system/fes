#!/usr/bin/env bash
# Run on powerboat after fes-gcp-burst has joined Tailscale (`fes-burst-finish`).
# Mirrors the exact Quartus Pro 26.3 + Lite 17.0.2 trees, the misteross
# toolchain installs pinned by this checkout's toolchain.lock files (never
# legacy slots/), and the DE25 Terasic resource zip named by vendor.lock.toml.
# Then builds pinned Verilator 5.054 once on fes-gcp-burst.
#
#   sync-from-powerboat.sh [--prune] [--dry-run] [--vendor-archive PATH] [HOST]
#
# --prune removes unpinned tools/<tool>/<key> directories on the VM. It is
# off by default and never deletes a pinned key or slots/. A failed or
# incomplete ready.json snapshot aborts the prune and deletes nothing.
# --dry-run only prints remote writes (rm, mkdir, rsync, chmod).
# FES_DE25_VENDOR_ARCHIVE overrides the source zip; --vendor-archive wins.
set -euo pipefail

HOST="fes-gcp-burst"
PRUNE=0
DRY_RUN=0
POSITIONALS=0
VENDOR_SRC="${FES_DE25_VENDOR_ARCHIVE:-}"
DEFAULT_VENDOR_DIR="/home/deano/hil-assets/de25-kit-software-base/build-20261121/cache"

usage() {
  echo "usage: sync-from-powerboat.sh [--prune] [--dry-run] [--vendor-archive PATH] [HOST]" >&2
}

while [ $# -gt 0 ]; do
  case "$1" in
    --prune) PRUNE=1; shift ;;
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
CACHE="$HOME/fes/out/cache/misteross-toolchains"
LITE_SHA="71035cc10a244002d1b07bef128c7cd429f34ccd69b417c0a80f47c639d8ab93"
PRO_SHA="06c1bd805bc078d9636015c472e09a054160c405f3f06b7c555e7a4b6f7d3f14"
RSYNC_QUARTUS=(rsync -aHAX --numeric-ids --delete)
RSYNC_CACHE=(rsync -aHAX --info=progress2)

run_rsync() {
  if [ "$DRY_RUN" -eq 1 ]; then
    printf 'dry-run: would rsync'
    printf ' %q' "$@"
    printf '\n'
    return 0
  fi
  rsync "$@"
}

echo "==> Reading pinned toolchain installs and the DE25 vendor lock..."
PINNED="$(mktemp)"
UNPINNED="$(mktemp)"
REMOTE_DIRS=""
REMOTE_READY=""
REMOTE_READY_FILES=""
REMOTE_READY_EXPECTED=""
REMOTE_READY_ACTUAL=""
cleanup_local() {
  for path in "$PINNED" "$UNPINNED" "$REMOTE_DIRS" "$REMOTE_READY_FILES" \
      "$REMOTE_READY_EXPECTED" "$REMOTE_READY_ACTUAL"; do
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

if [ "$PRUNE" -eq 1 ]; then
  echo "==> Classifying unpinned toolchain installs on $HOST..."
  REMOTE_DIRS="$(mktemp)"
  REMOTE_READY="$(mktemp -d)"
  REMOTE_READY_FILES="$(mktemp)"
  REMOTE_READY_EXPECTED="$(mktemp)"
  REMOTE_READY_ACTUAL="$(mktemp)"
  ssh -o BatchMode=yes "$HOST" 'python3 -' <<'PY' >"$REMOTE_DIRS"
import os, re
root = os.path.expanduser("~/fes-toolchain-cache/tools")
key = re.compile(r"[0-9a-f]{64}")
tools = {"yosys", "mistral", "nextpnr", "verilator", "openfpgaloader"}
if os.path.isdir(root) and not os.path.islink(root):
    for tool in sorted(os.listdir(root)):
        parent = os.path.join(root, tool)
        if tool not in tools or os.path.islink(parent) or not os.path.isdir(parent):
            continue
        for name in sorted(os.listdir(parent)):
            path = os.path.join(parent, name)
            if os.path.islink(path) or not os.path.isdir(path) or key.fullmatch(name) is None:
                continue
            print(f"tools/{tool}/{name}")
PY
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
    rm -rf "$REMOTE_READY"
    rm -f "$REMOTE_DIRS"
    exit 1
  fi
  if [ "$DRY_RUN" -eq 1 ]; then
    if [ -s "$UNPINNED" ]; then
      while IFS= read -r rel; do
        echo "would remove: $rel"
      done <"$UNPINNED"
    else
      echo "dry-run: no unpinned toolchain directories to remove"
    fi
  elif [ -s "$UNPINNED" ]; then
    {
      cat <<'PY'
import os, re, shutil, sys
root = os.path.expanduser("~/fes-toolchain-cache")
pattern = re.compile(r"tools/(?:yosys|mistral|nextpnr|verilator|openfpgaloader)/[0-9a-f]{64}")
paths = """
PY
      cat "$UNPINNED"
      cat <<'PY'
"""
def writable(path):
    for current, directories, _files in os.walk(path, followlinks=False):
        os.chmod(current, 0o700)
        for name in directories:
            child = os.path.join(current, name)
            if not os.path.islink(child):
                os.chmod(child, 0o700)
for rel in paths.splitlines():
    rel = rel.strip()
    if not rel:
        continue
    if pattern.fullmatch(rel) is None or rel.startswith("/") or ".." in rel.split("/"):
        sys.exit("refusing unexpected prune path: " + rel)
    path = os.path.join(root, rel)
    if os.path.islink(path):
        sys.exit("refusing to prune a symlink: " + rel)
    if not os.path.isdir(path):
        continue
    real_root = os.path.realpath(root)
    real_path = os.path.realpath(path)
    if os.path.commonpath((real_root, real_path)) != real_root:
        sys.exit("refusing path outside the toolchain cache: " + rel)
    writable(path)
    shutil.rmtree(path)
    print("removed: " + rel)
PY
    } | ssh -o BatchMode=yes "$HOST" python3 -
  fi
  rm -rf "$REMOTE_READY"
  rm -f "$REMOTE_DIRS"
fi

if [ "$DRY_RUN" -eq 1 ]; then
  echo "dry-run: skipped Quartus digest check and Verilator build"
  echo "Dry run complete."
  exit 0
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

echo "==> Checking burst wake config and Quartus probe..."
python3 "$REPO_ROOT/sources/misteross/scripts/gcp_burst.py" status
python3 "$REPO_ROOT/sources/misteross/scripts/quartus_jobs.py" pick --edition pro --json
python3 "$REPO_ROOT/scripts/sim_jobs.py" status

echo ""
echo "Sync complete! Once you save ~/.altera.quartus/quartus2_lic.dat on $HOST,"
echo "fes-gcp-burst will handle Quartus Pro/Lite and Verilator overflow automatically."
