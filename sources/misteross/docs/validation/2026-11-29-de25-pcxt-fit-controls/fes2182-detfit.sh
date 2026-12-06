#!/bin/bash
# fes2182-detfit.sh: #2182 — refit A6-pcxt's synthesized PC/XT project at one fixed path
# under a deterministic clock/random shim, optionally pinned to one CPU.
# OUT=<dir> REPS="1 2 3 4" CPU=<n or empty> NPP=<n>
set -u
SCRIPT_DIR=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd -P) || exit 1
SRC=/data/projects/fes-de25-pc386/d12/A6-pcxt/signoff/combined/hps/project
OUTPUT_ROOT=$(realpath -m -- /data/projects/fes-2182) || exit 1
D=$(realpath -m -- "$OUTPUT_ROOT/${OUT:?}") || exit 1
W=$(realpath -m -- "$D/project") || exit 1
case "$D" in
  "$OUTPUT_ROOT"|"$OUTPUT_ROOT"/*) ;;
  *) printf 'OUT resolves outside output root: %s\n' "$OUT" >&2; exit 1 ;;
esac
case "$W" in
  "$OUTPUT_ROOT"/*) ;;
  *) printf 'work path resolves outside output root: %s\n' "$W" >&2; exit 1 ;;
esac
L=$D/results.txt
Q=/data/altera_pro/26.3/quartus/bin
SHIM=${SHIM:-/data/projects/fes-2182/shim/fes2182_detshim3.so}
export LM_LICENSE_FILE=$HOME/.altera.quartus/quartus2_lic.dat QUARTUS_ROOTDIR=/data/altera_pro/26.3/quartus
npp=${NPP:-1}
mkdir -p "$D" || exit 1
exec {work_lock}>"$D/.fes2182.lock" || exit 1
flock -n "$work_lock" || { printf 'work directory already in use: %s\n' "$D" >&2; exit 75; }
rm -f "$L"   # one run per OUT directory
norm(){ grep -v -E '[0-9]{2}:[0-9]{2}:[0-9]{2}|Elapsed|elapsed|CPU|Peak|Memory|took|process ID|Total time' "$1" | sed -E 's/ +/ /g'; }
for i in ${REPS:-1 2 3 4}; do
  rm -rf "$W"; cp -a "$SRC" "$W"
  sed -i -E "s/^set_global_assignment -name NUM_PARALLEL_PROCESSORS .*/set_global_assignment -name NUM_PARALLEL_PROCESSORS $npp/" "$W/golden_top.qsf"
  [ -n "${SEED:-}" ] && sed -i -E "s/^set_global_assignment -name SEED .*/set_global_assignment -name SEED $SEED/" "$W/golden_top.qsf"
  touch -r "$SRC/golden_top.qsf" "$W/golden_top.qsf"
  pre=(); [ -z "${NOSHIM:-}" ] && pre=(LD_PRELOAD=$SHIM)
  noaslr=(setarch x86_64 -R); [ -n "${ASLR:-}" ] && noaslr=()
  pin=(); [ -n "${CPU:-}" ] && pin=(taskset -c "$CPU")
  t0=$(date +%s)
  (cd "$W" && python3 "$SCRIPT_DIR/../../../scripts/quartus_jobs.py" run --edition pro -- \
      env -i HOME=$HOME PATH=/usr/bin:/bin LANG=C LM_LICENSE_FILE=$LM_LICENSE_FILE QUARTUS_ROOTDIR=$QUARTUS_ROOTDIR \
      "${pre[@]}" \
      "${pin[@]}" "${noaslr[@]}" $Q/quartus_fit --read_settings_files=on --write_settings_files=off golden_top -c golden_top > "$D/fit-$i.log" 2>&1)
  rc=$?
  if [ "$rc" -ne 0 ]; then
    printf 'rep=%s rc=%s fit failed; reports not read\n' "$i" "$rc" >> "$L"
    exit "$rc"
  fi
  O=$W/output_files
  fp=$(norm "$O/golden_top.fit.place.rpt" | md5sum | cut -c1-12)
  rt=$(norm "$O/golden_top.fit.route.rpt" | md5sum | cut -c1-12)
  alm=$(grep -m1 'ALMs used in final placement' "$O/golden_top.fit.place.rpt" | sed -E 's/ +/ /g')
  started=$(grep -m1 'Processing started' "$D/fit-$i.log")
  mkdir -p "$D/keep-$i"; cp "$O"/golden_top.fit.*.rpt "$O"/golden_top.fit.summary "$D/keep-$i/" 2>/dev/null
  echo "rep=$i seed=${SEED:-1} npp=$npp cpu=${CPU:-all} shim=${NOSHIM:-on} aslr=${ASLR:-off} rc=$rc secs=$(( $(date +%s)-t0 )) place=$fp route=$rt $alm | $started" >> "$L"
done
echo DONE >> "$L"
