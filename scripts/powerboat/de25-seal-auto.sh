#!/bin/bash
# Exact-head DE25 producers. Quartus Pro 26.3 only; no OSS or local fallback.
#   de25-seal-auto.sh PR HEAD SELECTION [KIND]
# SELECTION is de25:pr, de25:auto, de25:full, de25:all, or
# de25:<core_id>[@model][,...]. The PR poller always passes de25:pr. The exact
# head's scripts/de25_seal_plan.py then keeps only the cores that diff targets.
# de25:auto and de25:full are the nightly identity plan and are not capped.
# de25:all is the explicit full fleet. Anything that is not a registered DE25
# Quartus Pro producer is refused. Each admitted package is one line of
# core-build.result:
#   DONE <fcore> <sha256> <slug>
set -euo pipefail
PR=$1 HEAD=$2 SELECTION=$3 KIND=${4:-core}
FES_HOST_ROOT=${FES_HOST_ROOT:-$HOME}
Q=${SEAL_Q:-$FES_HOST_ROOT/fes-hil-work/hilq}
R=${SEAL_R:-$FES_HOST_ROOT/fes-hil-work/fes}
B=$Q/builds/$PR-${HEAD:0:8} W=$Q/builds/$PR-${HEAD:0:8}/wt-seal BW=$Q/builds/$PR-${HEAD:0:8}/wt-base
PRODUCER_TIME_CAP=10800
# BEGIN seal_result_is_complete
# 0 when the file's first line is a finished DONE or FAIL result. CANCELLED is
# a FAIL line. 1 when the file is missing or is the in-progress RUNNING marker.
# de25-seal-remote.sh writes RUNNING on Powerboat before the 3090 license
# fallback re-invokes this script against that same build directory.
seal_result_is_complete() {
  local file=$1 line
  [ -f "$file" ] || return 1
  IFS= read -r line < "$file" || true
  case "$line" in
    DONE*|FAIL*) return 0 ;;
    *) return 1 ;;
  esac
}
# END seal_result_is_complete
# A finished PR result is not run again. RUNNING does not count. Nightly
# auto/full/all selections are unchanged.
if [ "${SELECTION#de25:}" = pr ] && seal_result_is_complete "$B/seal.result"; then
  printf 'PR seal %s already exists; not re-arming\n' "$B/seal.result" >&2
  exit 0
