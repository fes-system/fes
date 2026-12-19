#!/bin/bash
# Exact-head DE25 producers. Quartus Pro 26.3 only; no OSS or local fallback.
#   de25-seal-auto.sh PR HEAD SELECTION [KIND]
# SELECTION is de25:pr, de25:auto, de25:full, de25:all, or
# de25:<core_id>[@model][,...]. The PR poller always passes de25:pr. The exact
# head's scripts/de25_seal_plan.py then keeps only the cores that diff targets;
# a head from before #375 (no pr_selection) is planned by the installed copy of
# main's planner ($Q/de25-pr-planner, b3d0a786) over the head's sources/config.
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
# auto/full/all selections are unchanged. Ported from fes #375 (b3d0a786).
if [ "${SELECTION#de25:}" = pr ] && seal_result_is_complete "$B/seal.result"; then
  printf 'PR seal %s already exists; not re-arming\n' "$B/seal.result" >&2
  exit 0
fi
PHASE=${DE25_SEAL_PHASE:-all}
[[ "$PHASE" == preflight || "$PHASE" == fit || "$PHASE" == all ]] || { echo "invalid DE25_SEAL_PHASE: $PHASE" >&2; exit 2; }
mkdir -p "$B/logs" "$B/package-out" "$Q/heartbeats"
fail(){ echo "FAIL $*" > "$B/seal.result"; echo "FAIL $*" > "$B/core-build.result"; [[ "$KIND" == core || "$KIND" == de25-core ]] && echo "FAIL $*" > "$B/build.result"; exit 1; }
# origin/main de25_seal_plan.py still writes 4 TSV columns (slug, src, model,
# recipe core). The 5th column (per-model package core) exists only in local
# commit 645de3305, which is not on GitHub. Accept 4-column rows so exact-head
# seals keep working; enforce package-core admission only when it was emitted.
valid_plan_row() {
  local src_root=$1
  [[ "$SLUG" =~ ^fes\.[a-z0-9][a-z0-9._-]*$ && "$SRC" == boards/de25nano/producers/*.py && -f "$src_root/$SRC" ]] || return 1
  if [ -n "${PACKAGE_CORE:-}" ]; then
    [[ "$PACKAGE_CORE" =~ ^fes\.[a-z0-9][a-z0-9._-]*$ ]] || return 1
  fi
  return 0
}
[[ "$HEAD" =~ ^[0-9a-f]{40}$ ]] || fail "full exact HEAD required"
case "$SELECTION" in de25:?*) SELECT=${SELECTION#de25:} ;; *) fail "not a DE25 selection: $SELECTION" ;; esac
[[ "$SELECT" =~ ^[A-Za-z0-9@.,_-]+$ ]] || fail "invalid DE25 selection $SELECTION"
[ -n "${QUARTUS_ROOTDIR:-}" ] && [ -x "$QUARTUS_ROOTDIR/bin/quartus_sh" ] || fail "Quartus Pro 26.3 installation missing"
"$QUARTUS_ROOTDIR/bin/quartus_sh" --version > "$B/logs/quartus-version.txt" 2>&1 || fail "Quartus version query failed"
grep -Eq 'Version 26\.3([. ]).*Pro Edition' "$B/logs/quartus-version.txt" || fail "Quartus Pro 26.3 required"
free=$(df --output=avail -BG "$FES_HOST_ROOT" | tail -1 | tr -dc 0-9); [ "$free" -ge 30 ] || fail "low disk ${free}G (minimum 30G)"
if [[ "$PHASE" != fit ]]; then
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
PLANNER="$W/scripts/de25_seal_plan.py"
BASE_ARGS=()
if [ "$SELECT" = auto ]; then
  git -C "$R" fetch -q origin main || fail fetch_main
  BASE=$(git -C "$R" merge-base FETCH_HEAD "$HEAD") || fail "no merge base with origin/main"
  [ -d "$BW" ] && git -C "$R" worktree remove --force "$BW"
  git -C "$R" worktree add -q --detach "$BW" "$BASE" || fail base_worktree
  BASE_ARGS=(--base-root "$BW")
  printf 'merge-base %s\n' "$BASE" > "$B/logs/de25-plan-base.txt"
elif [ "$SELECT" = pr ]; then
  if ! grep -q 'def pr_selection' "$W/scripts/de25_seal_plan.py"; then
    # Head predates #375: plan with the installed main planner, but read the
    # head's recipes and probe the head's producers (shadow root of symlinks).
    PP=${DE25_PR_PLANNER_DIR:-$Q/de25-pr-planner}
    [ -f "$PP/scripts/de25_seal_plan.py" ] && grep -q 'def pr_selection' "$PP/scripts/de25_seal_plan.py" || fail "PR seal: exact head has no pr scope and installed planner $PP is missing; refusing to cascade"
    SH=$B/pr-plan-root
    rm -rf "$SH"; mkdir -p "$SH"
    # Copy, don't symlink: the planner resolves __file__, and a symlink would
    # make its ROOT the planner dir instead of this shadow root.
    cp -r "$PP/scripts" "$SH/scripts"
    ln -s "$W/sources" "$SH/sources"
    ln -s "$W/config" "$SH/config"
    PLANNER="$SH/scripts/de25_seal_plan.py"
    printf 'planner installed %s (head predates #375)\n' "$PP" > "$B/logs/de25-plan-planner.txt"
  else
    printf 'planner exact-head %s\n' "$PLANNER" > "$B/logs/de25-plan-planner.txt"
  fi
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
python3 -I "$PLANNER" --select "$SELECT" "${BASE_ARGS[@]}" --output-dir "$B" > "$B/logs/de25-plan.log" 2>&1
rc=$?
set -e
[ -d "$BW" ] && git -C "$R" worktree remove --force "$BW"
[ "$rc" -eq 0 ] && [ -s "$B/de25-jobs.tsv" ] || fail "DE25 producer plan failed: $(tail -n 1 "$B/logs/de25-plan.log")"
if [ "$SELECT" = pr ] && [ -f "$B/seal.scope" ] && grep -q '^capped=yes$' "$B/seal.scope"; then
  echo 'DE25 PR SEAL SCOPE CAPPED' >&2
  cat "$B/seal.scope" >&2
fi
while IFS=$'\t' read -r SLUG SRC MODEL CORE PACKAGE_CORE; do
  valid_plan_row "$W/sources/misteross" || fail "invalid DE25 plan row: $SLUG $SRC ${PACKAGE_CORE:-}"
  PYTHONPYCACHEPREFIX="$B/pycache" python3 -I -m py_compile "$W/sources/misteross/$SRC" || fail "producer source does not compile: $SRC"
done < "$B/de25-jobs.tsv"
PLAN_SHA=$(sha256sum "$B/de25-jobs.tsv" | cut -d' ' -f1)
python3 - "$B/preflight.json" "$HEAD" "$PLAN_SHA" "$B/de25-jobs.tsv" <<'PY'
import json, sys
rows = sum(1 for line in open(sys.argv[4]) if line.strip())
with open(sys.argv[1], "w") as f:
    json.dump({"head": sys.argv[2], "plan_sha256": sys.argv[3], "rows": rows,
               "at": __import__("datetime").datetime.now().astimezone().isoformat()}, f)
    f.write("\n")
PY
else
  [ -s "$B/de25-jobs.tsv" ] && [ -s "$B/preflight.json" ] || fail "preflight artifacts missing"
  PLAN_SHA=$(sha256sum "$B/de25-jobs.tsv" | cut -d' ' -f1)
  python3 - "$B/preflight.json" "$HEAD" "$PLAN_SHA" <<'PY' || fail "preflight.json does not match current head and plan"
import json, sys
d = json.load(open(sys.argv[1]))
assert d.get("head") == sys.argv[2] and d.get("plan_sha256") == sys.argv[3]
PY
  [ "$(git -C "$W" rev-parse HEAD)" = "$HEAD" ] && [ -z "$(git -C "$W" status --porcelain)" ] || fail "worktree changed after preflight"
fi
if [[ "$PHASE" == preflight ]]; then exit 0; fi
if [[ "$PHASE" == fit ]]; then
  :
fi
if [[ "$PHASE" == all ]]; then :; fi
printf 'RUNNING\n' > "$B/seal.result"
(
  while :; do date -Is > "$Q/heartbeats/de25-$PR-${HEAD:0:8}.heartbeat"; sleep 30; done
) & HEARTBEAT=$!
trap 'kill "$HEARTBEAT" 2>/dev/null || true' EXIT
cd "$W/sources/misteross"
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
RESULTS=()
while IFS=$'\t' read -r SLUG SRC MODEL CORE PACKAGE_CORE; do
  valid_plan_row "." || fail "invalid DE25 plan row: $SLUG $SRC ${PACKAGE_CORE:-}"
  OUT=$W/sources/misteross/build/hilq-de25/$SLUG
  PKG_OUT=$B/package-out/$SLUG
  L=$B/logs/de25-quartus-$SLUG.log
  rm -rf "$OUT" "$PKG_OUT"; mkdir -p "$PKG_OUT" "$(dirname "$OUT")"
  MODEL_ARGS=(); [ "$MODEL" = - ] || MODEL_ARGS=(--model "$MODEL")
  if [ "$CORE" = fes.pc386 ] || [ "$CORE" = fes.pcp5 ]; then
    ROUTER=${FES_GPU_ROUTER:-OFF}
    MODEL_ARGS+=(--gpu-router "$ROUTER")
  fi
  PRODUCER_START=$(date -Is)
  printf 'started %s %s %s model=%s\n' "$PRODUCER_START" "$SLUG" "$SRC" "$MODEL" >> "$B/logs/de25-seal.log"
  set +e
  timeout --signal=TERM --kill-after=60s "$PRODUCER_TIME_CAP" python3 "$SRC" \
    --root "$W/sources/misteross" --quartus-root "$QUARTUS_ROOTDIR" \
    --cache-root "${SEAL_TOOLROOT:-$R/out/cache/misteross-toolchains}" \
    --output "$OUT" --package-output "$PKG_OUT" "${MODEL_ARGS[@]}" < /dev/null > "$L" 2>&1
  rc=$?
  set -e
  PRODUCER_END=$(date -Is)
  if ! python3 - "$B/job-record.json" "$SLUG" "$PRODUCER_START" "$PRODUCER_END" "$rc" "$L" "$OUT" <<'PY'
import datetime, glob, json, os, re, sys
record,slug,start,end,rc,log,out=sys.argv[1:]
try: data=json.load(open(record))
except Exception: data={"producers":[]}
def seconds(s):
 m=re.search(r"(?:(\d+):)?(\d+):(\d+(?:\.\d+)?)$",s.strip())
 return (int(m.group(1) or 0)*3600+int(m.group(2))*60+float(m.group(3))) if m else None
stages={}; active=None
for path in glob.glob(out+"/**/*.flow.rpt",recursive=True):
 lines=open(path,errors="replace").read().splitlines()
 for line in lines:
  m=re.search(r"Flow:\s*(Analysis\s*&\s*Synthesis|Synthesis|Fitter|Timing Analyzer|Assembler|Total)",line,re.I)
  if m: active=m.group(1); stages.setdefault(active,{"report":path,"start":None,"elapsed_seconds":None,"peak_memory":None})
  m=re.search(r"(?:Flow )?Start(?:ed)? Time\s*:\s*(.+)$",line,re.I)
  if m and active: stages.setdefault(active,{"report":path,"start":None,"elapsed_seconds":None,"peak_memory":None})["start"]=m.group(1).strip()
  m=re.search(r"Flow Elapsed Time\s*:\s*(\S+)",line,re.I)
  if m and active: stages.setdefault(active,{"report":path,"start":None,"elapsed_seconds":None,"peak_memory":None})["elapsed_seconds"]=seconds(m.group(1))
  m=re.search(r"Peak Virtual Memory\s*:\s*(\d+(?:\.\d+)?)\s*(\w+)",line,re.I)
  if m and active: stages.setdefault(active,{"report":path,"start":None,"elapsed_seconds":None,"peak_memory":None})["peak_memory"]={"value":float(m.group(1)),"unit":m.group(2)}
for path in glob.glob(out+"/**/*.fit.rpt",recursive=True):
 for line in open(path,errors="replace"):
  if re.search(r"place|route",line,re.I) and re.search(r"elapsed",line,re.I):
   stages.setdefault("fit_operations",[]).append({"report":path,"line":line.strip()})
alltext="\n".join(open(p,errors="replace").read() for p in [log]+glob.glob(out+"/**/*.log",recursive=True) if os.path.isfile(p))
checkout=[]
for line in alltext.splitlines():
 if re.search(r"license.{0,40}(checkout|checked out|acquir)|checkout.{0,40}license",line,re.I):
  m=re.search(r"\d{4}-\d\d-\d\d[T ]\d\d:\d\d:\d\d(?:[.,]\d+)?(?:Z|[+-]\d\d:\d\d)?",line)
  checkout.append((m.group(0) if m else "",line))
proxy=next((line for line in alltext.splitlines() if "Processing started" in line),"")
entry={"slug":slug,"start":start,"end":end,"rc":int(rc),"stages":stages}
if checkout:
 timed=[x for x in checkout if x[0]]
 chosen=min(timed,key=lambda x:x[0]) if timed else checkout[0]
 entry["license_checkout"]=chosen[0] or chosen[1]; entry["license_checkout_source"]="quartus-log"
 entry["license_checkout_log_line"]=chosen[1]
else:
 m=re.search(r"\d{4}-\d\d-\d\d[T ]\d\d:\d\d:\d\d(?:[.,]\d+)?(?:Z|[+-]\d\d:\d\d)?",proxy)
 entry["license_checkout"]=m.group(0) if m else start; entry["license_checkout_source"]="synthesis-start-proxy"
data.setdefault("producers",[]).append(entry)
t=record+".tmp"; json.dump(data,open(t,"w"),indent=2); os.replace(t,record)
PY
  then echo "WARN: could not collect producer timing for $SLUG" >> "$B/logs/de25-seal.log"; fi
  if [ "$rc" -eq 124 ] || [ "$rc" -eq 137 ]; then
    fail "producer $SRC ($SLUG) exceeded ${PRODUCER_TIME_CAP}s time cap (rc=$rc)"
  fi
  if [ "$rc" -ne 0 ] && [ ! -s "$OUT/build-summary.json" ]; then
    FINAL=$(tail -n 1 "$L" 2>/dev/null || true)
    SIGNOFF=$(find "$OUT" -name signoff-timing.json -type f -print -quit 2>/dev/null || true)
    [ -n "$FINAL" ] || FINAL="producer exited without a final error line"
    [ -z "$SIGNOFF" ] || FINAL="$FINAL (signoff evidence: $SIGNOFF)"
    fail "producer $SRC ($SLUG) rc=$rc: $FINAL"
  fi
  # Admission is the producer's own summary and the exported package, not its exit code.
  if [ -n "${PACKAGE_CORE:-}" ]; then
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
  else
    if ! python3 -I - "$OUT/build-summary.json" "$HEAD" "$MODEL" > "$B/logs/de25-admission-$SLUG.txt" 2>&1 <<'PY'
import json, sys
from pathlib import Path
summary = json.loads(Path(sys.argv[1]).read_text())
head, model = sys.argv[2], sys.argv[3]
assert summary.get('revision') == head, 'summary revision differs from exact head'
assert str(summary.get('classification', '')).endswith('-package-candidate'), 'not a package candidate'
assert summary.get('package_timing_admission') is True, 'package timing not admitted'
assert model == '-' or summary.get('model') == model, 'summary model differs from plan'
print('admitted', summary['build_id'])
PY
    then
      fail "producer $SRC ($SLUG) rc=$rc: $(tail -n 1 "$B/logs/de25-admission-$SLUG.txt")"
    fi
  fi
  mapfile -t FCORES < <(find "$PKG_OUT" -maxdepth 1 -type f -name '*.fcore')
  [ "${#FCORES[@]}" -eq 1 ] || fail "producer $SRC ($SLUG) rc=$rc: expected one .fcore, found ${#FCORES[@]}"
  F=${FCORES[0]}
  if [ -n "${PACKAGE_CORE:-}" ]; then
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
  fi
  SHA=$(sha256sum "$F" | cut -d' ' -f1)
  RESULTS+=("DONE $F $SHA $SLUG")
  printf 'finished %s DONE %s %s %s (producer rc=%s)\n' "$(date -Is)" "$F" "$SHA" "$SLUG" "$rc" >> "$B/logs/de25-seal.log"
done < "$B/de25-jobs.tsv"
[ "${#RESULTS[@]}" -ge 1 ] || fail "DE25 plan selected no packages"
printf '%s\n' "${RESULTS[@]}" > "$B/seal.result"
printf '%s\n' "${RESULTS[@]}" > "$B/core-build.result"
[[ "$KIND" != core && "$KIND" != de25-core ]] || printf '%s\n' "${RESULTS[@]}" > "$B/build.result"
