#!/bin/bash
# As claude_kbevents_de25_synth.sh, for the two DE25 machines with their own
# build interface: the standard-core ZX81 and the managed RAM tester.
set -u
D=/data/claude-kbevents/d12
T=$D/head25/sources/misteross
Q=/data/altera_pro/26.3
Z=/data/fes-de25-1297-9b36e4729/DE25-Nano_revB_v.1.0.0_ResourcePackage.zip
export QUARTUS_ROOTDIR=$Q/quartus
run() { name=$1; shift; out=$D/de25/$name
  if [ -f "$out/synth.rc" ]; then echo "SKIP $name"; return; fi
  rm -rf "$out"
  ( cd $T && python3 "$@" --vendor-archive $Z --output "$out" --quartus-root $Q generate ) > $D/de25/$name.generate.log 2>&1
  rc=$?; echo "$name generate rc=$rc $(date -u +%T)"; [ $rc -ne 0 ] && return
  ( cd "$out/combined/hps/project" && python3 $T/scripts/quartus_jobs.py run --edition pro \
      --label "claude-kbevents DE25 $name synthesis" -- $Q/quartus/bin/quartus_syn golden_top ) > $D/de25/$name.synth.log 2>&1
  rc=$?; echo $rc > "$out/synth.rc"; echo "$name synth rc=$rc $(date -u +%T)"; }
run zx81-standard boards/de25nano/zx81-hps/build.py --standard-core
run ramtest-sdram boards/de25nano/ramtest_managed/build.py --model sdram