fi
mkdir -p "$B/logs" "$B/package-out" "$Q/heartbeats"
fail(){ echo "FAIL $*" > "$B/seal.result"; echo "FAIL $*" > "$B/core-build.result"; [[ "$KIND" == core || "$KIND" == de25-core ]] && echo "FAIL $*" > "$B/build.result"; exit 1; }
[[ "$HEAD" =~ ^[0-9a-f]{40}$ ]] || fail "full exact HEAD required"
case "$SELECTION" in de25:?*) SELECT=${SELECTION#de25:} ;; *) fail "not a DE25 selection: $SELECTION" ;; esac
[[ "$SELECT" =~ ^[A-Za-z0-9@.,_-]+$ ]] || fail "invalid DE25 selection $SELECTION"
[ -n "${QUARTUS_ROOTDIR:-}" ] && [ -x "$QUARTUS_ROOTDIR/bin/quartus_sh" ] || fail "Quartus Pro 26.3 installation missing"
"$QUARTUS_ROOTDIR/bin/quartus_sh" --version > "$B/logs/quartus-version.txt" 2>&1 || fail "Quartus version query failed"
grep -q '26.3' "$B/logs/quartus-version.txt" || fail "Quartus Pro 26.3 required"
free=$(df --output=avail -BG "$FES_HOST_ROOT" | tail -1 | tr -dc 0-9); [ "$free" -ge 30 ] || fail "low disk ${free}G (minimum 30G)"
if [ ! -d "$W" ]; then
  if ! git -C "$R" cat-file -e "$HEAD^{commit}" 2>/dev/null; then
    if [[ "$PR" == baseline-* ]]; then
      git -C "$R" fetch -q origin main || fail fetch_main
      if ! git -C "$R" cat-file -e "$HEAD^{commit}" 2>/dev/null; then
        git -C "$R" fetch -q origin "$HEAD" || fail fetch_exact_head
      fi
    else
      git -C "$R" fetch -q origin "pull/$PR/head" || fail fetch_pr
    fi
  fi
  git -C "$R" worktree add -q --detach "$W" "$HEAD" || fail worktree
fi
[ "$(git -C "$W" rev-parse HEAD)" = "$HEAD" ] && [ -z "$(git -C "$W" status --porcelain)" ] || fail "worktree not clean at exact head"
[ -f "$W/scripts/de25_seal_plan.py" ] || fail "exact head has no scripts/de25_seal_plan.py"
# auto/full compare the head's producer identities with the merge base's.
# pr scopes the diff and does not. full is the nightly identity plan.
if [ "$SELECT" = full ]; then
  SELECT=auto
fi
BASE_ARGS=()
if [ "$SELECT" = auto ]; then
  git -C "$R" fetch -q origin main || fail fetch_main
  BASE=$(git -C "$R" merge-base FETCH_HEAD "$HEAD") || fail "no merge base with origin/main"
  [ -d "$BW" ] && git -C "$R" worktree remove --force "$BW"
  git -C "$R" worktree add -q --detach "$BW" "$BASE" || fail base_worktree
  BASE_ARGS=(--base-root "$BW")
  printf 'merge-base %s\n' "$BASE" > "$B/logs/de25-plan-base.txt"
elif [ "$SELECT" = pr ]; then
  grep -q 'def pr_selection' "$W/scripts/de25_seal_plan.py" || fail "PR seal needs scripts/de25_seal_plan.py pr scope; merge main into this PR (refusing to cascade)"
  git -C "$R" fetch -q origin main || fail fetch_main
  BASE=$(git -C "$R" merge-base FETCH_HEAD "$HEAD") || fail "no merge base with origin/main"
  git -C "$W" diff --name-only --no-renames "$BASE" "$HEAD" > "$B/de25-pr-paths.txt" || fail "PR path diff failed"
  BASE_ARGS=(--paths-file "$B/de25-pr-paths.txt")
  if [ -n "${DE25_PR_SEAL_CAP:-}" ]; then
    BASE_ARGS+=(--cap "$DE25_PR_SEAL_CAP")
  fi
  if [ -n "${SEAL_QUEUE_ENTRY:-}" ]; then
    BASE_ARGS+=(--queue-entry "$SEAL_QUEUE_ENTRY")
  fi
  printf 'merge-base %s\npr-scope\n' "$BASE" > "$B/logs/de25-plan-base.txt"
fi
set +e
python3 -I "$W/scripts/de25_seal_plan.py" --select "$SELECT" "${BASE_ARGS[@]}" --output-dir "$B" > "$B/logs/de25-plan.log" 2>&1
rc=$?
set -e
[ -d "$BW" ] && git -C "$R" worktree remove --force "$BW"
[ "$rc" -eq 0 ] && [ -s "$B/de25-jobs.tsv" ] || fail "DE25 producer plan failed: $(tail -n 1 "$B/logs/de25-plan.log")"
if [ "$SELECT" = pr ] && [ -f "$B/seal.scope" ] && grep -q '^capped=yes$' "$B/seal.scope"; then
  echo 'DE25 PR SEAL SCOPE CAPPED' >&2
  cat "$B/seal.scope" >&2
fi
printf 'RUNNING\n' > "$B/seal.result"
(
  while :; do date -Is > "$Q/heartbeats/de25-$PR-${HEAD:0:8}.heartbeat"; sleep 30; done
) & HEARTBEAT=$!
trap 'kill "$HEARTBEAT" 2>/dev/null || true' EXIT
cd "$W/sources/misteross"
RESULTS=()
# The exact-head plan supplies the profile. Older checkouts only use the Bochs pair.
FIRMWARE=$(python3 - "$B/de25-plan.json" <<'PY_PROFILE'
import json
import sys

with open(sys.argv[1]) as plan:
    profiles = {job.get('firmware_profile', 'bochs') for job in json.load(plan)['jobs']
                if job['core_id'] in ('fes.pc386', 'fes.pcp5')}
print(' '.join(sorted(profiles)))
PY_PROFILE
) || fail "cannot read the DE25 firmware plan"
if [[ " $FIRMWARE " == *' fes-at '* ]]; then
  python3 cores/fes-pc386/firmware/fes_at/build.py --rom --download > "$B/logs/de25-fes-at-firmware.log" 2>&1 || \
    fail "FES AT firmware build failed: $(tail -n 1 "$B/logs/de25-fes-at-firmware.log")"
fi
if [[ " $FIRMWARE " == *' bochs '* ]] && [ ! -f build/firmware/pc386/pc386-rom.hex ]; then
  python3 scripts/build_pc386_firmware.py --download > "$B/logs/de25-pc386-firmware.log" 2>&1 || \
    fail "pc386 firmware build failed: $(tail -n 1 "$B/logs/de25-pc386-firmware.log")"
  [ -f build/firmware/pc386/pc386-rom.hex ] || fail "pc386-rom.hex still missing after build_pc386_firmware.py"
fi
while IFS=$'\t' read -r SLUG SRC MODEL CORE PACKAGE_CORE; do
  [[ "$SLUG" =~ ^fes\.[a-z0-9][a-z0-9._-]*$ && "$SRC" == boards/de25nano/producers/*.py && -f "$SRC" && "$PACKAGE_CORE" =~ ^fes\.[a-z0-9][a-z0-9._-]*$ ]] || fail "invalid DE25 plan row: $SLUG $SRC $PACKAGE_CORE"
  OUT=$W/sources/misteross/build/hilq-de25/$SLUG
  PKG_OUT=$B/package-out/$SLUG
  L=$B/logs/de25-quartus-$SLUG.log
  rm -rf "$OUT" "$PKG_OUT"; mkdir -p "$PKG_OUT" "$(dirname "$OUT")"
  MODEL_ARGS=(); [ "$MODEL" = - ] || MODEL_ARGS=(--model "$MODEL")
  if [ "$CORE" = fes.pc386 ] || [ "$CORE" = fes.pcp5 ]; then
    ROUTER=${FES_GPU_ROUTER:-OFF}
    MODEL_ARGS+=(--gpu-router "$ROUTER")
  fi
  printf 'started %s %s %s model=%s\n' "$(date -Is)" "$SLUG" "$SRC" "$MODEL" >> "$B/logs/de25-seal.log"
  set +e
  timeout --signal=TERM --kill-after=60s "$PRODUCER_TIME_CAP" python3 "$SRC" \
    --root "$W/sources/misteross" --quartus-root "$QUARTUS_ROOTDIR" \
    --cache-root "${SEAL_TOOLROOT:-$R/out/cache/misteross-toolchains}" \
    --output "$OUT" --package-output "$PKG_OUT" "${MODEL_ARGS[@]}" < /dev/null > "$L" 2>&1
  rc=$?
  set -e
  if [ "$rc" -eq 124 ] || [ "$rc" -eq 137 ]; then
    fail "producer $SRC ($SLUG) exceeded ${PRODUCER_TIME_CAP}s time cap (rc=$rc)"
  fi
  # Admission is the producer's own summary and the exported package, not its exit code.
  if ! python3 -I - "$OUT/build-summary.json" "$OUT/manifest.toml" "$HEAD" "$MODEL" "$PACKAGE_CORE" > "$B/logs/de25-admission-$SLUG.txt" 2>&1 <<'PY'
import json, sys, tomllib
from pathlib import Path
summary = json.loads(Path(sys.argv[1]).read_text())
manifest = tomllib.loads(Path(sys.argv[2]).read_text())
head, model, package_core = sys.argv[3], sys.argv[4], sys.argv[5]
assert summary.get('revision') == head, 'summary revision differs from exact head'
assert str(summary.get('classification', '')).endswith('-package-candidate'), 'not a package candidate'
assert summary.get('package_timing_admission') is True, 'package timing not admitted'
assert model == '-' or summary.get('model') == model, 'summary model differs from plan'
if 'core_id' in summary:
    assert summary.get('core_id') == package_core, 'summary core_id differs from plan'
assert (manifest.get('core') or {}).get('id') == package_core, 'exported manifest core id differs from plan'
print('admitted', summary['build_id'], package_core)
PY
  then
    fail "producer $SRC ($SLUG) rc=$rc: $(tail -n 1 "$B/logs/de25-admission-$SLUG.txt")"
  fi
  mapfile -t FCORES < <(find "$PKG_OUT" -maxdepth 1 -type f -name '*.fcore')
  [ "${#FCORES[@]}" -eq 1 ] || fail "producer $SRC ($SLUG) rc=$rc: expected one .fcore, found ${#FCORES[@]}"
  F=${FCORES[0]}
  if ! python3 -I - "$F" "$PACKAGE_CORE" >> "$B/logs/de25-admission-$SLUG.txt" 2>&1 <<'PY'
import sys, tarfile, tomllib
package, expected = sys.argv[1], sys.argv[2]
with tarfile.open(package, 'r') as archive:
    member = archive.extractfile('manifest.toml')
    assert member is not None, 'exported package has no manifest.toml'
    manifest = tomllib.load(member)
assert (manifest.get('core') or {}).get('id') == expected, 'exported package core id differs from plan'
print('package core', expected)
PY
  then
    fail "producer $SRC ($SLUG) exported package core id: $(tail -n 1 "$B/logs/de25-admission-$SLUG.txt")"
  fi
  SHA=$(sha256sum "$F" | cut -d' ' -f1)
  RESULTS+=("DONE $F $SHA $SLUG")
  printf 'finished %s DONE %s %s %s (producer rc=%s)\n' "$(date -Is)" "$F" "$SHA" "$SLUG" "$rc" >> "$B/logs/de25-seal.log"
done < "$B/de25-jobs.tsv"
[ "${#RESULTS[@]}" -ge 1 ] || fail "DE25 plan selected no packages"
printf '%s\n' "${RESULTS[@]}" > "$B/seal.result"
printf '%s\n' "${RESULTS[@]}" > "$B/core-build.result"
[[ "$KIND" != core && "$KIND" != de25-core ]] || printf '%s\n' "${RESULTS[@]}" > "$B/build.result"
