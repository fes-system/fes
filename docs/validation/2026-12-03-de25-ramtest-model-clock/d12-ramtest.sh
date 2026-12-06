#!/bin/bash
# d12-ramtest.sh BASEREV ARMREV PACKAGE...: gate M3, the D12 comparison for the DE25 packages whose closures
# hold scanout/audio_reference.py, by #2036's method as #2177's d12-slat.sh ran it. Per package:
# A: base compile-only; B: arm full producer (its gates); C: arm tooling with A's BUILD_ID forced
# (d12_repro.py). For pcxt, if C's core.rbf differs from A's, A runs again into A2-pcxt (#2182's rule).
# Two lanes, each running its packages' A, B and C in turn; every job holds a Pro slot of the Quartus lease
# (quartus_jobs.py run). Quartus databases are pruned after each job. D12_DIR sets the scratch directory.
# --gpu-router keeps its default, HIP: for pc386 it picks the toolchain lock slot; nothing routes on a GPU.
set -u
BASE=$1; ARM=$2; shift 2; P=${D12_DIR:-$HOME/fes-scratch/ramtest-model-clock-d12}; mkdir -p $P; L=$P/d12.log
REPO=/home/deano/fes; HERE=$(cd "$(dirname "$0")" && pwd)
Q=/data/altera_pro/26.3/quartus; Z=/data/fes-de25-1297-9b36e4729/DE25-Nano_revB_v.1.0.0_ResourcePackage.zip
export LM_LICENSE_FILE=$HOME/.altera.quartus/quartus2_lic.dat QUARTUS_ROOTDIR=$Q
export FES_TOOLCHAIN_CACHE_ROOT=/home/deano/fes/out/cache/misteross-toolchains
JOBS="zx81 boards.de25nano.producers.build_zx81_package -
spectrum48 boards.de25nano.producers.build_spectrum_package 48
spectrum128 boards.de25nano.producers.build_spectrum_package 128
spectrumplus3 boards.de25nano.producers.build_spectrum_package plus3
spectrumpentagon boards.de25nano.producers.build_spectrum_package pentagon
spectrumnative48 boards.de25nano.producers.build_spectrum_package native48
st boards.de25nano.producers.build_atari_st_package 520st
c64pal boards.de25nano.producers.build_c64_package pal
c64nativepal boards.de25nano.producers.build_c64_package nativepal
pcxt boards.de25nano.producers.build_pcxt_package xt
pc386486sx boards.de25nano.producers.build_pc386_package 486sx
pc386486dx boards.de25nano.producers.build_pc386_package 486dx
ramtest boards.de25nano.producers.build_ramtest_package sdram"
[ $# -gt 0 ] || { echo "no-package: name the JOBS rows to run" >> $L; echo DONE >> $L; exit 2; }
for pkg in "$@"; do
  grep -q "^$pkg " <<< "$JOBS" || { echo "no-package $pkg" >> $L; echo DONE >> $L; exit 2; }
done
for side in base:$BASE arm:$ARM; do n=${side%%:*}; r=${side#*:}
  [ -d $P/wt-$n ] || git -C $REPO worktree add -q --detach $P/wt-$n $r || { echo "wt-fail $n" >> $L; echo DONE >> $L; exit 2; }
  (cd $P/wt-$n && test -z "$(git status --porcelain)" && test "$(git rev-parse HEAD)" = "$(git -C $REPO rev-parse $r)") \
    || { echo "tree-fail $n" >> $L; echo DONE >> $L; exit 2; }
done
# pc386 builds its BIOS images into an ignored directory first, as #2177's pc386 producer runs did.
case " $* " in *" pc386"*)
  for n in base arm; do
    (cd $P/wt-$n/sources/misteross && python3 scripts/build_pc386_firmware.py --download > $P/firmware-$n.log 2>&1) \
      || { echo "firmware-fail $n" >> $L; echo DONE >> $L; exit 2; }
  done ;;
esac
cp $HERE/d12_repro.py $P/d12_repro.py; REPRO=$P/d12_repro.py
echo "start $(date -u +%FT%TZ) base $BASE arm $ARM packages $*" >> $L
COMMON="--quartus-root $Q --vendor-archive $Z --license-file $HOME/.altera.quartus/quartus2_lic.dat"
LEASE="python3 scripts/quartus_jobs.py run --edition pro --cap-minutes 600"
prune(){ find "$1" -type d \( -name qdb -o -name dni -o -name tmp-clearbox \) -prune -exec rm -rf {} + 2>/dev/null; }
roomy(){ df -BG --output=avail $HOME | tail -1 | tr -dc 0-9 | awk '{ exit ($1 < 30) }'; }
job(){ phase=$1; pkg=$2; mod=$3; m=""; [ "$4" != "-" ] && m="--model $4"
  roomy || { echo "$phase $pkg disk-low $(date -u +%FT%TZ)" >> $L; return; }
  case $phase in
    A|A2) w=$P/wt-base/sources/misteross; o=$P/$phase-$pkg; rm -rf $o
       (cd $w && $LEASE --label rmc-d12-$phase-$pkg -- python3 -m $mod $COMMON $m --output $o --compile-only > $P/$phase-$pkg.log 2>&1)
       echo "$phase $pkg exit=$? $(date -u +%FT%TZ)" >> $L ;;
    B) w=$P/wt-arm/sources/misteross; o=$w/build/d12/B-$pkg; rm -rf $o
       (cd $w && $LEASE --label rmc-d12-B-$pkg -- python3 -m $mod $COMMON $m --output $o > $P/B-$pkg.log 2>&1)
       echo "B $pkg exit=$? $(date -u +%FT%TZ)" >> $L ;;
    C) w=$P/wt-arm/sources/misteross; o=$P/C-$pkg; rm -rf $o
       id=$(python3 -c "import json;print(json.load(open('$P/A-$pkg/build-summary.json'))['build_id'])" 2>/dev/null) \
         || { echo "C $pkg no-base-id" >> $L; return; }
       (cd $w && $LEASE --label rmc-d12-C-$pkg -- python3 $REPRO $w $mod $id -- $COMMON $m --output $o > $P/C-$pkg.log 2>&1)
       echo "C $pkg exit=$? id=$id $(date -u +%FT%TZ)" >> $L ;;
  esac
  prune $o
}
package(){ row=$(grep "^$1 " <<< "$JOBS"); set -- $row
  for phase in A B C; do job $phase "$@"; done
  if [ "$1" = pcxt ] && ! cmp -s $P/A-pcxt/core.rbf $P/C-pcxt/core.rbf 2>/dev/null; then
    [ -f $P/C-pcxt/core.rbf ] && job A2 "$@"
  fi
}
# Two lanes: the arguments alternate between them.
lane(){ for pkg in "$@"; do package $pkg; done; }
L1=(); L2=(); i=0; for pkg in "$@"; do if [ $((i % 2)) = 0 ]; then L1+=($pkg); else L2+=($pkg); fi; i=$((i + 1)); done
lane "${L1[@]}" & lane "${L2[@]}" & wait
echo DONE >> $L
