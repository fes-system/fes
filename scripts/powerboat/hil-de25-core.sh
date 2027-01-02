#!/bin/bash
# Exact-head HIL on a DE25 kit from the live pool (lab kit or a kit that
# joined by itself): claim both of its locks, isolate the host DB, smoke
# the package, and release FREE only after native restore and a structured
# MENU-up marker.
set -Eeuo pipefail
KIT=$1 PR=$2 HEAD=$3 B=$4 D=$5
POLICY_DIR=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
[[ "$HEAD" =~ ^[0-9a-f]{40}$ ]] || { echo "full exact HEAD required"; exit 2; }
# HEAD is the commit the package names. A nightly tests an older package with
# newer host and kit software, and names that commit here.
SW_HEAD=${FES_NIGHTLY_SOFTWARE_HEAD:-$HEAD}
[[ "$SW_HEAD" =~ ^[0-9a-f]{40}$ ]] || { echo "full exact FES_NIGHTLY_SOFTWARE_HEAD required"; exit 2; }
Q=/home/deano/lander-hilq; KS=/home/deano/kit-status
# Each DE25 kit has its own ledger, serial-bound baseline, identity and private API port.
case "$KIT" in
  D25) KIT_ID=de25-j8g; SERIAL=TRWU8J8G; TARGET_ID=e2a51a4f-bae2-4041-a4e4-51f6774d4e45
       ADDR=192.168.10.119; MAC=02:69:84:5a:00:43; API_PORT=19789
       BASE=/home/deano/fes-hil/baselines/current-restore-de25.json;;
  CBL) KIT_ID=de25-cbl; SERIAL=TRWU8CBL; TARGET_ID=bcb19027-e010-4b23-b750-e4224d36a33b
       ADDR=192.168.10.20; MAC=02:40:91:cd:2a:a5; API_PORT=19889
       BASE=/home/deano/fes-hil/baselines/current-restore-de25-TRWU8CBL.json;;
  *)
    if ! [[ "$KIT" =~ ^[A-Z0-9]{2,12}$ ]] || [ "$KIT" = A ] || [ "$KIT" = B ]; then
      echo "DE25 runner refuses kit $KIT"; exit 2
    fi
    if ! mapfile -t _DE25_PROFILE < <(python3 - "$KIT" <<'PY'
import glob, json, os, re, sys, urllib.parse, zlib

kit = sys.argv[1]
explicit = os.environ.get("DE25_RESTORE_BASELINE", "").strip()
serial_env = os.environ.get("DE25_SERIAL", "").strip()
bdir = os.environ.get("DE25_BASELINES_DIR", "/home/deano/fes-hil/baselines")
base = ""
if explicit and os.path.isfile(explicit):
    base = explicit
elif serial_env and os.path.isfile(os.path.join(bdir, f"current-restore-de25-{serial_env}.json")):
    base = os.path.join(bdir, f"current-restore-de25-{serial_env}.json")
else:
    matches = sorted(glob.glob(os.path.join(bdir, f"current-restore-de25-*{kit}.json")))
    if len(matches) == 1:
        base = matches[0]
if not base:
    raise SystemExit(f"no unique restore baseline for kit {kit}")
data = json.load(open(base, encoding="utf-8"))
kit_id = str(data.get("kit_id") or "").strip()
serial = str(data.get("serial") or "").strip()
target_id = str(data.get("target_id") or "").strip()
raw_addr = str(data.get("address") or data.get("linux_ip") or data.get("ip") or os.environ.get("DE25_ADDR") or "").strip()
if "://" in raw_addr:
    parsed = urllib.parse.urlparse(raw_addr)
    addr = parsed.hostname or ""
else:
    addr = raw_addr.split(":", 1)[0]
mac = str(data.get("mac") or os.environ.get("DE25_MAC") or "").strip().lower()
port_raw = data.get("api_port")
api_port = int(port_raw) if port_raw is not None else (19900 + zlib.crc32(serial.encode()) % 500)
if not (re.fullmatch(r"[a-z0-9][a-z0-9._-]{1,63}", kit_id)
        and re.fullmatch(r"[A-Za-z0-9]{4,32}", serial)
        and (not serial_env or serial == serial_env)
        and (serial.upper() == kit or serial[-len(kit):].upper() == kit)
        and target_id and addr and re.fullmatch(r"[0-9a-f]{2}(:[0-9a-f]{2}){5}", mac)
        and 1 <= api_port <= 65535):
    raise SystemExit(f"invalid restore baseline fields in {base}")
for val in (kit_id, serial, target_id, addr, mac, str(api_port), base):
    print(val)
PY
    ) || [ "${#_DE25_PROFILE[@]}" -ne 7 ]; then
      echo "DE25 runner refuses kit $KIT"; exit 2
    fi
    KIT_ID="${_DE25_PROFILE[0]}"
    SERIAL="${_DE25_PROFILE[1]}"
    TARGET_ID="${_DE25_PROFILE[2]}"
    ADDR="${_DE25_PROFILE[3]}"
    MAC="${_DE25_PROFILE[4]}"
    API_PORT="${_DE25_PROFILE[5]}"
    BASE="${_DE25_PROFILE[6]}"
    ;;
esac
STATUS=$KS/de25-$SERIAL-STATUS.md
# A kit that joined the pool by itself (kit_join.py) has its ledger under another name.
[ -f "$STATUS" ] || STATUS=$KS/joined-de25-$SERIAL-STATUS.md
LOCK1=$KS/de25-$SERIAL-STATUS.lock; LOCK2=$KS/de25-$SERIAL-STATUS.md.lock
TARGET=de25
export KIT KIT_ID SERIAL TARGET_ID ADDR MAC
# The clone that exact-head sources are checked out from. It lives with the other
# lasting test assets, never in a dated work folder that a cleanup may remove.
ROOT=/home/deano/hil-assets/de25-source
SOURCE_BASE=$ROOT/wt
D25_SW_BASE=/home/deano/hil-assets/de25-kit-software-base/native-probe-rootfs.img
mkdir -p "$D/logs" "$D/out"
if [ "${FES_DE25_QUAKE_PAIR:-0}" = 1 ] || [ "${FES_DE25_QUAKE_CONSOLE_TIMING:-0}" = 1 ]; then
  echo NOTSTARTED > "$D/verdict"
  echo "Quake measurement options are not valid for exact-head HIL acceptance"
  exit 3
fi
if ! command -v ffmpeg >/dev/null; then
  echo NOTSTARTED > "$D/verdict"
  echo "DE25 HDMI checks require ffmpeg"
  exit 3
fi
if [ "${FES_DE25_COMPANION_BIOS:-0}" = 1 ]; then
  if [ "$KIT" != CBL ]; then
    echo NOTSTARTED > "$D/verdict"
    echo "The companion BIOS Windows check requires the CBL capture"
    exit 3
  fi
  # The host-side checker can be fixed and rerun against already sealed cores.
  # Package preflight and the installed runtime still select the requested HEAD.
  CHECKER_ROOT=$(cd -- "$POLICY_DIR/../.." && pwd)
  CHECKER_PATH=sources/misteross/scripts/pc386_wfw_de25.py
  if ! CHECKER_HEAD=$(git -C "$CHECKER_ROOT" rev-parse HEAD) || \
      ! git -C "$CHECKER_ROOT" diff --quiet "$CHECKER_HEAD" -- "$CHECKER_PATH" \
        sources/misteross/cores/fes-pc386/firmware/fes_at/font.py; then
    echo NOTSTARTED > "$D/verdict"
    echo "The companion BIOS checker must come from a committed checkout"
    exit 3
  fi
  COMPANION_CHECKER=$CHECKER_ROOT/$CHECKER_PATH
  printf 'checker_revision=%s\npackage_revision=%s\nruntime_revision=%s\n' "$CHECKER_HEAD" "$HEAD" "$SW_HEAD" \
    > "$D/out/companion-checker.txt"
  sha256sum "$COMPANION_CHECKER" >> "$D/out/companion-checker.txt"
