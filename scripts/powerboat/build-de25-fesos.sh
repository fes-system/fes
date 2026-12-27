#!/bin/bash
# build-de25-fesos.sh PR HEAD : build dual-boot DE25 FesOS UPLOAD.BIN (u-boot.itb) for one exact PR head.
# Output: $HILQ_HOME/builds/<PR>-<sha8>/{UPLOAD.BIN,fesos-build.json,build.result,logs/build.log}.
# Scratch only: never pushes, never touches a kit.
export GOCACHE=${GOCACHE:-/home/deano/.cache/go-build}
export GOMODCACHE=${GOMODCACHE:-/home/deano/go/pkg/mod}
set -u

PR=${1:?usage: build-de25-fesos.sh PR FULLHEAD}
H=${2:?usage: build-de25-fesos.sh PR FULLHEAD}
[[ "$H" =~ ^[0-9a-f]{40}$ ]] || { echo "full exact 40-hex HEAD required" >&2; exit 2; }

Q=${HILQ_HOME:-/home/deano/lander-hilq}
D=$Q/builds/$PR-${H:0:8}
L=$D/logs
W=$D/wt
R=${HILQ_FES_REPO:-/home/deano/fes}

owner_ok() {
  [ -f "$D/OWNER" ] && grep -q '^owner: hilq / FES /' "$D/OWNER"
}

ensure_owner() {
  if [ -d "$D" ]; then
    owner_ok || {
      echo "unowned FesOS build directory $D (missing/foreign OWNER)" >&2
      exit 1
    }
  else
    mkdir -p "$D"
    cat > "$D/OWNER" <<EOF
owner: hilq / FES / de25-fesos build
purpose: exact-head DE25 FesOS UPLOAD.BIN build for PR $PR ($H)
created: $(date +%F)
when: queue evidence retention permits cleanup
EOF
  fi
}

ensure_owner
mkdir -p "$L" "$D/tmp"
export TMPDIR=$D/tmp
export PYTHONUNBUFFERED=1 GIT_TERMINAL_PROMPT=0

st() { echo "$(date '+%F %T %Z') $*" | tee -a "$L/build.log"; }
cleanup_wt() {
  if [ -d "$W" ]; then
    owner_ok || { echo "refusing cleanup of unowned build directory $D" >&2; exit 1; }
    chmod -R u+w "$W/out" 2>/dev/null || true
    git -C "$R" worktree remove --force "$W" 2>/dev/null || rm -rf "$W"
  fi
}
end() { st "END $1 $2"; echo "$1 $2" > "$D/build.result"; exit 0; }

# Idempotent reuse when an identical verified UPLOAD.BIN already exists for this exact head.
if [ -f "$D/UPLOAD.BIN" ] && [ -f "$D/fesos-build.json" ]; then
  if REUSED=$(python3 - "$D/UPLOAD.BIN" "$D/fesos-build.json" "$H" <<'PY'
import hashlib, json, sys
art, meta_path, head = sys.argv[1:4]
try:
    meta = json.loads(open(meta_path, encoding="utf-8").read())
    if meta.get("head") != head:
        raise SystemExit(1)
    want = meta.get("sha256", "")
    got = hashlib.sha256(open(art, "rb").read()).hexdigest()
    if not want or got != want:
        raise SystemExit(1)
    print(got)
except (OSError, ValueError, TypeError):
    raise SystemExit(1)
PY
  ) && [ -n "$REUSED" ]; then
    st "FESOS reuse verified $D/UPLOAD.BIN sha256=$REUSED"
    cleanup_wt
    end DONE "artifact=$D/UPLOAD.BIN sha256=$REUSED"
  fi
fi

echo RUNNING > "$D/build.result"

if [ -d "$W" ]; then
  CUR=$(git -C "$W" rev-parse HEAD 2>/dev/null || true)
  if [ "$CUR" != "$H" ]; then
    st "worktree HEAD mismatch ($CUR != $H); recreating"
    cleanup_wt
  fi
fi

if [ ! -d "$W" ]; then
  if ! git -C "$R" cat-file -e "$H^{commit}" 2>/dev/null; then
    git -C "$R" fetch -q origin "pull/$PR/head" >>"$L/build.log" 2>&1 || end FAIL "fetch pr $PR"
  fi
  git -C "$R" worktree add -q --detach "$W" "$H" >>"$L/build.log" 2>&1 || end FAIL "worktree add"
fi

[ "$(git -C "$W" rev-parse HEAD)" = "$H" ] || end FAIL "HEAD mismatch"

TOOLS_ROOT=${FESOS_TOOLS_ROOT:-/home/deano/fes-hil/clean4/cards}
[ -d "$TOOLS_ROOT/tools/tools" ] || end FAIL "missing tools root $TOOLS_ROOT/tools/tools"

if [ -n "${FESOS_TAMAGO_GO:-}" ]; then
  COMPILER=$FESOS_TAMAGO_GO
  [ -x "$COMPILER" ] || end FAIL "FESOS_TAMAGO_GO not executable: $COMPILER"
elif [ -x "$TOOLS_ROOT/tools/tamago/usr/local/tamago-go/bin/go" ]; then
  COMPILER=$TOOLS_ROOT/tools/tamago/usr/local/tamago-go/bin/go
