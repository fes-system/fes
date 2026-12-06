#!/bin/bash
# fes2182-planonce3.sh: #2182 — does each plan snapshot fix its placement? Plan 4x at one path (WORK),
# keeping every snapshot; then place twice from each snapshot, restored to WORK. Shim v3, NPP=1, one CPU,
# ASLR off. If each snapshot repeats its own placement but snapshots differ, the plan state carries it.
set -u
SCRIPT_DIR=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd -P) || exit 1
SRC=/data/projects/fes-de25-pc386/d12/A6-pcxt/signoff/combined/hps/project
D=/data/projects/fes-2182/fit-planonce3; L=$D/results.txt; WORK=$D/work
Q=/data/altera_pro/26.3/quartus/bin
SHIM=/data/projects/fes-2182/shim/fes2182_detshim3.so
export LM_LICENSE_FILE=$HOME/.altera.quartus/quartus2_lic.dat QUARTUS_ROOTDIR=/data/altera_pro/26.3/quartus
mkdir -p "$D" || exit 1
exec {work_lock}>"$D/.fes2182.lock" || exit 1
flock -n "$work_lock" || { printf 'work directory already in use: %s\n' "$D" >&2; exit 75; }
rm -f "$L"   # one run per results file
norm(){ grep -v -E '[0-9]{2}:[0-9]{2}:[0-9]{2}|Elapsed|elapsed|CPU|Peak|Memory|took|process ID|Total time' "$1" | sed -E 's/ +/ /g'; }
fresh(){ rm -rf $WORK; cp -a $SRC $WORK
  sed -i -E "s/^set_global_assignment -name NUM_PARALLEL_PROCESSORS .*/set_global_assignment -name NUM_PARALLEL_PROCESSORS 1/" $WORK/golden_top.qsf
  rm -f $WORK/output_files/golden_top.fit.*; touch -r $SRC/golden_top.qsf $WORK/golden_top.qsf; }
run(){ local log=$1; shift
  (cd $WORK && python3 "$SCRIPT_DIR/../../../scripts/quartus_jobs.py" run --edition pro -- \
      env -i HOME=$HOME PATH=/usr/bin:/bin LANG=C LM_LICENSE_FILE=$LM_LICENSE_FILE QUARTUS_ROOTDIR=$QUARTUS_ROOTDIR \
    LD_PRELOAD=$SHIM taskset -c 3 setarch x86_64 -R $Q/quartus_fit --read_settings_files=on --write_settings_files=off golden_top -c golden_top "$@" > $log 2>&1); }
for i in 1 2 3 4; do
  fresh; run $D/plan-$i.log --plan; rc=$?
  if [ "$rc" -ne 0 ]; then
    printf 'plan rep=%s rc=%s fit failed; reports not read\n' "$i" "$rc" >> "$L"
    exit "$rc"
  fi
  pf=$(norm $WORK/output_files/golden_top.fit.plan.rpt | md5sum | cut -c1-12)
  echo "plan rep=$i rc=$rc plan=$pf" >> $L
  rm -rf $D/snapshot-$i; cp -a $WORK $D/snapshot-$i
done
for r in 1 2; do for i in 1 2 3 4; do
  rm -rf $WORK; cp -a $D/snapshot-$i $WORK; rm -f $WORK/output_files/golden_top.fit.place.rpt
  run $D/place-$i-$r.log --place; rc=$?
  if [ "$rc" -ne 0 ]; then
    printf 'place snapshot=%s rep=%s rc=%s fit failed; reports not read\n' "$i" "$r" "$rc" >> "$L"
    exit "$rc"
  fi
  fp=$(norm $WORK/output_files/golden_top.fit.place.rpt | md5sum | cut -c1-12)
  alm=$(grep -m1 'ALMs used in final placement' $WORK/output_files/golden_top.fit.place.rpt | sed -E 's/ +/ /g' | cut -d';' -f3)
  echo "place snapshot=$i rep=$r rc=$rc place=$fp alms=$alm" >> $L
done; done
echo DONE >> $L