fi
SOURCE_WORKTREE=; HOSTPID=; TMPDIR_PATH=; EXTERNAL_TMPDIR=0
CLAIMED=0; MUTATED=0
# A claim that aborts before the kit-software install has changed nothing on
# the kit: release it FREE so a stale IN USE line cannot block every later run.
release_unmutated(){
  [ "${CLAIMED:-0}" = 1 ] || return 0
  [ "${MUTATED:-0}" = 0 ] || return 0
  [ -n "${STATUS:-}" ] && [ -f "$STATUS" ] || return 0
  last=$(awk '/^## /{line=$0} END{print line}' "$STATUS")
  case "$last" in
    *"KIT D25 IN USE"*"PR $PR"*"$HEAD"*) ;;
    *) return 0 ;;
  esac
  printf '\n## KIT D25 FREE (baseline verified) — %s; preflight abort before software mutation for PR %s head %s; previous baseline unchanged; released %s. Evidence %s\n' "$KIT_ID" "$PR" "$HEAD" "$(date -Is)" "$D" >> "$STATUS"
  echo "preflight abort; $SERIAL released FREE (no software mutation)" | tee -a "$D/logs/driver.log" >/dev/null || true
}
cleanup(){
  release_unmutated || true
  [ -n "$HOSTPID" ] && { kill "$HOSTPID" 2>/dev/null || true; wait "$HOSTPID" 2>/dev/null || true; }
  [ -z "$SOURCE_WORKTREE" ] || git -C "$SOURCE_BASE" worktree remove --force "$SOURCE_WORKTREE" >/dev/null 2>&1 || true
  [ -z "$TMPDIR_PATH" ] || [ "$EXTERNAL_TMPDIR" = 1 ] || rm -rf "$TMPDIR_PATH"
}
trap cleanup EXIT
# Keep Go's temporary paths short and avoid VCS stamping from ambient parent
# directories (for example a stray /home/deano/.git).
if [ -n "${HIL_DE25_WORK_TMP:-}" ]; then
  case "$HIL_DE25_WORK_TMP" in /*) ;; *) echo NOTSTARTED > "$D/verdict"; echo "HIL_DE25_WORK_TMP must be absolute"; exit 3;; esac
  if [ ! -d "$HIL_DE25_WORK_TMP" ] || [ -L "$HIL_DE25_WORK_TMP" ] || [ ! -w "$HIL_DE25_WORK_TMP" ] || \
     [ ! -f "$HIL_DE25_WORK_TMP/OWNER" ] || [ -L "$HIL_DE25_WORK_TMP/OWNER" ] || \
     ! TMP_CONTENT=$(find "$HIL_DE25_WORK_TMP" -mindepth 1 -maxdepth 1 ! -name OWNER -print -quit) || \
     [ -n "$TMP_CONTENT" ]; then
    echo NOTSTARTED > "$D/verdict"; echo "HIL_DE25_WORK_TMP must be an empty owned directory"; exit 3
  fi
  TMPDIR_PATH=$(cd -P -- "$HIL_DE25_WORK_TMP" && pwd)
  EXTERNAL_TMPDIR=1
else
  TMPDIR_PATH=$(mktemp -d /tmp/lXXXXXX)
fi
export TMPDIR="$TMPDIR_PATH"
# Prepare the managed software from this exact revision before taking the kit.
if [ -n "${HIL_DE25_EXISTING_SOURCE:-}" ]; then
  case "$HIL_DE25_EXISTING_SOURCE" in /*) ;; *) echo NOTSTARTED > "$D/verdict"; echo "HIL_DE25_EXISTING_SOURCE must be absolute"; exit 3;; esac
  if [ ! -d "$HIL_DE25_EXISTING_SOURCE" ] || [ -L "$HIL_DE25_EXISTING_SOURCE" ] || \
     [ ! -f "$HIL_DE25_EXISTING_SOURCE/OWNER" ] || [ -L "$HIL_DE25_EXISTING_SOURCE/OWNER" ]; then
    echo NOTSTARTED > "$D/verdict"; echo "HIL_DE25_EXISTING_SOURCE must be an owned checkout"; exit 3
  fi
  FES_SOURCE=$(cd -P -- "$HIL_DE25_EXISTING_SOURCE" && pwd)
  if [ "$(git -C "$FES_SOURCE" rev-parse --show-toplevel 2>/dev/null || true)" != "$FES_SOURCE" ] || \
     [ "$(git -C "$FES_SOURCE" rev-parse HEAD 2>/dev/null || true)" != "$SW_HEAD" ] || \
     ! SOURCE_STATUS=$(git -C "$FES_SOURCE" status --porcelain --untracked-files=normal -- . ':(exclude)OWNER') || \
     [ -n "$SOURCE_STATUS" ]; then
    echo NOTSTARTED > "$D/verdict"; echo "HIL_DE25_EXISTING_SOURCE is not a clean exact-head checkout"; exit 3
  fi
else
  bash "$POLICY_DIR/de25-source-clone.sh" "$SOURCE_BASE" >"$D/logs/source-clone.log" 2>&1 || true
  FES_SOURCE=$ROOT/wt
  if [ "$(git -C "$FES_SOURCE" rev-parse HEAD 2>/dev/null || true)" != "$SW_HEAD" ]; then
    FES_SOURCE=$D/fes-source
    git -C "$SOURCE_BASE" fetch origin "$SW_HEAD" >"$D/logs/source-fetch.log" 2>&1 || true
    if ! git -C "$SOURCE_BASE" cat-file -e "$SW_HEAD^{commit}" 2>/dev/null || \
       ! git -C "$SOURCE_BASE" worktree add --detach "$FES_SOURCE" "$SW_HEAD" >"$D/logs/source-worktree.log" 2>&1; then
      echo "NOTSTARTED" > "$D/verdict"; echo "could not prepare exact-head source $SW_HEAD"; exit 3
    fi
    SOURCE_WORKTREE=$FES_SOURCE
  fi
fi
[ "$(git -C "$FES_SOURCE" rev-parse HEAD)" = "$SW_HEAD" ] || { echo NOTSTARTED > "$D/verdict"; exit 3; }
# Directory that contains de25_menu_ready.py. The deployed runner is copied to
# ~/lander-hilq/hil-de25-core.sh, so POLICY_DIR/.. is /home/deano and is not
# the checkout. HIL_DE25_MENU_SCRIPTS is the override and does not fall
# through when the module is missing. Otherwise search the exact-head checkout,
# the directory beside this script, then the retained worktree. A missing
# module stops the run before the claim (NOTSTARTED).
resolve_menu_scripts(){
  local candidate
  if [ -n "${HIL_DE25_MENU_SCRIPTS:-}" ]; then
    if [ ! -f "$HIL_DE25_MENU_SCRIPTS/de25_menu_ready.py" ]; then
      echo "HIL_DE25_MENU_SCRIPTS has no de25_menu_ready.py: $HIL_DE25_MENU_SCRIPTS"
      return 1
    fi
    MENU_SCRIPTS=$(cd -P -- "$HIL_DE25_MENU_SCRIPTS" && pwd)
  else
    MENU_SCRIPTS=
    for candidate in "${FES_SOURCE:-}/scripts" "$POLICY_DIR/.." "${ROOT:-}/wt/scripts"; do
      [ -n "$candidate" ] && [ -f "$candidate/de25_menu_ready.py" ] || continue
      MENU_SCRIPTS=$(cd -P -- "$candidate" && pwd)
      break
    done
    if [ -z "${MENU_SCRIPTS:-}" ]; then
      echo "DE25 MENU check needs scripts/de25_menu_ready.py (set HIL_DE25_MENU_SCRIPTS)"
      return 1
    fi
  fi
  # A file that cannot be imported must not claim a kit and then fail the marker.
  if ! python3 - "$MENU_SCRIPTS" <<'PY'
import sys
sys.path.insert(0, sys.argv[1])
from de25_menu_ready import statuses_settled, serial_ready
assert callable(statuses_settled) and callable(serial_ready)
PY
  then
    echo "DE25 MENU helper failed to import from $MENU_SCRIPTS"
    unset MENU_SCRIPTS
    return 1
  fi
  printf 'menu_scripts=%s\n' "$MENU_SCRIPTS" > "$D/out/menu-scripts.txt"
  return 0
}
if ! resolve_menu_scripts; then
  echo NOTSTARTED > "$D/verdict"
  exit 3
fi
# A head builds only against a base with its own kernel source record; the bases lie side by side.
if ! D25_SW_IMAGE=$(python3 "$POLICY_DIR/de25_sw_base.py" "$FES_SOURCE" 2>"$D/logs/kit-software-base.log"); then
  echo NOTSTARTED > "$D/verdict"; echo "no DE25 kit-software base for this head: $(cat "$D/logs/kit-software-base.log")"; exit 3
fi
SW_OUT=$D/kit-software
if ! python3 "$FES_SOURCE/scripts/kit_software.py" \
  --base "$D25_SW_BASE" --base-sha256 f6630dea5e0a4c9274a7787091dd306f06fddfb48beb3e2f047e4bf08fdd3a0b \
  --version "de25-hilq-${SW_HEAD:0:12}" --output "$SW_OUT" --board de25-nano \
  --de25-static-expansion 0 --de25-image "$D25_SW_IMAGE" >"$D/logs/kit-software-build.log" 2>&1; then
  echo NOTSTARTED > "$D/verdict"; echo "exact-head managed DE25 kit-software build failed"; exit 3
fi
SW_BUNDLE=$SW_OUT/bundle.tar
SW_RUNTIME_SHA=$(python3 "$FES_SOURCE/scripts/de25_kit_software.py" runtime-digest --bundle "$SW_BUNDLE" --head "$SW_HEAD") || {
  echo NOTSTARTED > "$D/verdict"; echo "exact-head software bundle validation failed"; exit 3;
}
SW_BUNDLE_ID=$(python3 - "$SW_OUT/receipt.json" <<'PY'
import json,sys
r=json.load(open(sys.argv[1])); print(r.get('bundle',{}).get('id') or r.get('id') or '')
PY
)
[[ "$SW_BUNDLE_ID" =~ ^[0-9a-f]{64}$ ]] || { echo NOTSTARTED > "$D/verdict"; echo "invalid software bundle ID"; exit 3; }
# Verify every exact sealed package before claiming the kit or activating candidate software.
# core-build.result holds one line per package: DONE <fcore> <sha256> [<slug>].
[ -s "$B/core-build.result" ] || { echo NOTSTARTED > "$D/verdict"; echo "exact-head sealed package missing"; exit 3; }
mapfile -t PACKAGE_LINES < "$B/core-build.result"
PKGS=(); PKG_SHAS=(); CORE_IDS=(); SLUGS=()
for LINE in "${PACKAGE_LINES[@]}"; do
  read -r STATE PKG PKG_SHA SLUG EXTRA <<< "$LINE"
  [ "$STATE" = DONE ] && [ -f "$PKG" ] && [ -z "$EXTRA" ] || { echo NOTSTARTED > "$D/verdict"; echo "exact-head sealed package missing"; exit 3; }
  ACTUAL=$(sha256sum "$PKG" | cut -d' ' -f1)
  [ "$ACTUAL" = "$PKG_SHA" ] || { echo NOTSTARTED > "$D/verdict"; echo "sealed package digest mismatch"; exit 3; }
  CORE_ID=$(python3 - "$PKG" <<'PY' || { echo NOTSTARTED > "$D/verdict"; echo "sealed package manifest invalid"; exit 3; }
import sys,tarfile,tomllib
with tarfile.open(sys.argv[1], 'r:*') as archive:
    member=archive.extractfile('manifest.toml')
    if member is None: raise SystemExit('package manifest missing')
    print(tomllib.loads(member.read().decode())['core']['id'])
PY
)
  SLUG=${SLUG:-$CORE_ID}
  # FES cores are fes.*; MiSTer ports (ADR 0011) are mister.*.
  [[ "$SLUG" =~ ^(fes|mister)\.[a-z0-9][a-z0-9._-]*$ ]] || { echo NOTSTARTED > "$D/verdict"; echo "invalid package slug $SLUG"; exit 3; }
  for SEEN in "${SLUGS[@]}"; do [ "$SEEN" != "$SLUG" ] || { echo NOTSTARTED > "$D/verdict"; echo "package $SLUG listed twice"; exit 3; }; done
  PKGS+=("$PKG"); PKG_SHAS+=("$ACTUAL"); CORE_IDS+=("$CORE_ID"); SLUGS+=("$SLUG")
done
N_PKGS=${#PKGS[@]}
[ "$N_PKGS" -ge 1 ] || { echo NOTSTARTED > "$D/verdict"; echo "exact-head sealed package missing"; exit 3; }
# Preflight the disk fixtures and prepare any generic package smoke before the claim.
PC386_SMOKE="$POLICY_DIR/../de25_pc386_smoke.py"; [ -f "$PC386_SMOKE" ] || PC386_SMOKE="$FES_SOURCE/scripts/de25_pc386_smoke.py"
# This script passes the smoke tools its own options. A nightly can test a
# package whose head is older than this script, so it uses this checkout's tools.
SMOKE_TOOLS="$FES_SOURCE/scripts"; [ -z "${FES_NIGHTLY_CORE:-}" ] || SMOKE_TOOLS="$POLICY_DIR/.."
PC386_DRIVES=${FES_DE25_PC386_DRIVES:-/home/deano/fes-drives/pc386/by-name}
NEEDS_CORE_SMOKE=0
for i in "${!PKGS[@]}"; do
  case "${CORE_IDS[$i]}" in
    fes.menu) ;;
    fes.nds)
      # No generic launch exists for DS. Verify the sealed archive, original
      # family cards and client before contacting the target or activating software.
      NDS_SMOKE=$TMPDIR_PATH/nds-smoke
      NDS_DIR=$TMPDIR_PATH/nds-$i
      NDS_OPTIONS=(--output "$NDS_DIR")
      if [ -n "${FES_DE25_NDS_CARDS:-}" ]; then NDS_OPTIONS+=(--prebuilt "$FES_DE25_NDS_CARDS"); fi
      if [ "${DE25_POOL_HELD:-}" != 1 ] || [ "${DE25_SERIAL:-}" != "$SERIAL" ] || [ -z "${DE25_CLAIM_TOKEN:-}" ] ||
         ! (cd "$FES_SOURCE/sources/FogCast" &&
            timeout 900 go build -mod=readonly -buildvcs=false -o "$NDS_SMOKE" "$SMOKE_TOOLS/powerboat/de25_nds_smoke/main.go") >>"$D/logs/nds-preflight.log" 2>&1 ||
         ! timeout 240 python3 "$SMOKE_TOOLS/de25_nds_fixture.py" --package "${PKGS[$i]}" "${NDS_OPTIONS[@]}" >>"$D/logs/nds-preflight.log" 2>&1 ||
         ! C_PKG="${PKGS[$i]}" C_PKG_SHA256="${PKG_SHAS[$i]}" C_NDS_DIR="$NDS_DIR" "$NDS_SMOKE" --preflight >>"$D/logs/nds-preflight.log" 2>&1; then
        echo NOTSTARTED > "$D/verdict"
        echo "DE25 DS needs a pool claim, all reviewed test cards and an exact family package"
        exit 3
      fi
      ;;
    fes.pc386|fes.pcp5)
      if ! python3 "$PC386_SMOKE" --preflight --drives "$PC386_DRIVES" --head "$HEAD" \
        --package "${PKGS[$i]}" --slug "${SLUGS[$i]}" >>"$D/logs/pc386-preflight.log" 2>&1; then
        echo NOTSTARTED > "$D/verdict"
        echo "DE25 pc386 fixtures or package failed preflight"
        exit 3
      fi
      ;;
    *) NEEDS_CORE_SMOKE=1 ;;
  esac
done
# Several ports show and play nothing without a game, which cannot be shipped.
# Their games come from this host's own files, and go when the run ends.
HIL_GAMES=$TMPDIR_PATH/games
if [[ " ${CORE_IDS[*]}" = *" mister."* || " ${CORE_IDS[*]}" = *" fes."* ]] &&
   ! python3 "$SMOKE_TOOLS/powerboat/de25_hil_games.py" --out "$HIL_GAMES" "${CORE_IDS[@]}" >"$D/logs/games.log" 2>&1; then
  echo NOTSTARTED > "$D/verdict"; echo "could not stage the test games: $(tail -n 1 "$D/logs/games.log")"; exit 3
fi
# A native family's own free ROM image, if it has one, starts its cores
# (docs/native-core-repos.md). Other packages keep hil_rom.py's table.
SMOKE_ROMS=$TMPDIR_PATH/smoke-roms; mkdir -p "$SMOKE_ROMS"
for i in "${!PKGS[@]}"; do
  [ "${CORE_IDS[$i]}" != fes.nds ] || continue  # All diagnostic cards were verified above.
  tar -xOf "${PKGS[$i]}" manifest.toml | grep '^repository = "https://github.com/fes-system/fes-' >/dev/null || continue
  if ! python3 "$SMOKE_TOOLS/native_core.py" smoke-rom --package "${PKGS[$i]}" --output "$SMOKE_ROMS/${CORE_IDS[$i]}" >"$D/logs/smoke-rom.log" 2>&1; then
    echo NOTSTARTED > "$D/verdict"; echo "could not fetch the smoke ROM of ${CORE_IDS[$i]}: $(tail -n 1 "$D/logs/smoke-rom.log")"; exit 3
  fi
done
if [ "$NEEDS_CORE_SMOKE" = 1 ]; then
  SMOKE_DRIVER=$TMPDIR_PATH/hil-de25-core.py
  cp "$Q/hilcore.py" "$SMOKE_DRIVER"
  export FES_HIL_PATCH_CORES="${CORE_IDS[*]}"
  python3 - "$SMOKE_DRIVER" <<'PY' || { echo NOTSTARTED > "$D/verdict"; echo "D25 smoke patch generation failed"; exit 3; }
from pathlib import Path
import os
import sys
p=Path(sys.argv[1]); s=p.read_text(); old='ORIGIN = "http://127.0.0.1:8787"'
new='''ORIGIN = os.environ.get("C_API", "http://127.0.0.1:8787")
def home_frame_ok(name, s):
    # The grab's own bright_frac covers only the middle of the picture, which is
    # black when Home opens on a tab with an empty page. Judge the whole saved
    # frame, where the tab bar and the page text always show.
    if not s:
        return False
    try:
        pixels = subprocess.run(
            ["ffmpeg", "-nostdin", "-loglevel", "error", "-i", str(FR / (name + ".png")), "-f", "rawvideo", "-pix_fmt", "gray", "-"],
            stdin=subprocess.DEVNULL, capture_output=True, timeout=15, check=True).stdout
    except (OSError, subprocess.SubprocessError):
        return False
    s["frame_bright_frac"] = round(sum(level > 40 for level in pixels) / max(1, len(pixels)), 4)
    return s["frame_bright_frac"] > 0.001'''
if old not in s: raise SystemExit('HIL smoke API declaration changed')
s=s.replace(old,new,1)
for old_home, new_home, err in (
    ('s = HOME = grab("00-home", 3); check("home_renders", s and s["bright_frac"] > 0.01, str(s))',
     's = HOME = grab("00-home", 3); check("home_renders", home_frame_ok("00-home", s), str(s))',
     'HIL smoke home renders check changed'),
    ('s = grab("20-home-after-stop", 2); check("home_after_stop", s and s["bright_frac"] > 0.01, str(s))',
     's = grab("20-home-after-stop", 2); check("home_after_stop", home_frame_ok("20-home-after-stop", s), str(s))',
     'HIL smoke home after stop check changed'),
):
    if old_home not in s: raise SystemExit(err)
    s=s.replace(old_home,new_home,1)
# The deployed smoke driver iterates the descriptor's ROM set. Check the
# bundled default for the named XT ROM, while leaving its ordinary ROM plan
# in place for every other core and ROM. A native family's smoke ROM joins the
# plan's table for its own core only, and never replaces an entry there.
old_entry = '        entry = req("/api/v1/library/core-entries", "entry", {"title": title, "package_id": pid}); game = entry["game_id"]'
new_entry = '''        if os.environ.get("C_CORE_ID") in ("mister.sprint1", "mister.sprint2", "mister.ultratank", "mister.solomonskey", "mister.ninjakun"):
            cli("scan-arcade-diagnostic", "scan", timeout=300)
            listed = req("/api/v1/games?q=synthetic", "games-arcade-diagnostic")
            import runpy
            fixtures = runpy.run_path(os.environ["C_ARCADE_FIXTURES"])
            game = fixtures["select"](os.environ["C_CORE_ID"], listed.get("games") or [])
            entry = {"core_id": os.environ["C_CORE_ID"], "game_id": game}
            check("synthetic_fixture", True, f"arcade diagnostic: {game}")
        elif os.environ.get("C_CORE_ID") == "mister.rshnatk":
            cli("scan-rshnatk", "scan", timeout=300)
            listed = req("/api/v1/games?q=synthetic", "games-rshnatk")
            import runpy
            select = runpy.run_path(os.environ["C_GAME_TOOL"])["select_rushnattack_diagnostic"]
            game = select(listed.get("games") or [])
            entry = {"core_id": "mister.rshnatk", "game_id": game}
            check("synthetic_fixture", True, f"Rush'n Attack diagnostic: {game}")
        elif os.environ.get("C_CORE_ID") == "mister.pong":
            cli("scan-pong", "scan", timeout=300)
            listed = req("/api/v1/games?q=Pong", "games-pong")
            import runpy
            select = runpy.run_path(os.environ["C_GAME_TOOL"])["select_pong"]
            game = select(listed.get("games") or [])
            entry = {"core_id": "mister.pong", "game_id": game}
            check("pong_fixture", True, f"Pong MRA: {game}")
        elif os.environ.get("C_CORE_ID") == "fes.model3":
            cli("scan-model3", "scan")
            listed = req("/api/v1/games?q=Virtua%20Fighter%203", "games-model3")
            matches = [g for g in (listed.get("games") or []) if g.get("system") == "model3"]
            matches.sort(key=lambda g: g.get("relative_path") != "vf3.zip")
            if not matches:
                raise RuntimeError("staged Model 3 smoke game Virtua Fighter 3 not found after scan")
            game = matches[0]["id"]
            entry = {"core_id": "fes.model3", "game_id": game}
        else:
            entry = req("/api/v1/library/core-entries", "entry", {"title": title, "package_id": pid}); game = entry["game_id"]'''
if old_entry in s:
    s = s.replace(old_entry, new_entry, 1)
elif set(os.environ.get("FES_HIL_PATCH_CORES", "").split()) & {"mister.rshnatk", "mister.pong"}:
    raise SystemExit('HIL smoke core-entry declaration changed')
elif set(os.environ.get("FES_HIL_PATCH_CORES", "").split()) & {
        "mister.sprint1", "mister.sprint2", "mister.ultratank", "mister.solomonskey", "mister.ninjakun"}:
    raise SystemExit('HIL smoke arcade-entry declaration changed')
old_rom = '        plan = hil_rom.rom_plan({"rom": rom}, entry.get("core_id"), current)'
new_rom = """        if entry.get("core_id") == "fes.pcxt-dos" and rom["id"] == "pcxt-firmware":
            import runpy
            expected = os.environ["C_PCXT_BIOS_SHA256"]
            check_default = runpy.run_path(os.environ["C_BOOT_SCREEN_TOOL"])["pcxt_default_rom"]
            default_ok = check_default(current, expected)
            check("fes_xt_default", default_ok,
                  f"expected FES XT upload {expected}; bundled {current.get('bundled_media_id')}")
            if not default_ok:
                raise RuntimeError("FES XT firmware default missing or differs from the staged image")
            plan = None
        else:
            smoke_rom = Path(os.environ.get("C_SMOKE_ROM") or "/nonexistent")
            if smoke_rom.is_file():
                import hashlib
                hil_rom.SOURCES.setdefault(entry.get("core_id"),
                    (str(smoke_rom), hashlib.sha256(smoke_rom.read_bytes()).hexdigest()))
            plan = hil_rom.rom_plan({"rom": rom}, entry.get("core_id"), current)"""
if old_rom not in s: raise SystemExit('HIL smoke ROM plan changed')
s=s.replace(old_rom, new_rom, 1)
old_idle = """    rc, lc = kit("curl -s -m5 --unix-socket /run/fogcast/local-control.sock http://local-control/v1/local/status")
    check("idle_after_stop", '"phase":"idle"' in lc, lc[:160])"""
new_idle = "    idle = req('/api/v1/session', 'session-after-stop')\n    check('idle_after_stop', idle.get('state') == 'idle', str(idle.get('state')))"
if old_idle not in s: raise SystemExit('HIL smoke idle probe declaration changed')
s=s.replace(old_idle,new_idle,1)
old_install = '    inst = cli("core-install", "core-install", str(PKG)); pid = inst.get("package_id"); R["package_id"] = pid'
if old_install not in s: raise SystemExit('HIL smoke install declaration changed')
s=s.replace(old_install, '    ramtest_deadline = time.monotonic() + 900\n' + old_install, 1)
old_frames = '    s1 = grab("10-core", 1, settle_bad_shas=bad); s2 = grab("11-core", 10, settle_bad_shas=bad)'
new_frames = old_frames + """
    tool = os.environ.get("C_BOOT_SCREEN_TOOL", "")
    core_id = os.environ.get("C_CORE_ID", "")
    if core_id in ("mister.sprint1", "mister.sprint2", "mister.ultratank", "mister.solomonskey", "mister.ninjakun"):
        import runpy
        frame_ok = runpy.run_path(os.environ["C_ARCADE_FIXTURES"])["frame_matches"]
        check("arcade_diagnostic_frame", frame_ok(core_id, s1) and frame_ok(core_id, s2), f"{s1} / {s2}")
    if core_id == "mister.rshnatk":
        import runpy
        frame_ok = runpy.run_path(os.environ["C_GAME_TOOL"])["rushnattack_diagnostic_frame"]
        check("rshnatk_diagnostic_frame", frame_ok(s1) and frame_ok(s2), f"{s1} / {s2}")
    if core_id == "fes.ramtest":
        # Bind RAM Tester progress to one package and runtime generation.
        # Repeated stale PASS frames cannot satisfy this gate.
        deadline = ramtest_deadline
        identity, end_identity = None, None
        stable, count, running_seen, continuity = 0, 0, False, False
        last_detail, settled = "", 0
        observations = []
        def observe_ramtest(frame):
            bs = subprocess.run([sys.executable, tool, "--core", core_id, str(frame)],
                                capture_output=True, text=True, timeout=180)
            detail = ""
            try:
                parsed = json.loads(bs.stdout)
                detail = parsed.get("frames", {}).get(str(frame), {}).get("detail", "")
            except (ValueError, TypeError):
                pass
            observations.append({"frame": str(frame), "ok": bs.returncode == 0,
                                 "detail": detail, "error": bs.stderr.strip()})
            return bs.returncode, detail
        if tool and os.path.isfile(tool):
            import runpy
            ramtest_helpers = runpy.run_path(tool)
            advance = ramtest_helpers["ramtest_transition"]
            session_bound = ramtest_helpers["ramtest_session_bound"]
            session_identity = ramtest_helpers["ramtest_session_identity"]
            settle = ramtest_helpers["ramtest_settled"]
            settled_frames = ramtest_helpers["RAMTEST_SETTLED_FRAMES"]
            identity = session_identity(ss)
            initial_after = req("/api/v1/session", "ramtest-session-initial-after")
            continuity = session_bound(ss, initial_after, game, pid, TARGET, os.environ.get("C_TARGET_ID", ""))
            for name in ("10-core", "11-core"):
                if not continuity:
                    break
                frame = FR / (name + ".png")
                if not frame.is_file() or time.monotonic() >= deadline:
                    stable = 0
                    continue
                rc, detail = observe_ramtest(frame)
                running_seen, stable = advance(running_seen, stable, rc == 0, detail)
                last_detail, settled = settle(last_detail, settled, detail)
            # Stop once two passing frames follow RUNNING, or once the tester's
            # result has settled (it has finished; waiting changes nothing).
            while continuity and time.monotonic() < deadline and stable < 2 and settled < settled_frames:
                name = f"ramtest-{count:03d}"
                count += 1
                before_frame = req("/api/v1/session", name + "-session-before")
                continuity = session_bound(ss, before_frame, game, pid, TARGET, os.environ.get("C_TARGET_ID", ""))
                if not continuity:
                    break
                captured = grab(name, 10)
                after_frame = req("/api/v1/session", name + "-session-after")
                continuity = session_bound(ss, after_frame, game, pid, TARGET, os.environ.get("C_TARGET_ID", ""))
                if not continuity:
                    break
                frame = FR / (name + ".png")
                if time.monotonic() >= deadline:
                    break
                if not captured or not frame.is_file():
                    observations.append({"frame": str(frame), "ok": False, "error": "capture failed"})
                    stable = 0
                    continue
                rc, detail = observe_ramtest(frame)
                running_seen, stable = advance(running_seen, stable, rc == 0 and time.monotonic() < deadline, detail)
                last_detail, settled = settle(last_detail, settled, detail)
        end = req("/api/v1/session", "ramtest-session-after")
        if tool and os.path.isfile(tool):
            end_identity = session_identity(end)
        bound = bool(tool and os.path.isfile(tool) and continuity and session_bound(ss, end, game, pid, TARGET, os.environ.get("C_TARGET_ID", "")) and
                     time.monotonic() < deadline)
        (OUT / "ramtest-screen.json").write_text(json.dumps({"observations": observations,
            "identity": identity, "final_identity": end_identity, "running_seen": running_seen,
            "stable_pass": stable >= 2, "bound": bound, "settled": settled >= settled_frames,
            "final_detail": last_detail}, indent=2))
        passed = bound and running_seen and stable >= 2
        if passed:
            why = "fresh 128-MiB SDRAM RUNNING to two PASS frames; both LPDDR banks untested"
        elif settled >= settled_frames and not running_seen:
            why = ("tester finished before the first captured frame (no RUNNING seen), so the result is "
                   "not proven to be this launch's; final screen: " + last_detail)
        elif settled >= settled_frames:
            why = "tester finished without two PASS frames; final screen: " + last_detail
        else:
            why = "no bound RUNNING to stable PASS transition before deadline"
        check("ramtest_sdram", passed, why)
    elif tool and os.path.isfile(tool):
        names = ("10-core", "11-core")
        if core_id == "fes.pcxt-dos" and VID.startswith(("http://", "https://")):
            raw_url = ORIGIN + "/api/v1/session/frame?source=raw&format=png"
            names = ("10-core-raw", "11-core-raw")
            for name in names:
                grab(name, 1, video=raw_url)
        if core_id == "fes.amiga" or core_id.startswith("fes.amiga-"):
            # The Amiga's own diagnostic takes some seconds, then shows its result.
            import runpy
            unfinished = runpy.run_path(tool)["amiga_unfinished"]
            wait_until = time.monotonic() + 90
            while time.monotonic() < wait_until and any(unfinished(str(FR / (n + ".png"))) for n in names):
                for name in names:
                    grab(name, 3)
        frames = [str(FR / (n + ".png")) for n in names if (FR / (n + ".png")).is_file()]
        flags = ["--pcxt-fes-xt"] if core_id == "fes.pcxt-dos" else []
        bs = subprocess.run([sys.executable, tool, "--core", core_id, *flags, *frames], capture_output=True, text=True, timeout=180)
        (OUT / "boot-screen.json").write_text(bs.stdout + bs.stderr)
        if bs.returncode != 3:
            check("boot_screen", bs.returncode == 0 and len(frames) == 2, bs.stdout.strip()[:400])"""
if old_frames not in s: raise SystemExit('HIL smoke core frame capture changed')
s=s.replace(old_frames,new_frames,1)
old_video = '    check("core_video", ok, f"{s1} / {s2} (bright_frac info only)")'
new_video = """
    # Conformance steps from config/de25-conformance.json: HID taps through the
    # host's confirmed tap, a relative mouse move, and media changes through
    # the FogCast CLI, each judged on the HDMI capture. Exit 3 means the core
    # has no steps yet. Declared media and mouse interfaces that no step
    # covers are recorded as pending rather than passed.
    tool = os.environ.get("C_CONFORMANCE_TOOL", "")
    if tool and os.path.isfile(tool):
        conformance_video = (ORIGIN + "/api/v1/session/frame?source=raw&format=png"
                             if os.environ.get("C_CORE_ID") == "mister.pong" else VID)
        cf_cmd = [sys.executable, tool, "--core", os.environ.get("C_CORE_ID", ""), "--package", str(PKG),
            "--api", ORIGIN, "--fogcast", FOGCAST, "--video", conformance_video, "--out", str(OUT / "conformance"),
            "--kit", os.environ["C_KIT"], "--package-id", str(pid)]
        if os.path.isdir(os.environ.get("C_GAMES", "")):
            cf_cmd += ["--games", os.environ["C_GAMES"]]
        if os.environ.get("C_SKIP_HDMI_AUDIO") == "1":
            cf_cmd.append("--skip-hdmi-audio")
            cf_cmd.extend(["--audio-url", ORIGIN + "/api/v1/session/audio/stream?format=wav"])
        cf = subprocess.run(cf_cmd,
            capture_output=True, text=True, timeout=1200)
        (OUT / "conformance.log").write_text(cf.stdout + cf.stderr)
        if cf.returncode != 3:
            try:
                report = json.loads(cf.stdout)
            except ValueError:
                report = {}
            R["conformance_pending"] = report.get("pending")
            for name, v in (report.get("checks") or {}).items():
                check(name, v.get("ok") is True, str(v.get("detail", ""))[:400])
            check("conformance", cf.returncode == 0 and report.get("verdict") == "PASS", f"rc={cf.returncode}")
            # A core whose spec states why it shows nothing without media (the
            # SNES console's own black screen) has no core_video check.
            if report.get("no_media_video"):
                R["core_video_not_applicable"] = report["no_media_video"]
    if not R.get("core_video_not_applicable"):
        check("core_video", ok, f"{s1} / {s2} (bright_frac info only)")"""
if old_video not in s: raise SystemExit('HIL smoke core video check changed')
s=s.replace(old_video,new_video,1)
http_grab_wrapper = """
_fes_orig_grab = grab
def grab(name, delay=2, settle_bad_shas=None, video=None):
    global VID
    url = video or VID
    if (os.environ.get("C_CORE_ID") in ("mister.pong", "mister.rshnatk", "mister.sprint1", "mister.sprint2", "mister.ultratank", "mister.solomonskey", "mister.ninjakun")
            and name in ("10-core", "11-core")):
        url = ORIGIN + "/api/v1/session/frame?source=raw&format=png"
    # The physical capture remains available for MENU and speaker checks on
    # HDMI-equipped kits. The guest viewport uses the native capture API.
    if (os.environ.get("C_CORE_ID") == "fes.pcxt-dos"
            and name in ("00-home", "20-home-after-stop")
            and os.environ.get("C_SKIP_HDMI_AUDIO") != "1"):
        url = "/dev/v4l/by-id/fes-ms2109-hil"
    if not str(url).startswith(("http://", "https://")):
        previous = VID
        try:
            VID = url
            return _fes_orig_grab(name, delay, settle_bad_shas=settle_bad_shas)
        finally:
            VID = previous
    import hashlib, struct, urllib.request
    opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))
    png_path = FR / (name + ".png")
    time.sleep(delay)
    def capture():
        try:
            with opener.open(urllib.request.Request(url), timeout=15) as resp:
                data = resp.read(16 * 1024 * 1024)
            if len(data) < 24 or data[:8] != b"\\x89PNG\\r\\n\\x1a\\n" or data[12:16] != b"IHDR":
                raise ValueError("invalid PNG response")
            w, h = struct.unpack(">II", data[16:24])
            png_path.write_bytes(data)
            decoded = subprocess.run(
                ["ffmpeg", "-nostdin", "-loglevel", "error", "-i", str(png_path), "-f", "rawvideo", "-pix_fmt", "rgb24", "-"],
                stdin=subprocess.DEVNULL, capture_output=True, timeout=15, check=True).stdout
            if w <= 0 or h <= 0 or len(decoded) != w * h * 3:
                raise ValueError("invalid RGB frame")
            bright = total = 0
            hsh = hashlib.sha256()
            for y in range(h // 4, h * 3 // 4, 4):
                for x in range(w // 4, w * 3 // 4, 4):
                    offset = (y * w + x) * 3
                    pixel = decoded[offset:offset + 3]
                    hsh.update(pixel)
                    bright += sum(pixel) > 120
                    total += 1
            frame = {"w": w, "h": h, "center_sha": hsh.hexdigest()[:16],
                     "bright_frac": round(bright / max(1, total), 4)}
            if (os.environ.get("C_CORE_ID") in ("mister.sprint1", "mister.sprint2", "mister.ultratank", "mister.solomonskey", "mister.ninjakun")
                    and name in ("10-core", "11-core")):
                # Average 8x8 regions of the unscaled RGB frame. This retains
                # the diagnostic's spatial pattern while tolerating a few
                # moving sprite pixels between otherwise valid frames.
                sums, counts = [0] * 64, [0] * 64
                for y in range(h):
                    for x in range(w):
                        cell = (y * 8 // h) * 8 + x * 8 // w
                        offset = (y * w + x) * 3
                        sums[cell] += sum(decoded[offset:offset + 3])
                        counts[cell] += 3
                if not all(counts):
                    raise ValueError("frame is too small for diagnostic grid")
                frame["arcade_grid"] = bytes(a // b for a, b in zip(sums, counts)).hex()
            return frame
        except urllib.error.HTTPError as error:
            # HTTPError.__str__ omits the API's error code and message. Keep a
            # bounded response body so a failed capture can be diagnosed.
            try:
                detail = error.read(1024).decode("utf-8", errors="replace")
            except OSError:
                detail = ""
            log("native capture failed", name, str(error), detail)
            return None
        except (OSError, ValueError, subprocess.SubprocessError) as error:
            log("native capture failed", name, str(error))
            return None
    if settle_bad_shas is not None:
        result = settle_frame(capture, lambda frame: frame["center_sha"] not in settle_bad_shas,
                              timeout=10.0, interval=1.5)
    else:
        result = None
        for attempt in range(6):
            result = capture()
            if result is not None:
                break
            if attempt < 5:
                time.sleep(1.5)
    log("native grab", name, result)
    return result
"""
# In the deployed driver the main smoke runs at module scope. Older test
# drivers place the smoke in run(). Both insert after the original grab.
anchor_run = '\nFOGCAST = os.environ.get("C_FOGCAST")'
if anchor_run not in s:
    anchor_run = "\ndef run("
if anchor_run not in s:
    raise SystemExit('HIL smoke capture insertion point changed')
s = s.replace(anchor_run, "\n" + http_grab_wrapper + anchor_run, 1)
old_ready = '    ok = core_video_ready(s1, bad, {(HOME or {}).get("center_sha")})'
if old_ready not in s:
    raise SystemExit('HIL smoke core video readiness check changed')
s = s.replace(old_ready, old_ready + """
    if os.environ.get("C_CORE_ID") == "fes.pcxt-dos" and VID.startswith(("http://", "https://")):
        ok = (bool(s1) and s1.get("settled") is True
              and (s1.get("w"), s1.get("h")) == (1280, 720)
              and s1.get("center_sha") not in bad
              and s1.get("center_sha") != (HOME or {}).get("center_sha"))
    elif os.environ.get("C_CORE_ID") in ("mister.pong", "mister.rshnatk", "mister.sprint1", "mister.sprint2", "mister.ultratank", "mister.solomonskey", "mister.ninjakun") or VID.startswith(("http://", "https://")):
        ok = (bool(s1) and s1.get("settled") is True
              and (s1.get("w") or 0) > 0 and (s1.get("h") or 0) > 0
              and s1.get("center_sha") not in bad
              and s1.get("center_sha") != (HOME or {}).get("center_sha"))""", 1)
compile(s, str(p), 'exec')
if 'C_API' not in s or 'session-after-stop' not in s or 'boot-screen.json' not in s or 'C_CONFORMANCE_TOOL' not in s or 'ramtest_sdram' not in s or 'ramtest_deadline' not in s or 'home_frame_ok' not in s: raise SystemExit('D25 smoke patch verification failed')
p.write_text(s)
PY
  unset FES_HIL_PATCH_CORES
fi
if [ "${DE25_POOL_HELD:-0}" = 1 ]; then
  [ "${DE25_SERIAL:-}" = "$SERIAL" ] || { echo "DE25_POOL_HELD serial mismatch (${DE25_SERIAL:-} != $SERIAL)"; echo NOTSTARTED > "$D/verdict"; exit 3; }
  if [ -n "${DE25_RUN_DIR:-}" ]; then
    python3 - "$D" "$DE25_RUN_DIR" <<'PY' || { echo "DE25_RUN_DIR mismatch ($DE25_RUN_DIR != $D)"; echo NOTSTARTED > "$D/verdict"; exit 3; }
import os, sys
if not sys.argv[2].strip() or os.path.realpath(sys.argv[1]) != os.path.realpath(sys.argv[2]):
    raise SystemExit(1)
PY
  fi
  last=$(awk '/^## /{line=$0} END{print line}' "$STATUS")
  case "$last" in
    *"KIT D25 FREE (baseline verified)"*|*"KIT D25 IN USE ($SERIAL) — owner de25-pool-run"*) ;;
    *) echo "$SERIAL ledger is not FREE or held by de25-pool-run: $last"; echo NOTSTARTED > "$D/verdict"; exit 3 ;;
  esac
else
  exec 8>"$LOCK1" 9>"$LOCK2"
  flock -n 8 || { echo "$SERIAL status lock busy"; echo NOTSTARTED > "$D/verdict"; exit 3; }
  flock -n 9 || { echo "$SERIAL ledger lock busy"; echo NOTSTARTED > "$D/verdict"; exit 3; }
  last=$(awk '/^## /{line=$0} END{print line}' "$STATUS")
  [[ "$last" == *"KIT D25 FREE (baseline verified)"* ]] || { echo "$SERIAL ledger is not FREE: $last"; echo NOTSTARTED > "$D/verdict"; exit 3; }
fi
python3 - "$BASE" <<'PY'
import json,os,sys
b=json.load(open(sys.argv[1]))
assert b['kit_id']==os.environ['KIT_ID'] and b['serial']==os.environ['SERIAL']
assert b['target_id']==os.environ['TARGET_ID']
PY
TAG="lander-hilq $KIT fes#$PR @ $HEAD"
printf '\n## KIT D25 IN USE (%s) — owner HILQ, PR %s, head %s, scope exact-head package HIL; evidence %s; started %s.\n' "$KIT_ID" "$PR" "$HEAD" "$D" "$(date -Is)" >> "$STATUS"
CLAIMED=1
rm -f "$D/out/restore-verification.json" "$D/out/restore-verification-first.json" \
      "$D/out/restore-verification-recheck.json" "$D/out/menu-baseline-package.txt" \
      "$D/out/menu-baseline-package.claim"
echo "START $TAG" | tee -a "$D/logs/driver.log"
PASS=0; RESTORE=0; HOSTPID=; SWAP_HOME=$D/private-home; API=127.0.0.1:$API_PORT
fail(){ echo "$*" | tee -a "$D/logs/driver.log"; }
# The schema of the kit's games library: SQLite keeps user_version in bytes
# 60-63 of the file header. Prints nothing when the kit has no library yet.
kit_library_schema(){
  local bytes
  bytes=$(/home/deano/lander-hilq/kits/kssh "$1" 'f=/run/fogcast/fesdata3/fogcast-host/state/library.sqlite3; [ ! -f "$f" ] || dd if="$f" bs=1 skip=60 count=4 2>/dev/null | od -An -tu1') || return 1
  set -- $bytes
  [ $# = 4 ] || return 0
  echo $(( ($1 << 24) | ($2 << 16) | ($3 << 8) | $4 ))
}
# Verify the authenticated network endpoint's independent hardware identity before mutation.
if ! /home/deano/lander-hilq/kits/kssh "$KIT" "test \"\$(cat /sys/class/net/eth0/address)\" = $MAC" >"$D/logs/identity.txt" 2>&1; then fail "network MAC identity check failed"; echo NOTSTARTED > "$D/verdict"; exit 3; fi
# Kit software can't open a games library newer than its own catalog schema:
# it never reports ready and the kit rolls back. Leave the kit untouched and
# say why, so the nightly holds the cell instead of failing it.
SW_SCHEMA=$(sed -n 's/^const schemaVersion = \([0-9][0-9]*\)$/\1/p' "$FES_SOURCE/sources/FogCast/catalog/schema.go")
KIT_SCHEMA=$(kit_library_schema "$KIT" || true)
if [ -n "$SW_SCHEMA" ] && [ -n "$KIT_SCHEMA" ] && [ "$KIT_SCHEMA" -gt "$SW_SCHEMA" ]; then
  printf 'needs software: the kit games library is catalog schema %s; kit software from %s opens schema %s at most\n' \
    "$KIT_SCHEMA" "${SW_HEAD:0:12}" "$SW_SCHEMA" | tee "$D/out/needs-software.txt" | tee -a "$D/logs/driver.log"
  echo NEEDSSOFTWARE > "$D/verdict"; exit 3
fi
# Copy the host library to a run-local home and point a private API at the kit.
# Enable remote input: without it the host has no input bridge, so attach,
# tap and event all fail and no typed key reaches the core (fes#2262).
mkdir -p "$SWAP_HOME/.config/fogcast" "$SWAP_HOME/.local/share" "$SWAP_HOME/bin"
# Every smoke installs its own package and imports its own ROMs, disks and
# fixtures, so the private host starts from an empty data folder. Copying the
# shared host's library would tie an older head's host to whatever schema the
# shared host has migrated to since, and that host then refuses to start.
CHECKED_OUT_HEAD=$(git -C "$FES_SOURCE" rev-parse HEAD)
[ "$CHECKED_OUT_HEAD" = "$SW_HEAD" ] || { fail "private host source is not exact head ($CHECKED_OUT_HEAD)"; echo NOTSTARTED > "$D/verdict"; exit 3; }
if ! (cd "$FES_SOURCE/sources/FogCast" && GOFLAGS='-mod=readonly -buildvcs=false' timeout 900 go build -buildvcs=false -o "$SWAP_HOME/bin/fogcast-api" ./cmd/fogcast-api && GOFLAGS='-mod=readonly -buildvcs=false' timeout 900 go build -buildvcs=false -o "$SWAP_HOME/bin/fogcast" ./cmd/fogcast) >"$D/logs/private-host-build.log" 2>&1; then
  fail "exact-head private FogCast API/CLI build failed"; echo NOTSTARTED > "$D/verdict"; exit 3
fi
PRIVATE_API=$SWAP_HOME/bin/fogcast-api; PRIVATE_FOGCAST=$SWAP_HOME/bin/fogcast
AGENT_TOKEN=$(/home/deano/lander-hilq/kits/kssh "$KIT" 'grep "^token" /media/fat/fogcast/agent.toml | cut -d= -f2 | xargs')
[[ "$AGENT_TOKEN" =~ ^[A-Za-z0-9._~-]{32,256}$ ]] || { fail "could not read valid $SERIAL API credential"; echo NOTSTARTED > "$D/verdict"; exit 3; }
# The PC/XT FreeDOS shelf disk is a copy of the host's bundled FreeDOS disk,
# and pc386 defaults to the bundled free TimGM6mb General MIDI SoundFont.
# Stage the exact-head XT firmware, FreeDOS disk, and SoundFont.
BUNDLED=$SWAP_HOME/firmware
if ! (cd "$FES_SOURCE/scripts" && python3 -c 'import sys,bundled_firmware as b,recipes; b.stage(sys.argv[1], recipes.shared_cache_root() / "firmware", firmware=[e for e in b.FIRMWARE if e["id"] in ("freedos-xt-360", "fes-xt-bios", "timgm6mb")])' "$BUNDLED") >"$D/logs/bundled-firmware.log" 2>&1; then
  fail "could not stage bundled firmware, FreeDOS disk, and SoundFont"; echo NOTSTARTED > "$D/verdict"; exit 3
fi
HIL_GAMES="$HIL_GAMES" FOGCAST_BUNDLED_DIR="$BUNDLED" FOGCAST_AGENT_TOKEN="$AGENT_TOKEN" python3 - "$SWAP_HOME/.config/fogcast/config.toml" <<'PY'
from pathlib import Path
import json,os,re,sys
token=os.environ['FOGCAST_AGENT_TOKEN']
if not re.fullmatch(r'[A-Za-z0-9._~-]{32,256}', token): raise SystemExit('invalid kit credential')
def quote(value): return '"' + value.replace('\\','\\\\').replace('"','\\"') + '"'
src='selected_target = "de25"\nrequest_timeout_seconds = 5\nupload_timeout_seconds = 60\n\n[[targets]]\nname = "de25"\nenabled = true\naddress = "http://' + os.environ['ADDR'] + ':8182"\ntarget_id = "' + os.environ['TARGET_ID'] + '"\nagent = ' + quote(token) + '\n\n[remote_input]\nenabled = true\n'
src += '\n[firmware]\nbundled_dir = ' + quote(os.environ['FOGCAST_BUNDLED_DIR']) + '\n'
games=Path(os.environ['HIL_GAMES'])/'config.json'
games=json.loads(games.read_text()) if games.exists() else {'firmware':{},'mister':{},'libraries':[]}
src += ''.join(f'{key} = {quote(value)}\n' for key,value in games['firmware'].items())
if games['mister']:
    src += '\n[firmware.mister]\n' + ''.join(f'{key} = {quote(value)}\n' for key,value in games['mister'].items())
for library in games['libraries']:
    src += '\n[[libraries]]\n' + ''.join(f'{key} = {quote(value)}\n' for key,value in library.items())
p=Path(sys.argv[1]); p.write_text(src); p.chmod(0o600)
PY
unset AGENT_TOKEN
mkdir -p "$D/out/recordings"
env FOGCAST_RECORDING_DIR="$D/out/recordings" FOGCAST_RECORDING_ENCODER="$FES_SOURCE/scripts/pc386_native_capture.py" \
  HOME="$SWAP_HOME" XDG_CONFIG_HOME="$SWAP_HOME/.config" XDG_DATA_HOME="$SWAP_HOME/.local/share" \
  "$PRIVATE_API" --config "$SWAP_HOME/.config/fogcast/config.toml" --listen "$API" --headless >"$D/logs/private-host.log" 2>&1 & HOSTPID=$!
for i in $(seq 1 60); do curl --noproxy '*' -fsS "http://$API/api/v1/health" -o "$D/out/host-health-before.json" 2>/dev/null && break; sleep 1; done
if ! test -s "$D/out/host-health-before.json"; then fail "private D25 host did not become ready"; echo FAIL > "$D/verdict"; exit 1; fi
# Capture serial-bound state before the exact package is installed or launched.
cat > "$D/snapshot.py" <<'PY'
import hashlib,json,os,subprocess,sys,urllib.request
api,kit,dest=sys.argv[1:]
def get(url):
 with urllib.request.urlopen(url,timeout=15) as r: return json.load(r)
health=get(api+'/api/v1/health')
agent_health=json.loads(subprocess.check_output(['/home/deano/lander-hilq/kits/kssh',kit,'T=$(grep "^token" /media/fat/fogcast/agent.toml | cut -d= -f2 | xargs); curl -fsS -H "Authorization: Bearer $T" http://127.0.0.1:8182/v1/health'],text=True,timeout=20))
agent_status=json.loads(subprocess.check_output(['/home/deano/lander-hilq/kits/kssh',kit,'T=$(grep "^token" /media/fat/fogcast/agent.toml | cut -d= -f2 | xargs); curl -fsS -H "Authorization: Bearer $T" http://127.0.0.1:8182/v1/status'],text=True,timeout=20))
lease=json.loads(subprocess.check_output(['/home/deano/lander-hilq/kits/kssh',kit,'T=$(grep "^token" /media/fat/fogcast/agent.toml | cut -d= -f2 | xargs); curl -fsS -H "Authorization: Bearer $T" http://127.0.0.1:8182/v1/kit/lease'],text=True,timeout=20))
native=subprocess.check_output(['/home/deano/lander-hilq/kits/kssh',kit,"printf 'boot_id='; cat /proc/sys/kernel/random/boot_id; printf '\\nkernel='; uname -r; printf '\\nmac='; cat /sys/class/net/eth0/address; printf '\\nmounts\\n'; awk '$2==\"/\" || $2==\"/media/fat\" || $2==\"/run/fogcast/fesdata3\"' /proc/mounts"],text=True,timeout=20)
conn=(health.get('target') or {}).get('connection') or {}
serial=os.environ['SERIAL'] if kit==os.environ['KIT'] and native.split('mac=',1)[-1].splitlines()[0]==os.environ['MAC'] else ''
raw={'kit':os.environ['KIT_ID'],'serial':serial,'target_id':conn.get('target_id'),'boot_id':conn.get('boot_id'),'host_health':health,'agent_health':agent_health,'agent_status':agent_status,'lease':lease,'native_readonly':native,'native_sha256':hashlib.sha256(native.encode()).hexdigest()}
open(dest,'w').write(json.dumps(raw,indent=2,sort_keys=True)+'\n')
if not serial or raw['target_id']!=os.environ['TARGET_ID']: raise SystemExit(os.environ['SERIAL']+' identity mismatch')
PY
python3 "$D/snapshot.py" "http://$API" "$KIT" "$D/out/baseline-before.json" || { fail "before snapshot identity/preflight failed"; echo NOTSTARTED > "$D/verdict"; exit 3; }
# Check the kit against its recorded baseline before this job changes
# anything. A stale record (for example a boot_id from before a power cycle or
# card swap) otherwise shows up only after the package is installed, as a
# RESTORE_INCOMPLETE that no restore can clear. These are the same before_*
# checks de25_restore.py applies after the run.
BEFORE_CHECK_TOOL="$FES_SOURCE/scripts/de25_restore.py"
[ -f "$BEFORE_CHECK_TOOL" ] || BEFORE_CHECK_TOOL="$ROOT/wt/scripts/de25_restore.py"
before_check(){
  python3 "$BEFORE_CHECK_TOOL" --baseline "$BASE" --before "$D/out/baseline-before.json" \
    --after "$D/out/baseline-before.json" >"$D/out/baseline-before-verification.json" 2>"$D/logs/baseline-before-verification.log"
}
# Deano 2026-12-10, and the 2026-12-11 rule: a legitimate reboot changes only
# the boot ID. de25_restore.py accepts that when every substantive check passes
# and sets boot_id_changed. Re-record the boot ID (the record is backed up
# first) so the next run does not drift. Any other mismatch still blocks below.
BOOT_RERECORD=$POLICY_DIR/de25_boot_rerecord.py
before_check || true
if jq -e '.passed == true and .boot_id_changed == true' "$D/out/baseline-before-verification.json" >/dev/null 2>&1; then
  if [ -f "$BOOT_RERECORD" ] && \
      python3 "$BOOT_RERECORD" --baseline "$BASE" --before "$D/out/baseline-before.json" \
        --verification "$D/out/baseline-before-verification.json" --run-id "hilq-$(printf '%s' "$PR" | tr -c 'A-Za-z0-9._-' '_')-${HEAD:0:8}-pre" \
        --evidence "$D" >"$D/out/boot-rerecord.json" 2>"$D/logs/boot-rerecord.log"; then
    if jq -e '.rerecorded == true' "$D/out/boot-rerecord.json" >/dev/null; then
      RR_OLD=$(jq -r '.old_boot_id' "$D/out/boot-rerecord.json"); RR_NEW=$(jq -r '.new_boot_id' "$D/out/boot-rerecord.json")
      RR_BACKUP=$(jq -r '.backup' "$D/out/boot-rerecord.json")
      echo "baseline boot ID re-recorded: $RR_OLD -> $RR_NEW (backup $RR_BACKUP)" | tee -a "$D/logs/driver.log"
      printf -- '- %s %s baseline boot ID re-recorded by PR %s head %s: %s -> %s; only the boot ID differed; backup %s. Evidence %s\n' "$(date -Is)" "$KIT_ID" "$PR" "$HEAD" "$RR_OLD" "$RR_NEW" "$RR_BACKUP" "$D" >> "$STATUS"
    fi
  else
    RR_REASON=$(jq -r '.reason // "boot re-record failed"' "$D/out/boot-rerecord.json" 2>/dev/null || echo "boot re-record failed")
    fail "pre-mutation baseline boot re-record refused ($RR_REASON)"
    printf '\n## KIT D25 RESTORE_INCOMPLETE — %s; BASELINE_MISMATCH before any change: PR %s head %s found the kit off its recorded baseline %s (failed: %s). This job made no change to the kit. Check the kit, then rebase the record or recover the kit before dispatch. Evidence %s\n' "$KIT_ID" "$PR" "$HEAD" "$BASE" "$RR_REASON" "$D" >> "$STATUS"
    CLAIMED=0
    echo NOTSTARTED > "$D/verdict"; exit 3
  fi
fi
if ! before_check; then
  PRE_FAILED=$(jq -r '[(.checks // {}) | to_entries[] | select(.value != true) | .key | select(test("^(before_|native_state_matches_baseline|image_card_receipt)"))] | join(",")' "$D/out/baseline-before-verification.json" 2>/dev/null || true)
  [ -n "$PRE_FAILED" ] || PRE_FAILED="verifier error: $(tail -n 1 "$D/logs/baseline-before-verification.log" 2>/dev/null | tr -d '\n' | cut -c1-200)"
  fail "pre-mutation baseline check failed ($PRE_FAILED); no kit change made"
  printf '\n## KIT D25 RESTORE_INCOMPLETE — %s; BASELINE_MISMATCH before any change: PR %s head %s found the kit off its recorded baseline %s (failed: %s). This job made no change to the kit. Check the kit, then rebase the record or recover the kit before dispatch. Evidence %s\n' "$KIT_ID" "$PR" "$HEAD" "$BASE" "$PRE_FAILED" "$D" >> "$STATUS"
  CLAIMED=0
  echo NOTSTARTED > "$D/verdict"; exit 3
fi
# Print supervisor.log bytes written after the pre-restore boundary.
# LOG_DIR holds supervisor.log and, after a rotation, supervisor.log.1.
# BOUNDARY_PRESENT=0 means the log did not exist yet, so the current file is new.
# BOUNDARY_PRESENT=1 plus inode and offset keeps the tail of that inode and,
# when rotation replaced it, the whole new file. An older .1 is not read.
menu_log_since_boundary(){
  local log="$LOG_DIR/supervisor.log" old="$LOG_DIR/supervisor.log.1"
  local present="${BOUNDARY_PRESENT:-}" ino="${BOUNDARY_INODE:-}" off="${BOUNDARY_OFFSET:-0}"
  local cur_ino old_ino
  case "$off" in ''|*[!0-9]*) return 1;; esac
  if [ "$present" = 0 ]; then
    if [ -f "$log" ]; then cat "$log"; fi
    return 0
  fi
  case "$ino" in ''|0|*[!0-9]*) return 1;; esac
  # ls -i prints "<inode> <name>". BusyBox does not ship the coreutils metadata command.
  old_ino=$(if [ -f "$old" ]; then set -- $(ls -i "$old" 2>/dev/null) || true; case "$1" in ''|*[!0-9]*) printf '%s\n' none ;; *) printf '%s\n' "$1" ;; esac; else printf '%s\n' none; fi)
  cur_ino=$(if [ -f "$log" ]; then set -- $(ls -i "$log" 2>/dev/null) || true; case "$1" in ''|*[!0-9]*) printf '%s\n' none ;; *) printf '%s\n' "$1" ;; esac; else printf '%s\n' none; fi)
  if [ "$old_ino" = "$ino" ]; then
    tail -c +$((off + 1)) "$old" 2>/dev/null || true
  fi
  if [ "$cur_ino" = "$ino" ]; then
    tail -c +$((off + 1)) "$log" 2>/dev/null || true
  elif [ -f "$log" ]; then
    cat "$log"
  fi
}
# end menu_log_since_boundary

# The serial reader is installed even when the status reader cannot be built.
# A missing status tool leaves the menu smoke on its HDMI frame. The restore
# check then uses only a post-boundary serial line, or fails closed.
write_menu_serial_cmd(){
  [ -n "${HIL_DE25_MENU_SERIAL_CMD:-}" ] && return 0
  [ -x "$D/out/menu-serial.sh" ] && return 0
  declare -f menu_log_since_boundary > "$D/out/menu-log-since.sh"
  printf '\nmenu_log_since_boundary\n' >> "$D/out/menu-log-since.sh"
  chmod 700 "$D/out/menu-log-since.sh"
  # $? in the remote command must stay for the kit shell. The host expands
  # only the boundary values, then single-quotes the remote status check.
  python3 - "$D/out/menu-serial.sh" "$D/out/menu-log-boundary" "$D/out/menu-log-since.sh" "$KIT" <<'PY'
import shlex, sys
dest, boundary, since, kit = sys.argv[1:]
script = """#!/bin/sh
set -eu
boundary=%s
since=%s
[ -f "$boundary" ] || { echo "menu log boundary missing" >&2; exit 1; }
present=$(sed -n 's/^present=//p' "$boundary")
ino=$(sed -n 's/^inode=//p' "$boundary")
off=$(sed -n 's/^offset=//p' "$boundary")
case "$present" in 0|1) ;; *) echo "menu log boundary is incomplete" >&2; exit 1;; esac
case "$off" in ''|*[!0-9]*) echo "menu log boundary offset is not a number" >&2; exit 1;; esac
# present=0 is a log that did not exist yet. Its inode is empty on purpose.
# Anything else must be digits so the values can be passed unquoted to sh.
case "$ino" in
  '') [ "$present" = 0 ] || { echo "menu log boundary inode is not a number" >&2; exit 1; } ;;
  *[!0-9]*) echo "menu log boundary inode is not a number" >&2; exit 1 ;;
esac
exec /home/deano/lander-hilq/kits/kssh %s -i "cat > /tmp/fes-menu-log.sh && chmod 700 /tmp/fes-menu-log.sh && LOG_DIR=/run/fogcast/software BOUNDARY_PRESENT=$present BOUNDARY_INODE=$ino BOUNDARY_OFFSET=$off sh /tmp/fes-menu-log.sh; "'rc=$?; rm -f /tmp/fes-menu-log.sh; exit $rc' < "$since"
""" % (shlex.quote(boundary), shlex.quote(since), shlex.quote(kit))
open(dest, "w").write(script)
PY
  chmod 700 "$D/out/menu-serial.sh"
}
# Same reader shape as the restore fallback, aimed at the smoke's own
# boundary file. The supervisor log is append-only, so a marker from before
# this activation is still in the file. The smoke records a fresh boundary
# before each check and this reader returns only later bytes.
write_menu_serial_live_cmd(){
  [ -n "${HIL_DE25_MENU_SERIAL_LIVE_CMD:-}" ] && return 0
  [ -x "$D/out/menu-serial-live.sh" ] && [ -x "$D/out/menu-live-boundary.sh" ] && return 0
  if [ ! -f "$D/out/menu-log-since.sh" ]; then
    declare -f menu_log_since_boundary > "$D/out/menu-log-since.sh"
    printf '\nmenu_log_since_boundary\n' >> "$D/out/menu-log-since.sh"
    chmod 700 "$D/out/menu-log-since.sh"
  fi
  python3 - "$D/out/menu-serial-live.sh" "$D/out/menu-live-boundary" "$D/out/menu-log-since.sh" "$KIT" <<'PY'
import shlex, sys
dest, boundary, since, kit = sys.argv[1:]
script = """#!/bin/sh
set -eu
boundary=%s
since=%s
[ -f "$boundary" ] || { echo "menu log boundary missing" >&2; exit 1; }
present=$(sed -n 's/^present=//p' "$boundary")
ino=$(sed -n 's/^inode=//p' "$boundary")
off=$(sed -n 's/^offset=//p' "$boundary")
case "$present" in 0|1) ;; *) echo "menu log boundary is incomplete" >&2; exit 1;; esac
case "$off" in ''|*[!0-9]*) echo "menu log boundary offset is not a number" >&2; exit 1;; esac
case "$ino" in
  '') [ "$present" = 0 ] || { echo "menu log boundary inode is not a number" >&2; exit 1; } ;;
  *[!0-9]*) echo "menu log boundary inode is not a number" >&2; exit 1 ;;
esac
exec /home/deano/lander-hilq/kits/kssh %s -i "cat > /tmp/fes-menu-log.sh && chmod 700 /tmp/fes-menu-log.sh && LOG_DIR=/run/fogcast/software BOUNDARY_PRESENT=$present BOUNDARY_INODE=$ino BOUNDARY_OFFSET=$off sh /tmp/fes-menu-log.sh; "'rc=$?; rm -f /tmp/fes-menu-log.sh; exit $rc' < "$since"
""" % (shlex.quote(boundary), shlex.quote(since), shlex.quote(kit))
open(dest, "w").write(script)
PY
  chmod 700 "$D/out/menu-serial-live.sh"
  python3 - "$D/out/menu-live-boundary.sh" "$D/out/menu-live-boundary" "$KIT" <<'PY'
import shlex, sys
dest, boundary, kit = sys.argv[1:]
script = """#!/bin/sh
set -eu
dest=%s
line=$(/home/deano/lander-hilq/kits/kssh %s 'log=/run/fogcast/software/supervisor.log
if [ ! -f "$log" ]; then echo absent; exit 0; fi
set -- $(ls -i "$log")
ino=$1
set -- $(wc -c < "$log")
printf "%%s %%s\\n" "$ino" "$1"') || { echo "live menu boundary was not recorded" >&2; rm -f "$dest"; exit 1; }
case "$line" in
  absent)
    printf 'present=0\\ninode=\\noffset=0\\n' > "$dest"
    ;;
  *)
    ino=${line%%%% *}
    off=${line##* }
    case "$ino" in *[!0-9]*) ino=0 ;; esac
    case "$off" in *[!0-9]*) off=0 ;; esac
    printf 'present=1\\ninode=%%s\\noffset=%%s\\n' "$ino" "$off" > "$dest"
    ;;
esac
""" % (shlex.quote(boundary), shlex.quote(kit))
open(dest, "w").write(script)
PY
  chmod 700 "$D/out/menu-live-boundary.sh"
}
# A copy at ~/lander-hilq/hil-de25-core.sh has no de25_menu_status beside it.
# The exact-head checkout does. POLICY_DIR wins when the runner is the checkout.
resolve_menu_status_src(){
  local candidate
  MENU_STATUS_SRC=
  for candidate in \
      "$POLICY_DIR/de25_menu_status" \
      "${FES_SOURCE:-}/scripts/powerboat/de25_menu_status" \
      "${ROOT:-}/wt/scripts/powerboat/de25_menu_status"; do
    [ -n "$candidate" ] && [ -f "$candidate/go.mod" ] && [ -f "$candidate/main.go" ] || continue
    MENU_STATUS_SRC=$(cd -P -- "$candidate" && pwd)
    return 0
  done
  return 1
}
install_menu_marker_cmds(){
  write_menu_serial_cmd
  write_menu_serial_live_cmd
  [ -n "${HIL_DE25_MENU_STATUS_CMD:-}" ] && return 0
  [ -x "$D/out/menu-status.sh" ] && return 0
  local bin=$D/out/de25-menu-status src
  if ! resolve_menu_status_src; then
    echo "de25_menu_status tool is missing beside the runner and in the exact-head checkout" | tee -a "$D/logs/driver.log"
    return 0
  fi
  src=$MENU_STATUS_SRC
  if ! (cd "$src" && CGO_ENABLED=0 GOOS=linux GOARCH=arm64 GOFLAGS=-mod=mod \
      go build -buildvcs=false -trimpath -o "$bin" .) >"$D/logs/menu-status-build.log" 2>&1; then
    echo "de25-menu-status build failed; restore marker will use the serial line only" | tee -a "$D/logs/driver.log"
    return 0
  fi
  printf '%s\n' '#!/bin/sh' \
    "exec /home/deano/lander-hilq/kits/kssh $(printf %q "$KIT") -i 'cat > /tmp/fes-menu-status && chmod 700 /tmp/fes-menu-status && /tmp/fes-menu-status; rc=\$?; rm -f /tmp/fes-menu-status; exit \$rc' < $(printf %q "$bin")" \
    > "$D/out/menu-status.sh"
  chmod 700 "$D/out/menu-status.sh"
}
# end install_menu_marker_cmds

# Last FES_MENU_READY line in a log directory. The rotated file is read
# first, so a marker still in supervisor.log wins over an older one in
# supervisor.log.1. The rotated file is the fallback when the current file
# has no marker.
baseline_menu_package_line(){
  local dir="${1:-/run/fogcast/software}"
  grep -h -o 'FES_MENU_READY seq=[0-9][0-9]* package=[A-Za-z0-9._:-][A-Za-z0-9._:-]*' \
    "$dir/supervisor.log.1" "$dir/supervisor.log" 2>/dev/null | tail -n 1 || true
}

# Last FES_MENU_READY package while the kit is still the recorded baseline.
# This is the package a post-restore marker must name. It is not the pass/fail
# read: the whole log is allowed here because nothing under test has run.
capture_baseline_menu_marker(){
  local line pkg remote
  remote="$(declare -f baseline_menu_package_line)
baseline_menu_package_line /run/fogcast/software"
  line=$(/home/deano/lander-hilq/kits/kssh "$KIT" "$remote" || true)
  pkg=${line##* package=}
  [ "$pkg" != "$line" ] || pkg=
  printf '%s\n' "$pkg" > "$D/out/menu-baseline-package.txt"
  if [ -n "${DE25_CLAIM_TOKEN:-}" ]; then
    printf '%s\n' "$DE25_CLAIM_TOKEN" > "$D/out/menu-baseline-package.claim"
  fi
  echo "baseline menu package before mutation: ${pkg:-none}" | tee -a "$D/logs/driver.log"
}

# Inode and size of one log file. ls -i supplies the inode and wc -c the size.
# BusyBox does not ship the coreutils metadata command. "absent" means the
# file is not there yet.
menu_log_boundary_fields(){
  _log=$1
  if [ ! -f "$_log" ]; then
    echo absent
    return 0
  fi
  set -- $(ls -i "$_log")
  _ino=$1
  set -- $(wc -c < "$_log")
  _off=$1
  printf '%s %s\n' "$_ino" "$_off"
}
# end menu_log_boundary_fields

# Inode and size of supervisor.log immediately before restore. Missing file is
# present=0, so the log created by the restored menu counts as new. A failed
# read leaves no boundary file and the serial check fails closed.
record_menu_restore_boundary(){
  local line ino off remote
  remote="$(declare -f menu_log_boundary_fields)
menu_log_boundary_fields /run/fogcast/software/supervisor.log"
  if ! line=$(/home/deano/lander-hilq/kits/kssh "$KIT" "$remote"); then
    echo "menu log boundary was not recorded; serial marker will not pass" | tee -a "$D/logs/driver.log"
    rm -f "$D/out/menu-log-boundary"
    return 0
  fi
  if [ "$line" = absent ]; then
    printf 'present=0\ninode=\noffset=0\n' > "$D/out/menu-log-boundary"
  else
    ino=${line%% *}
    off=${line##* }
    case "$ino" in *[!0-9]*) ino=0;; esac
    case "$off" in *[!0-9]*) off=0;; esac
    printf 'present=1\ninode=%s\noffset=%s\n' "$ino" "$off" > "$D/out/menu-log-boundary"
  fi
  echo "menu log boundary $(tr '\n' ' ' < "$D/out/menu-log-boundary")" | tee -a "$D/logs/driver.log"
}

# The kit is still the recorded baseline. Remember the menu package tenfoot
# already printed, and install the serial reader before anything is mutated.
# The status reader is optional: its build failure must not skip the serial reader.
install_menu_marker_cmds || true
capture_baseline_menu_marker || true
# Install and activate the exact-head managed software before either smoke.
SOFTWARE_CLI=(go run ./cmd/fes-software --config "$SWAP_HOME/.config/fogcast/config.toml")
SW_READY=0
software_status(){
  local output=$1
  (cd "$FES_SOURCE/sources/FogCast" && GOFLAGS=-mod=readonly timeout 120 "${SOFTWARE_CLI[@]}" --action status) >"$output" 2>"$D/logs/software-status-poll.log"
}
# Active software can differ from the selected bundle during activation or
# rollback. Require a live, settled selection as well as a matching runtime.
software_settled(){
  local expected=$1 receipt=$2
  software_status "$receipt" &&
    jq -e --arg id "$expected" '.selected == $id and .active_bundle == $id and .pending == null' "$receipt" >/dev/null
}
wait_for_bundle(){
  local expected=$1 snapshot=$2 receipt=$3 attempt
  for attempt in $(seq 1 36); do
    if python3 "$D/snapshot.py" "http://$API" "$KIT" "$snapshot" >/dev/null 2>&1 &&
      software_settled "$expected" "$receipt" &&
      jq -e --arg id "$expected" '.host_health.target.software.active_bundle == $id' "$snapshot" >/dev/null; then
      return 0
    fi
    sleep 5
  done
  return 1
}
MUTATED=1
(cd "$FES_SOURCE/sources/FogCast" && GOFLAGS=-mod=readonly timeout 900 "${SOFTWARE_CLI[@]}" --action install --bundle "$SW_BUNDLE") >"$D/out/software-install.json" 2>"$D/logs/software-install.log" || { fail "exact-head kit-software install failed"; echo FAIL > "$D/verdict"; }
if [ "$(cat "$D/verdict" 2>/dev/null || true)" != FAIL ]; then
  # Tenfoot prints FES_MENU_READY once per process. The smoke's frame capture
  # runs after this activation, so the boundary has to be the log end now.
  # A later snapshot would sit past that single line and the serial fallback
  # could not see a healthy menu.
  if [ -x "$D/out/menu-live-boundary.sh" ]; then
    if "$D/out/menu-live-boundary.sh"; then
      echo "live menu boundary before activation $(tr '\n' ' ' < "$D/out/menu-live-boundary")" | tee -a "$D/logs/driver.log"
    else
      echo "live menu boundary before activation was not recorded; serial marker will not pass this smoke" | tee -a "$D/logs/driver.log"
    fi
  fi
  (cd "$FES_SOURCE/sources/FogCast" && GOFLAGS=-mod=readonly timeout 900 "${SOFTWARE_CLI[@]}" --action activate --candidate "$SW_BUNDLE_ID" --requester "lander-hilq-$PR") >"$D/out/software-activate.json" 2>"$D/logs/software-activate.log" || fail "exact-head kit-software activation request failed"
  if ! wait_for_bundle "$SW_BUNDLE_ID" "$D/out/candidate-active.json" "$D/out/software-status-candidate.json"; then
    fail "exact-head kit-software activation did not settle on the selected bundle"; echo FAIL > "$D/verdict"
  elif ! /home/deano/lander-hilq/kits/kssh "$KIT" "p=\$(pidof mister-runtime); test -n \"\$p\"; sha256sum /proc/\$p/exe | awk '{print \$1}'" >"$D/out/runtime-active.sha256" 2>"$D/logs/runtime-active.log"; then
    fail "could not read running mister-runtime digest"; echo FAIL > "$D/verdict"
  elif python3 "$FES_SOURCE/scripts/de25_kit_software.py" verify-runtime --expected "$SW_RUNTIME_SHA" --observed-file "$D/out/runtime-active.sha256" >"$D/out/runtime-manifest-verification.txt"; then
    SW_READY=1
  else
    fail "running runtime differs from software manifest"; echo FAIL > "$D/verdict"
  fi
fi
# MENU is a volatile development-core load, not an installable playable library entry.
# Other DE25 packages use the existing package-install/launch smoke engine.
# Every package runs under this one claim and software activation; the run
# passes only if every package passes. A single package keeps the $D/out
# layout; several packages each get $D/out/<slug>.
install_menu_marker_cmds || true
ALL_PASS=1
for i in "${!PKGS[@]}"; do
  PKG=${PKGS[$i]} CORE_ID=${CORE_IDS[$i]} SLUG=${SLUGS[$i]}
  if [ "$N_PKGS" -eq 1 ]; then
    OUT=$D/out SMOKE_LOG=$D/logs/smoke.log
  else
    OUT=$D/out/$SLUG SMOKE_LOG=$D/logs/smoke-$SLUG.log
    mkdir -p "$OUT"
    echo "package $((i + 1))/$N_PKGS: $SLUG $(basename "$PKG")" | tee -a "$D/logs/driver.log"
  fi
  set +e
  if [ "$SW_READY" != 1 ]; then
    echo "smoke skipped because exact-head kit software was not verified" > "$SMOKE_LOG"
    SMOKE_RC=1
  elif [ "$CORE_ID" = fes.nds ]; then
    C_PKG="$PKG" C_PKG_SHA256="${PKG_SHAS[$i]}" C_NDS_DIR="$TMPDIR_PATH/nds-$i" \
      C_CONFIG="$SWAP_HOME/.config/fogcast/config.toml" C_BUNDLE="$SW_BUNDLE_ID" C_HEAD="$HEAD" C_SOFTWARE_HEAD="$SW_HEAD" C_OUT="$OUT" \
      timeout --kill-after=15s 600 "$NDS_SMOKE" >"$SMOKE_LOG" 2>&1
    SMOKE_RC=$?
  elif [ "$CORE_ID" = fes.menu ]; then
    MENU_SMOKE="$FES_SOURCE/scripts/powerboat/hil-de25-menu.py"
    if [ -n "${FES_NIGHTLY_CORE:-}" ]; then MENU_SMOKE="$POLICY_DIR/hil-de25-menu.py"; fi
    EFFECTIVE_VIDEO_MODE="${DE25_CAPTURE_MODE:-${DE25_VIDEO_MODE:-auto}}"
    C_KIT="$KIT" C_PR="$PR" C_HEAD="$HEAD" C_PKG="$PKG" C_OUT="$OUT" C_VID=/dev/v4l/by-id/fes-ms2109-hil C_VIDEO_MODE="$EFFECTIVE_VIDEO_MODE" C_FOGCAST="$PRIVATE_FOGCAST" C_API="http://$API" \
      C_MENU_STATUS_CMD="${HIL_DE25_MENU_STATUS_CMD:-${D}/out/menu-status.sh}" \
      C_MENU_SERIAL_CMD="${HIL_DE25_MENU_SERIAL_LIVE_CMD:-${D}/out/menu-serial-live.sh}" \
      C_MENU_BOUNDARY_CMD="${HIL_DE25_MENU_BOUNDARY_CMD:-${D}/out/menu-live-boundary.sh}" \
      C_MENU_READY_TOOL="${MENU_SCRIPTS}/de25_menu_ready.py" \
      timeout 1800 python3 "$MENU_SMOKE" >"$SMOKE_LOG" 2>&1
    SMOKE_RC=$?
  else
    EFFECTIVE_VIDEO_MODE="${DE25_CAPTURE_MODE:-${DE25_VIDEO_MODE:-auto}}"
    case "$EFFECTIVE_VIDEO_MODE" in
      hdmi)
        USE_NETWORK_VIDEO=0
        ;;
      network|auto|"")
        USE_NETWORK_VIDEO=1
        ;;
      *)
        USE_NETWORK_VIDEO=1
        ;;
    esac
    if [[ "$CORE_ID" = fes.menu || "$CORE_ID" = fes.ramtest ]] && [ "${DE25_CAPTURE_MODE:-}" != "network" ]; then
      USE_NETWORK_VIDEO=0
    fi
    if [ "$USE_NETWORK_VIDEO" = 1 ]; then
      SMOKE_VIDEO="http://$API/api/v1/session/frame?source=auto&format=png"
      SKIP_HDMI_AUDIO=1
    else
      SMOKE_VIDEO="/dev/v4l/by-id/fes-ms2109-hil"
      SKIP_HDMI_AUDIO=0
    fi
    if [ "$CORE_ID" = fes.pcxt-dos ]; then
      # Use the native display API for conformance and unscaled raw CGA
      # frames for the locked-font check. Keep physical speaker capture
      # active when the pool supplied an HDMI-equipped kit.
      SMOKE_VIDEO="http://$API/api/v1/session/frame?source=display&format=png"
    fi
    if [[ "$CORE_ID" = fes.pc386 || "$CORE_ID" = fes.pcp5 ]]; then
      if [ "${FES_DE25_COMPANION_BIOS:-0}" = 1 ]; then
        CBL_SSH=$TMPDIR_PATH/cbl-ssh
        printf '%s\n' '#!/bin/sh' 'exec /home/deano/lander-hilq/kits/kssh CBL "$@"' >"$CBL_SSH"
        chmod 700 "$CBL_SSH"
        OMP_THREAD_LIMIT=1 timeout --kill-after=90s 1500 python3 \
          "$COMPANION_CHECKER" --package "$PKG" \
          --out "$OUT/private-wfw" --owner HILQ --kit-ssh "$CBL_SSH" \
          --config "$SWAP_HOME/.config/fogcast/config.toml" >"$SMOKE_LOG" 2>&1
        SMOKE_RC=$?
        if [ -f "$OUT/private-wfw/result.json" ]; then
          cp "$OUT/private-wfw/result.json" "$OUT/result.json"
        fi
      else
        OMP_THREAD_LIMIT=1 timeout --kill-after=15s 1500 python3 "$PC386_SMOKE" --api "http://$API" --fogcast "$PRIVATE_FOGCAST" \
          --target-id "$TARGET_ID" --head "$HEAD" --package "$PKG" --slug "$SLUG" \
          --drives "$PC386_DRIVES" --out "$OUT" --recordings "$D/out/recordings" \
          --video "$SMOKE_VIDEO" \
          $([ "$SKIP_HDMI_AUDIO" = 1 ] && printf -- '--no-hdmi-audio') \
          $([ "$KIT" = D25 ] || printf -- '--kit %s' "$KIT") >"$SMOKE_LOG" 2>&1
        SMOKE_RC=$?
      fi
    else
      C_PCXT_BIOS_SHA256="$(sha256sum "$BUNDLED/fes-xt-bios/fes-xt-bios.rom" | cut -d' ' -f1)" C_CORE_ID="$CORE_ID" C_GAME_TOOL="$SMOKE_TOOLS/powerboat/de25_hil_games.py" C_ARCADE_FIXTURES="$SMOKE_TOOLS/powerboat/de25_arcade_fixtures.py" C_BOOT_SCREEN_TOOL="$SMOKE_TOOLS/de25_boot_screen.py" C_CONFORMANCE_TOOL="$SMOKE_TOOLS/de25_conformance.py" C_GAMES="$HIL_GAMES/$CORE_ID" C_SMOKE_ROM="$SMOKE_ROMS/$CORE_ID" C_KIT="$KIT" C_PR="$PR" C_TARGET=de25 C_TARGET_ID="$TARGET_ID" C_HEAD="$HEAD" C_PKG="$PKG" C_OUT="$OUT" C_VID="$SMOKE_VIDEO" C_SKIP_HDMI_AUDIO="$SKIP_HDMI_AUDIO" C_FOGCAST="$PRIVATE_FOGCAST" C_API="http://$API" \
        timeout 1800 python3 "$SMOKE_DRIVER" >"$SMOKE_LOG" 2>&1
      SMOKE_RC=$?
    fi
  fi
  set -e
  [ "$SMOKE_RC" -eq 0 ] || { fail "$SLUG package lifecycle smoke rc=$SMOKE_RC"; ALL_PASS=0; }
  # Bind the smoke result to the package that this runner actually verified and
  # loaded. The smoke engines have different result schemas, so normalize these
  # two identity fields here before recording the run verdict.
  if [ "$CORE_ID" = fes.menu ]; then
    RESULT="$OUT/menu-result.json"
  else
    RESULT="$OUT/result.json"
  fi
  if [ -s "$RESULT" ]; then
    C_RESULT="$RESULT" C_CORE_ID="$CORE_ID" C_PACKAGE_ID="$(basename "$PKG" .fcore)" python3 - <<'PY' || { fail "could not bind $SLUG smoke result to its package"; ALL_PASS=0; }
import json
import os
from pathlib import Path
import re

path = Path(os.environ['C_RESULT'])
core_id = os.environ['C_CORE_ID']
package_id = os.environ['C_PACKAGE_ID']
# The same namespaces as the package slug: FES cores and MiSTer ports.
if not re.fullmatch(r'(fes|mister)\.[a-z0-9.-]+', core_id):
    raise SystemExit('invalid core ID from package manifest')
if not re.fullmatch(r'[0-9a-f]{64}', package_id):
    raise SystemExit('invalid package ID from sealed package filename')
result = json.loads(path.read_text())
if not isinstance(result, dict):
    raise SystemExit('smoke result is not a JSON object')
result['core_id'] = core_id
result['package_id'] = package_id
# The PC smokes report a boolean pass; the nightly worker reads verdict.
if 'verdict' not in result and type(result.get('pass')) is bool:
    result['verdict'] = 'PASS' if result['pass'] else 'FAIL'
path.write_text(json.dumps(result, indent=2, sort_keys=True) + '\n')
PY
  else
    fail "smoke result is missing: $RESULT"
    ALL_PASS=0
  fi
  # Nightly evidence belongs inside this claim: capture the software that is
  # actually active and apply any registered visual checker before restoring
  # baseline software or releasing the kit. Ordinary exact-head HIL leaves this
  # hook unset and follows the same smoke and restore path as before.
  if [ -n "${FES_NIGHTLY_CORE:-}" ]; then
    if ! C_KIT="$KIT" C_HEAD="$HEAD" C_PKG="$PKG" C_PKG_SHA256="${PKG_SHAS[$i]}" C_OUT="$OUT" \
      C_VID=/dev/v4l/by-id/fes-ms2109-hil C_API="http://$API" C_TARGET=de25 C_FOGCAST="$PRIVATE_FOGCAST" \
      python3 "$POLICY_DIR/nightly-de25-smoke.py" \
      >"$D/logs/nightly-adapter-${SLUG}.log" 2>&1; then
      fail "$SLUG nightly evidence adapter failed"
      ALL_PASS=0
    fi
  fi
  # Leave the kit idle before the next package.
  curl --noproxy '*' -sS --max-time 30 -H 'Content-Type: application/json' -d '{"target":"de25"}' "http://$API/api/v1/session/stop" > "$OUT/stop-after-smoke.json" 2>/dev/null || true
done
PASS=$ALL_PASS
# Snapshot the supervisor log before Stop and baseline reactivation. A marker
# already in the log, including one the candidate bundle printed, is before
# this offset and cannot verify the restored menu.
record_menu_restore_boundary || true
# Stop is repeated idempotently, then the recorded baseline bundle is reactivated.
curl --noproxy '*' -sS --max-time 30 -H 'Content-Type: application/json' -d '{"target":"de25"}' "http://$API/api/v1/session/stop" > "$D/out/stop-final.json" || true
sleep 2
BASE_SW=$(python3 -c 'import json,sys;print(json.load(open(sys.argv[1]))["kit_sw"])' "$BASE")
(cd "$FES_SOURCE/sources/FogCast" && GOFLAGS=-mod=readonly timeout 900 "${SOFTWARE_CLI[@]}" --action activate --candidate "$BASE_SW" --requester "lander-hilq-$PR-restore") >"$D/out/software-restore.json" 2>"$D/logs/software-restore.log" || fail "recorded baseline software reactivation failed"
if ! wait_for_bundle "$BASE_SW" "$D/out/baseline-after.json" "$D/out/software-status-baseline-restore.json"; then
  fail "baseline software activation did not settle on the recorded bundle"
fi
# Never let a failed final read reuse an earlier baseline snapshot.
python3 "$D/snapshot.py" "http://$API" "$KIT" "$D/out/baseline-after.json" || {
  fail "after snapshot failed"; : > "$D/out/baseline-after.json"
}
RESTORE_TOOL="$FES_SOURCE/scripts/de25_restore.py"
[ -f "$RESTORE_TOOL" ] || RESTORE_TOOL="$ROOT/wt/scripts/de25_restore.py"

# One runtime status sample, as a single JSON line. Tests set
# HIL_DE25_MENU_STATUS_CMD. Production runs the copied de25-menu-status
# binary on the kit. This check does not open the HDMI capture device and
# does not read the framebuffer.
read_menu_status(){
  if [ -n "${HIL_DE25_MENU_STATUS_CMD:-}" ]; then
    "$HIL_DE25_MENU_STATUS_CMD"
    return
  fi
  if [ -x "$D/out/menu-status.sh" ]; then
    "$D/out/menu-status.sh"
    return
  fi
  return 1
}

# Bytes of the supervisor log written after the pre-restore boundary.
# Tests set HIL_DE25_MENU_SERIAL_CMD. A missing boundary fails closed.
read_menu_serial(){
  if [ -n "${HIL_DE25_MENU_SERIAL_CMD:-}" ]; then
    "$HIL_DE25_MENU_SERIAL_CMD"
    return
  fi
  if [ -x "$D/out/menu-serial.sh" ]; then
    "$D/out/menu-serial.sh"
    return
  fi
  return 1
}

judge_menu(){
  local statuses=$1 serial=${2:-} pkg=
  [ -n "${MENU_SCRIPTS:-}" ] && [ -f "$MENU_SCRIPTS/de25_menu_ready.py" ] || return 1
  if [ -n "$serial" ]; then
    # package is the baseline menu id captured before mutation. Empty rejects
    # every line. The serial command already dropped bytes from before the
    # restore boundary, so sequence order is not a second age check.
    pkg=$(tr -d '\n' < "$D/out/menu-baseline-package.txt" 2>/dev/null || true)
    command python3 "$MENU_SCRIPTS/de25_menu_ready.py" --statuses "$statuses" --serial "$serial" --package "$pkg" --serial-if-not-ready
  else
    command python3 "$MENU_SCRIPTS/de25_menu_ready.py" --statuses "$statuses"
  fi
}

# Returns 0 when two status polls settle or a FES_MENU_READY line is present.
# Returns 2 when a status sample or a FES_MENU_READY line was read and did not
# pass: those results are the gate and are not replaced by a framebuffer share.
# Returns 1 when neither was read. First-run setup counts.
capture_restored_menu(){
  local evidence attempt line n=0 statuses saw_status=0 saw_marker=0
  evidence=$(mktemp -d "$D/out/restore-menu.XXXXXX") || return 1
  if [ -n "${DE25_CLAIM_TOKEN:-}" ]; then
    printf '%s\n' "$DE25_CLAIM_TOKEN" > "$evidence/claim-token.txt"
  fi
  statuses=$evidence/statuses.jsonl
  : >"$statuses"
  for attempt in $(seq 1 12); do
    [ "$attempt" = 1 ] || sleep 5
    if line=$(read_menu_status 2>"$evidence/status-$attempt.err"); then
      printf '%s\n' "$line" >"$evidence/status-$attempt.json"
      printf '%s\n' "$line" >>"$statuses"
      n=$((n + 1))
      saw_status=1
    fi
    if [ "$n" -ge 2 ] && judge_menu "$statuses" >"$evidence/judge.txt"; then
      printf 'restored MENU verified from runtime status (%s)\n' "$(tr '\n' ' ' <"$evidence/judge.txt")" | tee -a "$D/logs/driver.log"
      return 0
    fi
  done
  if read_menu_serial >"$evidence/serial.txt" 2>"$evidence/serial.err" \
      && judge_menu "$statuses" "$evidence/serial.txt" >"$evidence/serial-judge.txt"; then
    printf 'restored MENU verified from serial marker (%s)\n' "$(tr '\n' ' ' <"$evidence/serial-judge.txt")" | tee -a "$D/logs/driver.log"
    return 0
  fi
  if [ -f "$evidence/serial.txt" ] && grep -q 'FES_MENU_READY' "$evidence/serial.txt"; then
    saw_marker=1
  fi
  echo "restored MENU marker not ready" | tee -a "$D/logs/driver.log"
  if [ "$saw_status" = 1 ] || [ "$saw_marker" = 1 ]; then
    return 2
  fi
  return 1
}

# One MENU framebuffer transcript, used only when the status and serial gate
# read nothing. Prints the OCR text. Status 2 means the reader returned
# "DE25 MENU cannot share an unready allocation". The line is written to
# $evidence/$name.reader-error because this function is called in a command
# substitution. Tests set HIL_DE25_MENU_OCR_CMD. Production uses
# de25_dreamcast_framebuffer.capture_menu_ocr. This share does not open HDMI.
note_unready_reader(){
  local file line
  for file in "$@"; do
    [ -f "$file" ] || continue
    line=$(grep -m1 'unready allocation' "$file" 2>/dev/null || true)
    if [ -n "$line" ]; then
      MENU_READER_ERROR=$line
      return 0
    fi
  done
  return 1
}
menu_framebuffer_available(){
  if [ -n "${HIL_DE25_MENU_OCR_CMD:-}" ]; then
    return 0
  fi
  if [ -n "${HIL_DE25_FRAMEBUFFER_READER:-}" ] && [ -f "$HIL_DE25_FRAMEBUFFER_READER" ]; then
    MENU_READER=$HIL_DE25_FRAMEBUFFER_READER
    return 0
  fi
  if [ -n "${MENU_READER:-}" ] && [ -f "$MENU_READER" ]; then
    return 0
  fi
  if [ -n "${FES_SOURCE:-}" ] && [ -f "$FES_SOURCE/sources/libmister-runtime/build/tools/de25-framebuffer" ]; then
    MENU_READER=$FES_SOURCE/sources/libmister-runtime/build/tools/de25-framebuffer
    return 0
  fi
  if [ -n "${SDK_CXX:-}" ] && [ -n "${FES_SOURCE:-}" ] && [ -f "$FES_SOURCE/sources/libmister-runtime/Makefile" ]; then
    MENU_READER=$FES_SOURCE/sources/libmister-runtime/build/tools/de25-framebuffer
    if make -C "$FES_SOURCE/sources/libmister-runtime" de25-framebuffer CXX="$SDK_CXX" LDFLAGS=-static \
        >"$D/logs/de25-framebuffer-build.log" 2>&1 && [ -f "$MENU_READER" ]; then
      return 0
    fi
  fi
  return 1
}
read_menu_ocr(){
  local evidence=$1 name=$2 scripts rc=0
  MENU_READER_ERROR=
  if [ -n "${HIL_DE25_MENU_OCR_CMD:-}" ]; then
    "$HIL_DE25_MENU_OCR_CMD" "$evidence" "$name" >"$evidence/$name.ocr-out" 2>"$evidence/$name.capture.log" || rc=$?
  else
    [ -n "${MENU_READER:-}" ] && [ -f "$MENU_READER" ] || return 1
    scripts=${MENU_SCRIPTS:-}
    [ -n "$scripts" ] && [ -f "$scripts/de25_dreamcast_framebuffer.py" ] || return 1
    command python3 - "$SERIAL" "$MENU_READER" "$evidence" "$name" "$scripts" \
      >"$evidence/$name.ocr-out" 2>"$evidence/$name.capture.log" <<'PY' || rc=$?
import sys
from pathlib import Path
serial, reader, evidence, name, scripts = sys.argv[1:]
sys.path.insert(0, scripts)
from de25_dreamcast_framebuffer import capture_menu_ocr
prefix = Path(evidence) / name
try:
    sys.stdout.write(capture_menu_ocr(serial, Path(reader).read_bytes(), prefix))
except Exception as error:
    log = prefix.with_suffix('.log')
    detail = log.read_text(errors='replace') if log.exists() else ''
    detail = detail + '\n' + str(error)
    line = next((item for item in detail.splitlines() if 'unready allocation' in item), '')
    if line:
        sys.stderr.write(line + '\n')
        raise SystemExit(2)
    sys.stderr.write(str(error) + '\n')
    raise SystemExit(1)
PY
  fi
  if [ "$rc" != 0 ]; then
    note_unready_reader "$evidence/$name.capture.log" "$evidence/$name.log" || true
    if [ -n "${MENU_READER_ERROR:-}" ] || [ "$rc" = 2 ]; then
      [ -n "${MENU_READER_ERROR:-}" ] || MENU_READER_ERROR='DE25 MENU cannot share an unready allocation'
      printf '%s\n' "$MENU_READER_ERROR" > "$evidence/$name.reader-error"
      return 2
    fi
    return 1
  fi
  cat "$evidence/$name.ocr-out"
}
classify_menu_text(){
  local scripts=${MENU_SCRIPTS:-}
  [ -n "$scripts" ] && [ -f "$scripts/de25_dreamcast_framebuffer.py" ] || return 1
  command python3 -c '
import sys
sys.path.insert(0, sys.argv[1])
from de25_dreamcast_framebuffer import menu_label
sys.stdout.write(menu_label(sys.stdin.read()))
' "$scripts"
}
# Prints setup, home, room_failed or absent. Returns 2 when the reader
# could not share an unready allocation, and 1 when the read failed otherwise.
read_menu_label(){
  local evidence=$1 name=$2 text label rc=0
  text=$(read_menu_ocr "$evidence" "$name") || rc=$?
  # The OCR helper runs in a subshell, so the reader line comes back in a file.
  if [ "$rc" = 2 ] || [ -s "$evidence/$name.reader-error" ]; then
    MENU_READER_ERROR=$(cat "$evidence/$name.reader-error" 2>/dev/null || true)
    [ -n "$MENU_READER_ERROR" ] || MENU_READER_ERROR='DE25 MENU cannot share an unready allocation'
    return 2
  fi
  if [ "$rc" != 0 ]; then
    MENU_READER_ERROR=
    return "$rc"
  fi
  MENU_READER_ERROR=
  printf '%s\n' "$text" >"$evidence/$name.txt"
  label=$(printf '%s\n' "$text" | classify_menu_text) || return 1
  printf '%s' "$label"
}
# After the one restart, this many reads. The opening share is not one of them.
UNREADY_READS=${HIL_DE25_UNREADY_READS:-3}
MENU_BACK_CMD=${HIL_DE25_MENU_BACK_CMD:-}
MENU_BACK_PRESSED=0
MENU_TENFOOT_RESTARTED=0
MENU_READER_ERROR=
press_menu_back(){
  if [ -n "$MENU_BACK_CMD" ]; then "$MENU_BACK_CMD"; return; fi
  local bin=$D/out/de25-menu-back candidate src=
  for candidate in \
      "$POLICY_DIR/de25_menu_back" \
      "${FES_SOURCE:-}/scripts/powerboat/de25_menu_back" \
      "${ROOT:-}/wt/scripts/powerboat/de25_menu_back"; do
    [ -f "$candidate/go.mod" ] && [ -f "$candidate/main.go" ] || continue
    src=$candidate
    break
  done
  [ -n "$src" ] || return 1
  (cd "$src" && CGO_ENABLED=0 GOOS=linux GOARCH=arm64 GOFLAGS=-mod=mod \
    go build -buildvcs=false -trimpath -o "$bin" .) || return 1
  /home/deano/lander-hilq/kits/kssh "$KIT" -i \
    'cat > /tmp/fes-menu-back && chmod 700 /tmp/fes-menu-back && /tmp/fes-menu-back; rc=$?; rm -f /tmp/fes-menu-back; exit $rc' < "$bin"
}
restart_tenfoot(){
  local id reason="${1:-Room failed remains after Back}"
  id=$(od -An -N32 -tx1 /dev/urandom | tr -d ' \n' | tr 'A-F' 'a-f')
  [[ "$id" =~ ^[0-9a-f]{64}$ ]] || return 1
  echo "$reason; restarting fogcast-tenfoot once (request $id)" | tee -a "$D/logs/driver.log"
  if [ -n "${HIL_DE25_MENU_RESTART_CMD:-}" ]; then
    "$HIL_DE25_MENU_RESTART_CMD" "$id"
    return
  fi
  /home/deano/lander-hilq/kits/kssh "$KIT" \
    "fes-kit-software restart-service fogcast-tenfoot --request-id $id"
}
fail_menu_reader(){
  local reason="${MENU_READER_ERROR:-DE25 MENU cannot share an unready allocation}"
  MENU_READER_ERROR=$reason
  fail "DE25 MENU reader failed: $reason"
}
menu_verified(){
  printf 'restored MENU verified in %s (%s)\n' "$1" "$2" | tee -a "$D/logs/driver.log"
}
# One framebuffer share is both the Room-failed overlay check and the first
# MENU classification. The next share follows a Back press or a
# fogcast-tenfoot restart. An unready allocation restarts fogcast-tenfoot
# once, then reads again a bounded number of times.
check_restored_menu(){
  local evidence phase reads bound name rc label
  evidence=$(mktemp -d "$D/out/restore-menu-fb.XXXXXX") || return 1
  phase=start
  reads=0
  while true; do
    case "$phase" in
      start) bound=1 ;;
      after_back) bound=12 ;;
      after_room_restart) bound=1 ;;
      after_unready) bound=$UNREADY_READS ;;
    esac
    reads=$((reads + 1))
    if [ "$reads" -gt "$bound" ]; then
      if [ -n "${MENU_READER_ERROR:-}" ]; then
        fail_menu_reader
      else
        fail "DE25 restored MENU not verified; ledger remains claimed for operator recovery"
      fi
      return 1
    fi
    [ "$reads" = 1 ] || sleep 5
    case "$phase" in
      start) name=overlay ;;
      after_back) name=$reads ;;
      after_room_restart) name=recheck ;;
      after_unready) name=unready-$reads ;;
    esac
    rc=0
    label=$(read_menu_label "$evidence" "$name") || rc=$?
    # read_menu_label runs in a subshell. The reader line is the file it left.
    if [ "$rc" = 2 ] || [ -s "$evidence/$name.reader-error" ]; then
      MENU_READER_ERROR=$(cat "$evidence/$name.reader-error" 2>/dev/null || true)
      [ -n "$MENU_READER_ERROR" ] || MENU_READER_ERROR='DE25 MENU cannot share an unready allocation'
      rc=2
    else
      MENU_READER_ERROR=
    fi
    if [ "$rc" = 2 ]; then
      if [ "$MENU_TENFOOT_RESTARTED" = 1 ]; then
        if [ "$phase" = after_unready ]; then
          continue
        fi
        fail_menu_reader
        return 1
      fi
      MENU_TENFOOT_RESTARTED=1
      restart_tenfoot "DE25 MENU reader failed (${MENU_READER_ERROR})" \
        >"$D/logs/menu-restart.log" 2>&1 || fail "fogcast-tenfoot restart failed; reading the MENU again"
      sleep 3
      phase=after_unready
      reads=0
      evidence=$(mktemp -d "$D/out/restore-menu-unready.XXXXXX") || { fail_menu_reader; return 1; }
      continue
    fi
    if [ "$rc" != 0 ]; then
      if [ "$phase" = after_back ] || [ "$phase" = after_unready ]; then
        continue
      fi
      fail "DE25 restored MENU not verified; ledger remains claimed for operator recovery"
      return 1
    fi
    case "$label" in
      setup|home)
        menu_verified "$evidence/$name.txt" "$label"
        return 0
        ;;
      room_failed)
        if [ "$MENU_BACK_PRESSED" != 1 ]; then
          echo "restored MENU shows the Room failed overlay; pressing Back once" | tee -a "$D/logs/driver.log"
          press_menu_back >"$D/logs/menu-back.log" 2>&1 || fail "MENU Back press failed; running the MENU check anyway"
          MENU_BACK_PRESSED=1
          sleep 3
          phase=after_back
          reads=0
          evidence=$(mktemp -d "$D/out/restore-menu-back.XXXXXX") || return 1
          continue
        fi
        if [ "$MENU_TENFOOT_RESTARTED" = 1 ]; then
          fail "DE25 restored MENU not verified; ledger remains claimed for operator recovery"
          return 1
        fi
        MENU_TENFOOT_RESTARTED=1
        restart_tenfoot "Room failed remains after Back" \
          >"$D/logs/menu-restart.log" 2>&1 || fail "fogcast-tenfoot restart failed; re-checking the MENU once"
        sleep 3
        phase=after_room_restart
        reads=0
        evidence=$(mktemp -d "$D/out/restore-menu-recheck.XXXXXX") || return 1
        continue
        ;;
      *)
        if [ "$phase" = after_back ] || [ "$phase" = after_unready ]; then
          continue
        fi
        fail "DE25 restored MENU not verified; ledger remains claimed for operator recovery"
        return 1
        ;;
    esac
  done
}

# de25_restore checks the active bundle. Also confirm that the supervisor
# has selected it with no pending replacement before releasing this claim.
verify_restore(){
  local snapshot=$1 verdict
  verdict=$(python3 "$RESTORE_TOOL" --baseline "$BASE" --before "$D/out/baseline-before.json" --after "$snapshot") || {
    printf '%s\n' "$verdict"
    return 1
  }
  if software_settled "$BASE_SW" "$D/out/software-status-baseline-restore.json"; then
    printf '%s\n' "$verdict"
    return 0
  fi
  jq '.checks.after_activation = false | .passed = false' <<<"$verdict"
  return 1
}
restore_failed_checks(){ jq -r '[(.checks // {}) | to_entries[] | select(.value != true) | .key] | join(",")' "$1" 2>/dev/null || true; }
# One snapshot right after activation can catch the kit still settling (lease
# held, runtime not idle, bundle not yet active). Re-check only when every
# failed check is one of those after-state checks. An image, native-state or
# record mismatch stays blocked at once. A boot-ID change on its own is not a
# failed check: the verifier accepts it and the rebase below re-records it.
RESTORE_RECHECK_SECS=${HIL_DE25_RESTORE_RECHECK_SECS:-360}
RESTORE_RECHECK_INTERVAL=${HIL_DE25_RESTORE_RECHECK_INTERVAL:-15}
restore_settleable(){
  local failed=$1 check
  [ -n "$failed" ] || return 1
  for check in ${failed//,/ }; do
    case "$check" in after_ready|after_bundle|after_runtime_idle|after_lease_free|after_activation) ;; *) return 1 ;; esac
  done
}
restore_recheck(){
  local failed start n=0 retried=0
  failed=$(restore_failed_checks "$D/out/restore-verification.json")
  restore_settleable "$failed" || return 1
  start=$SECONDS
  while [ $((SECONDS - start)) -lt "$RESTORE_RECHECK_SECS" ]; do
    sleep "$RESTORE_RECHECK_INTERVAL"; n=$((n + 1))
    # Halfway through, repeat this runner's own restore once: Stop, then
    # reactivate the recorded baseline bundle.
    if [ "$retried" = 0 ] && [ $((SECONDS - start)) -ge $((RESTORE_RECHECK_SECS / 2)) ]; then
      retried=1
      echo "restore re-check: repeating Stop and baseline activation once" | tee -a "$D/logs/driver.log"
      curl --noproxy '*' -sS --max-time 30 -H 'Content-Type: application/json' -d '{"target":"de25"}' "http://$API/api/v1/session/stop" > "$D/out/stop-recheck.json" 2>/dev/null || true
      (cd "$FES_SOURCE/sources/FogCast" && GOFLAGS=-mod=readonly timeout 300 "${SOFTWARE_CLI[@]}" --action activate --candidate "$BASE_SW" --requester "lander-hilq-$PR-restore-recheck") >"$D/out/software-restore-recheck.json" 2>"$D/logs/software-restore-recheck.log" || true
    fi
    python3 "$D/snapshot.py" "http://$API" "$KIT" "$D/out/baseline-after-recheck.json" >/dev/null 2>&1 || continue
    if verify_restore "$D/out/baseline-after-recheck.json" >"$D/out/restore-verification-recheck.json"; then
      cp "$D/out/restore-verification.json" "$D/out/restore-verification-first.json"
      cp "$D/out/baseline-after.json" "$D/out/baseline-after-first.json" 2>/dev/null || true
      mv "$D/out/baseline-after-recheck.json" "$D/out/baseline-after.json"
      mv "$D/out/restore-verification-recheck.json" "$D/out/restore-verification.json"
      echo "restore verified on read-only re-check $n after $((SECONDS - start))s (first check failed: $failed)" | tee -a "$D/logs/driver.log"
      return 0
    fi
    failed=$(restore_failed_checks "$D/out/restore-verification-recheck.json")
    restore_settleable "$failed" || { cp "$D/out/restore-verification-recheck.json" "$D/out/restore-verification.json"; return 1; }
  done
  [ ! -s "$D/out/restore-verification-recheck.json" ] || cp "$D/out/restore-verification-recheck.json" "$D/out/restore-verification.json"
  return 1
}

stamp_restore_verification_claim(){
  local path=$1
  [ -n "${DE25_CLAIM_TOKEN:-}" ] && [ -s "$path" ] || return 0
  command python3 - "$path" "$DE25_CLAIM_TOKEN" <<'PY' || true
import json, os, sys
from pathlib import Path
path = Path(sys.argv[1])
token = sys.argv[2]
try:
    data = json.loads(path.read_text(encoding="utf-8"))
except (OSError, ValueError):
    raise SystemExit(0)
if not isinstance(data, dict):
    raise SystemExit(0)
data["claim_token"] = token
tmp = path.with_name(path.name + ".claim.tmp")
tmp.write_text(json.dumps(data, indent=2, sort_keys=True) + "\n", encoding="utf-8")
os.replace(tmp, path)
PY
}

# Preserve the claim and the evidence if either restore check fails.
VERIFIED=0
if verify_restore "$D/out/baseline-after.json" >"$D/out/restore-verification.json"; then
  VERIFIED=1
else
  fail "DE25 restore verification failed on first check ($(restore_failed_checks "$D/out/restore-verification.json")); re-checking"
  if restore_recheck; then VERIFIED=1; else fail "DE25 restore verification failed; ledger remains claimed for operator recovery"; fi
fi
stamp_restore_verification_claim "$D/out/restore-verification.json"
# A clean reboot during the run passes verification and sets boot_id_changed.
# Re-record the boot the kit is on now so the saved baseline does not drift.
RESTORE_BOOT_REASON=
if [ "$VERIFIED" = 1 ] && jq -e '.passed == true and .boot_id_changed == true' "$D/out/restore-verification.json" >/dev/null 2>&1; then
  BOOT_RERECORD=$POLICY_DIR/de25_boot_rerecord.py
  if [ -f "$BOOT_RERECORD" ] && \
      python3 "$BOOT_RERECORD" --baseline "$BASE" --before "$D/out/baseline-after.json" \
        --verification "$D/out/restore-verification.json" --run-id "hilq-$(printf '%s' "$PR" | tr -c 'A-Za-z0-9._-' '_')-${HEAD:0:8}-post" \
        --evidence "$D" >"$D/out/boot-rerecord.json" 2>"$D/logs/boot-rerecord.log"; then
    if jq -e '.rerecorded == true' "$D/out/boot-rerecord.json" >/dev/null; then
      RR_OLD=$(jq -r '.old_boot_id' "$D/out/boot-rerecord.json"); RR_NEW=$(jq -r '.new_boot_id' "$D/out/boot-rerecord.json")
      RR_BACKUP=$(jq -r '.backup' "$D/out/boot-rerecord.json")
      echo "baseline boot ID re-recorded: $RR_OLD -> $RR_NEW (backup $RR_BACKUP)" | tee -a "$D/logs/driver.log"
      printf -- '- %s %s baseline boot ID re-recorded by PR %s head %s: %s -> %s; only the boot ID differed; backup %s. Evidence %s\n' "$(date -Is)" "$KIT_ID" "$PR" "$HEAD" "$RR_OLD" "$RR_NEW" "$RR_BACKUP" "$D" >> "$STATUS"
    fi
  else
    RESTORE_BOOT_REASON=$(jq -r '.reason // "boot re-record failed"' "$D/out/boot-rerecord.json" 2>/dev/null || echo "boot re-record failed")
    fail "DE25 restore boot re-record refused ($RESTORE_BOOT_REASON)"
    VERIFIED=0
  fi
fi
# MENU is up from the runtime status JSON, or from tenfoot's FES_MENU_READY
# console line when status cannot be read. When neither was read, one
# framebuffer share is the overlay check and the MENU check. A status sample
# or a marker that was read and did not pass is not replaced by that share.
if [ "$VERIFIED" = 1 ]; then
  menu_rc=0
  capture_restored_menu || menu_rc=$?
  if [ "$menu_rc" = 0 ]; then
    RESTORE=1
  elif [ "$menu_rc" = 1 ] && menu_framebuffer_available; then
    check_restored_menu && RESTORE=1
  else
    fail "DE25 restored MENU not verified; ledger remains claimed for operator recovery"
  fi
fi
if [ "$RESTORE" = 1 ]; then
  PKG_NAMES=$(for P in "${PKGS[@]}"; do basename "$P"; done | paste -sd, -)
  PKG_DIGESTS=$(IFS=,; echo "${PKG_SHAS[*]}")
  SUM="exact-head=$HEAD package=$PKG_NAMES sha256=$PKG_DIGESTS smoke=$([ "$PASS" = 1 ] && echo PASS || echo FAIL) restore=PASS"
  printf '\n## KIT D25 FREE (baseline verified) — %s; %s; released %s. Evidence %s\n' "$KIT_ID" "$SUM" "$(date -Is)" "$D" >> "$STATUS"
  echo "restore verified; $SERIAL released FREE (baseline verified)" | tee -a "$D/logs/driver.log"
else
  RESTORE_FAILED=$(restore_failed_checks "$D/out/restore-verification.json")
  [ -z "${RESTORE_BOOT_REASON:-}" ] || RESTORE_FAILED="boot re-record refused: $RESTORE_BOOT_REASON"
  if [ "$VERIFIED" = 1 ] && [ -n "${MENU_READER_ERROR:-}" ]; then
    RESTORE_FAILED="MENU reader failed: $MENU_READER_ERROR"
    printf '\n## KIT D25 RESTORE_INCOMPLETE — PR %s head %s; MENU reader failed: %s. Keep %s out of dispatch. Evidence %s\n' "$PR" "$HEAD" "$MENU_READER_ERROR" "$SERIAL" "$D" >> "$STATUS"
  else
    [ "$VERIFIED" != 1 ] || RESTORE_FAILED="restored MENU not visible"
    printf '\n## KIT D25 RESTORE_INCOMPLETE — PR %s head %s; exact-head runner could not verify restore (failed: %s). Keep %s out of dispatch. Evidence %s\n' "$PR" "$HEAD" "${RESTORE_FAILED:-no verification result}" "$SERIAL" "$D" >> "$STATUS"
  fi
fi
if [ "$RESTORE" = 1 ] && [ "$PASS" = 1 ]; then echo PASS > "$D/verdict"; exit 0; fi
echo FAIL > "$D/verdict"; exit 1