else
  COMPILER=$Q/toolchains/tamago/usr/local/tamago-go/bin/go
  if [ ! -x "$COMPILER" ]; then
    st "installing pinned tamago-go via scripts/ci_tamago.sh"
    (cd "$W" && bash scripts/ci_tamago.sh "$Q/toolchains/tamago") >>"$L/build.log" 2>&1 || end FAIL "ci_tamago.sh"
  fi
  [ -x "$COMPILER" ] || end FAIL "tamago compiler missing at $COMPILER"
fi

INPUTS_ROOT=${FESOS_INPUTS_DIR:-/home/deano/hil-assets/fesos-inputs}
PROJECTS_SRC=${FESOS_PROJECTS_DIR:-$INPUTS_ROOT/projects}
FIRMWARE_SRC=${FESOS_FIRMWARE_INPUTS_DIR:-$INPUTS_ROOT/inputs}
for req in "$PROJECTS_SRC/computer-project" "$PROJECTS_SRC/menu-project" "$FIRMWARE_SRC/ZX81.ROM"; do
  [ -e "$req" ] || end FAIL "missing FesOS input $req"
done

STAGED=$W/out/hil-inputs
BUILD_OUT=$W/out/fesos-hil-build
chmod -R u+w "$STAGED" "$BUILD_OUT" 2>/dev/null || true
rm -rf "$STAGED" "$BUILD_OUT"
mkdir -p "$STAGED/projects" "$STAGED/inputs"
stage_dir() {
  local src=$1 dst=$2
  cp -al "$src" "$dst" 2>/dev/null || cp -a "$src" "$dst"
}
stage_dir "$PROJECTS_SRC/computer-project" "$STAGED/projects/computer-project" || end FAIL "stage computer-project"
stage_dir "$PROJECTS_SRC/menu-project" "$STAGED/projects/menu-project" || end FAIL "stage menu-project"
stage_dir "$FIRMWARE_SRC/ZX81.ROM" "$STAGED/inputs/ZX81.ROM" || end FAIL "stage ZX81.ROM"

JOBS=${FESOS_BUILD_JOBS:-12}
st "building FesOS UPLOAD.BIN head=$H jobs=$JOBS compiler=$COMPILER tools_root=$TOOLS_ROOT"
START_S=$(date +%s)
python3 -u - "$W" "$TOOLS_ROOT" "$COMPILER" "$GOMODCACHE" "$STAGED/projects" "$STAGED/inputs" "$BUILD_OUT" "$JOBS" >>"$L/build.log" 2>&1 <<'PY'
import sys
from pathlib import Path

wt, tools_root, compiler, mod_cache, projects_dir, inputs_dir, output_dir, jobs = sys.argv[1:9]
sys.path.insert(0, str(Path(wt) / "platform/embedded/fesos"))
import deploy

args = deploy.parse_args([
    "--target", "http://127.0.0.1:0",
    "--build",
    "--parity-profile",
    "--usb-input", "multi",
    "--panic-reboot",
    "--fesdata3-writable",
    "--pr-shell",
    "--watchdog-timeout", "20",
    "--watchdog-clock-hz", "100000000",
    "--jobs", jobs,
    "--tools-root", tools_root,
    "--compiler", compiler,
    "--module-cache", mod_cache,
    "--projects-dir", projects_dir,
    "--inputs-dir", inputs_dir,
    "--output", output_dir,
])
artifact = deploy._build_artifact(args)
print(f"BUILT_ARTIFACT={artifact}", flush=True)
PY
rc=$?
ELAPSED=$(( $(date +%s) - START_S ))
st "FesOS build rc=$rc (${ELAPSED}s)"
[ "$rc" -eq 0 ] || end FAIL "fesos build rc=$rc"

BUILT_ITB=$BUILD_OUT/fesos-uboot/build/u-boot.itb
[ -f "$BUILT_ITB" ] || end FAIL "missing built u-boot.itb"

cp -f "$BUILT_ITB" "$D/UPLOAD.BIN.tmp" || end FAIL "copy UPLOAD.BIN"
mv -f "$D/UPLOAD.BIN.tmp" "$D/UPLOAD.BIN" || end FAIL "move UPLOAD.BIN"

SHA=$(python3 - "$D/UPLOAD.BIN" "$D/fesos-build.json" "$PR" "$H" <<'PY'
import datetime, hashlib, json, os, sys
art, meta_path, pr, head = sys.argv[1:5]
data = open(art, "rb").read()
sha = hashlib.sha256(data).hexdigest()
meta = {
    "pr": int(pr) if pr.isdigit() else pr,
    "head": head,
    "artifact": os.path.abspath(art),
    "sha256": sha,
    "bytes": len(data),
    "built_at": datetime.datetime.now().astimezone().isoformat(timespec="seconds"),
}
tmp = meta_path + ".tmp"
with open(tmp, "w", encoding="utf-8") as fh:
    json.dump(meta, fh, indent=2)
    fh.write("\n")
os.replace(tmp, meta_path)
print(sha)
PY
) || end FAIL "write fesos-build.json"

cleanup_wt
end DONE "artifact=$D/UPLOAD.BIN sha256=$SHA"
